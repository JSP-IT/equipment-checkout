package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// vectors are the interoperability standard's webhook signature test vectors (testdata, copied from the standard
// 1.0.0). Their keys are stored without the whsec_ prefix.
type vectors struct {
	ToleranceSeconds int `json:"toleranceSeconds"`
	Signing          []struct {
		Name             string `json:"name"`
		Key              string `json:"key"`
		WebhookID        string `json:"webhookId"`
		WebhookTimestamp int64  `json:"webhookTimestamp"`
		Body             string `json:"body"`
		Signature        string `json:"signature"`
	} `json:"signing"`
	Verification []struct {
		Name     string            `json:"name"`
		Key      string            `json:"key"`
		Headers  map[string]string `json:"headers"`
		Body     string            `json:"body"`
		Now      int64             `json:"now"`
		Expected string            `json:"expected"`
	} `json:"verification"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "webhook-signatures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Signing) < 3 || len(v.Verification) < 5 {
		t.Fatalf("%d signing and %d verification vectors", len(v.Signing), len(v.Verification))
	}
	return v
}

// The register signs the vectors' inputs to their signatures, with the key as it is and as a whsec_ secret.
func TestSignMatchesTheStandardVectors(t *testing.T) {
	v := loadVectors(t)
	for _, c := range v.Signing {
		for _, secret := range []string{c.Key, SecretPrefix + c.Key} {
			got, err := Sign(secret, c.WebhookID, c.WebhookTimestamp, []byte(c.Body))
			if err != nil || got != c.Signature {
				t.Errorf("%s: signature %q, want %q, %v", c.Name, got, c.Signature, err)
			}
		}
	}
}

// Verify, the example for receivers, gives the vectors' results: rotation, tampering and old or future
// timestamps.
func TestVerifyMatchesTheStandardVectors(t *testing.T) {
	v := loadVectors(t)
	if time.Duration(v.ToleranceSeconds)*time.Second != Tolerance {
		t.Errorf("tolerance %d s, the register uses %s", v.ToleranceSeconds, Tolerance)
	}
	for _, c := range v.Verification {
		err := Verify(c.Key, c.Headers["webhook-id"], c.Headers["webhook-timestamp"], c.Headers["webhook-signature"], []byte(c.Body),
			time.Unix(c.Now, 0))
		if (err == nil) != (c.Expected == "valid") {
			t.Errorf("%s: expected %s, got %v", c.Name, c.Expected, err)
		}
	}
}

func TestVerify(t *testing.T) {
	secret := NewSecret()
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"a":1}`)
	sig, _ := Sign(secret, "id-1", now.Unix(), body)
	ts := strconv.FormatInt(now.Unix(), 10)
	if err := Verify(secret, "id-1", ts, "v1,bm90IGl0 "+sig, body, now.Add(time.Minute)); err != nil {
		t.Errorf("valid: %v", err)
	}
	for name, err := range map[string]error{
		"other body":   Verify(secret, "id-1", ts, sig, []byte(`{"a":2}`), now),
		"other id":     Verify(secret, "id-2", ts, sig, body, now),
		"other secret": Verify(NewSecret(), "id-1", ts, sig, body, now),
		"too old":      Verify(secret, "id-1", ts, sig, body, now.Add(6*time.Minute)),
		"bad time":     Verify(secret, "id-1", "soon", sig, body, now),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Sign("whsec_!!", "id", 1, body); err == nil {
		t.Error("a broken secret signs")
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://hooks.example.com/in":                          true,
		"https://hooks.example.com:8443/in?x=1":                 true,
		"https://203.0.114.10/in":                               true,
		"https://[2a00:1450:4001::1]/in":                        true,
		"http://hooks.example.com/in":                           false, // https only
		"http://localhost:8080/in":                              false, // no http to this computer any more
		"http://127.0.0.1/in":                                   false,
		"https://localhost/in":                                  false,
		"https://LOCALHOST./in":                                 false,
		"https://api.localhost/in":                              false,
		"https://127.0.0.1/in":                                  false,
		"https://[::1]:9000/":                                   false,
		"https://169.254.169.254/latest":                        false, // cloud metadata
		"https://10.1.2.3/in":                                   false, // private, not allowed by default
		"https://[fd00::1]/in":                                  false,
		"https://0.0.0.0/":                                      false,
		"ftp://hooks.example.com/":                              false,
		"https://user:pass@hooks.example.com":                   false,
		"https://hooks.example.com/#x":                          false,
		"https://":                                              false,
		"hooks.example.com":                                     false,
		"https://hooks.example.com/" + strings.Repeat("x", 500): false,
	} {
		if err := (Guard{}).CheckURL(raw); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
	// Private networks may be allowed; special addresses never are.
	allow := Guard{AllowPrivateNetworks: true}
	for raw, ok := range map[string]bool{"https://10.1.2.3/in": true, "https://192.168.1.10/in": true, "https://[fd12::1]/in": true,
		"https://127.0.0.1/in": false, "https://169.254.169.254/": false, "https://localhost/": false} {
		if err := allow.CheckURL(raw); (err == nil) != ok {
			t.Errorf("allowing private networks, %s: %v", raw, err)
		}
	}
}

func TestGuardAddresses(t *testing.T) {
	for addr, want := range map[string][2]bool{ // allowed by default, allowed with private networks
		"93.184.215.14":       {true, true},
		"2a00:1450:4001::1":   {true, true},
		"10.0.0.1":            {false, true},
		"172.16.5.4":          {false, true},
		"172.32.0.1":          {true, true},
		"192.168.0.1":         {false, true},
		"100.64.0.1":          {false, true},
		"fc00::1":             {false, true},
		"fd00:ec2::254":       {false, true},
		"127.0.0.1":           {false, false},
		"127.1.2.3":           {false, false},
		"::1":                 {false, false},
		"0.0.0.0":             {false, false},
		"::":                  {false, false},
		"169.254.169.254":     {false, false},
		"fe80::1":             {false, false},
		"224.0.0.1":           {false, false},
		"ff02::1":             {false, false},
		"255.255.255.255":     {false, false},
		"240.0.0.1":           {false, false},
		"192.0.2.1":           {false, false},
		"198.18.0.1":          {false, false},
		"2001:db8::1":         {false, false},
		"::ffff:127.0.0.1":    {false, false},
		"::ffff:10.0.0.1":     {false, true},
		"::127.0.0.1":         {false, false},
		"64:ff9b::7f00:1":     {false, false}, // NAT64 of 127.0.0.1
		"64:ff9b::5db8:d70e":  {true, true},   // NAT64 of 93.184.215.14
		"2002:7f00:1::1":      {false, false}, // 6to4 of 127.0.0.1
		"2002:a00:1::1":       {false, true},  // 6to4 of 10.0.0.1
		"2001:0:4136:e378::1": {false, false}, // Teredo
	} {
		ip := netip.MustParseAddr(addr)
		if got := (Guard{}).Allowed(ip); got != want[0] {
			t.Errorf("%s: allowed %v", addr, got)
		}
		if got := (Guard{AllowPrivateNetworks: true}).Allowed(ip); got != want[1] {
			t.Errorf("%s with private networks: allowed %v", addr, got)
		}
	}
}

// The guard checks the address the name resolves to, when the connection is made: a name that points to this
// computer (as a rebinding name would) is refused, and the refusal is final, not retried.
func TestDeliveriesConnectOnlyToAllowedAddresses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ep := f.ep
	ep.URL = strings.Replace(f.ts.URL, "127.0.0.1", "localhost", 1) + "/hook"
	if err := f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	f.disp.Client = nil // the guarded client, as in production
	f.pub.Publish(ctx, EquipmentCreated, "item-1", map[string]string{"id": "item-1"})
	f.run()
	d := f.deliveries()[0]
	if d.Status != store.WebhookFailed || d.LastError != ErrAddressNotAllowed.Error() || len(f.rc.got) != 0 {
		t.Errorf("a delivery to this computer: %+v, %d requests", d, len(f.rc.got))
	}
	// The guarded client refuses the connection itself, whatever the URL says.
	_, err := (Guard{AllowPrivateNetworks: true}).Client(outbound.New(false)).Get(f.ts.URL)
	if !errors.Is(err, ErrAddressNotAllowed) {
		t.Errorf("connecting to 127.0.0.1: %v", err)
	}
	// Redirects are not followed.
	if c := (Guard{}).Client(outbound.New(false)); c.CheckRedirect == nil || (Guard{}).transport().Proxy != nil {
		t.Error("the client follows redirects or uses a proxy")
	}
}

// An endpoint saved with http (allowed for this computer in version 0.1) is not sent to any more.
func TestHTTPEndpointsAreNotSentTo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ep := f.ep
	ep.URL = "http://127.0.0.1:9/hook"
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.pub.Publish(ctx, EquipmentCreated, "item-1", nil)
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookFailed || d.LastError != "use https" {
		t.Errorf("an http delivery: %+v", d)
	}
}

// Nothing is sent while no endpoint is on, and a secret that cannot be decrypted fails the delivery without
// sending it.
func TestNothingIsSentWithoutAnEndpointOrASecret(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ep := f.ep
	ep.Active = false
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.pub.Attach()
	if _, err := f.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "N-1", Name: "Nothing"}, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if n := f.run(); n != 0 || len(f.deliveries()) != 0 || len(f.rc.got) != 0 {
		t.Errorf("sent %d with the endpoint off", n)
	}
	ep.Active = true
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.pub.Publish(ctx, EquipmentCreated, "item-1", nil)
	e, _ := f.st.WebhookEndpoint(ctx, f.ep.ID)
	e.Secret, e.SecretUnreadable = "", true // as a store with another key reads it
	res := f.disp.attempt(ctx, e, f.deliveries()[0])
	if res.Status != store.WebhookFailed || res.Error != store.ErrSecretUnreadable.Error() || len(f.rc.got) != 0 {
		t.Errorf("with an unreadable secret: %+v", res)
	}
}

// receiver is a test endpoint that answers with the given statuses in turn and records what it got.
type receiver struct {
	mu       sync.Mutex
	statuses []int
	got      []*http.Request
	bodies   [][]byte
}

func (rc *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	rc.got, rc.bodies = append(rc.got, r), append(rc.bodies, b)
	status := http.StatusOK
	if len(rc.statuses) > 0 {
		status, rc.statuses = rc.statuses[0], rc.statuses[1:]
	}
	w.WriteHeader(status)
}

type fixture struct {
	t    *testing.T
	st   *store.Store
	now  time.Time
	pub  *Publisher
	disp *Dispatcher
	rc   *receiver
	ts   *httptest.Server
	ep   store.WebhookEndpoint
	logs bytes.Buffer // the dispatcher's log
}

// newFixture makes a register with an https endpoint on this computer. The dispatcher uses the test server's own
// client: the guarded client of production refuses this computer (see TestDeliveriesConnectOnlyToAllowedAddresses).
func newFixture(t *testing.T, statuses ...int) *fixture {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), rc: &receiver{statuses: statuses}}
	clock := func() time.Time { return f.now }
	st.Now = clock
	f.ts = httptest.NewTLSServer(f.rc)
	t.Cleanup(f.ts.Close)
	id, err := st.CreateWebhookEndpoint(context.Background(), store.WebhookEndpoint{URL: f.ts.URL + "/hook", Secret: NewSecret(),
		Events: []string{EquipmentCreated, LoanCheckedOut}, Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	f.ep, _ = st.WebhookEndpoint(context.Background(), id)
	f.pub = &Publisher{Store: st, Source: Source("inst-1"), Location: time.UTC, Now: clock}
	client := f.ts.Client()
	client.Timeout = Timeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	f.disp = &Dispatcher{Store: st, Out: outbound.New(false), Client: client, UserAgent: "equipment-checkout/test", Now: clock, Jitter: func() float64 { return 0.5 },
		Logger: slog.New(slog.NewTextHandler(&f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	return f
}

func (f *fixture) deliveries() []store.WebhookDelivery {
	f.t.Helper()
	d, err := f.st.WebhookDeliveries(context.Background(), f.ep.ID, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *fixture) run() int {
	f.t.Helper()
	n, err := f.disp.RunOnce(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestDeliveryIsSignedAndRetried(t *testing.T) {
	f := newFixture(t, http.StatusServiceUnavailable, http.StatusOK)
	ctx := context.Background()
	if err := f.pub.Publish(ctx, EquipmentCreated, "item-1", map[string]string{"id": "item-1"}); err != nil {
		t.Fatal(err)
	}
	// Types the endpoint does not want are not delivered to it.
	f.pub.Publish(ctx, LoanReturned, "loan-1", map[string]string{"id": "loan-1"})
	if n := len(f.deliveries()); n != 1 {
		t.Fatalf("%d deliveries", n)
	}

	if n := f.run(); n != 1 {
		t.Fatalf("first run sent %d", n)
	}
	d := f.deliveries()[0]
	if d.Status != store.WebhookPending || d.Attempts != 1 || d.LastStatusCode != http.StatusServiceUnavailable ||
		!d.NextAttemptAt.Equal(f.now.Add(Backoff[0])) {
		t.Fatalf("after a 503: %+v", d)
	}
	// Nothing is due before the backoff has passed.
	if n := f.run(); n != 0 {
		t.Errorf("sent %d before the backoff", n)
	}
	f.now = f.now.Add(Backoff[0])
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookSucceeded || d.Attempts != 2 {
		t.Errorf("after the retry: %+v", d)
	}

	// Both attempts carried the same ID (the event's), a valid signature and the CloudEvent.
	if len(f.rc.got) != 2 {
		t.Fatalf("%d requests", len(f.rc.got))
	}
	for i, r := range f.rc.got {
		if r.Header.Get("webhook-id") != d.EventID || d.EventID == "" || r.Header.Get("Content-Type") != "application/cloudevents+json; charset=utf-8" ||
			r.Header.Get("User-Agent") != "equipment-checkout/test" {
			t.Errorf("attempt %d headers %v", i, r.Header)
		}
		if err := Verify(f.ep.Secret, r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"), r.Header.Get("webhook-signature"),
			f.rc.bodies[i], f.now); err != nil {
			t.Errorf("attempt %d: %v", i, err)
		}
		var ev Event
		if err := json.Unmarshal(f.rc.bodies[i], &ev); err != nil || ev.SpecVersion != "1.0" || ev.Type != EquipmentCreated ||
			ev.Source != "urn:jsp-it:equipment-checkout:inst-1" || ev.Subject != "item-1" || ev.ID != d.EventID {
			t.Errorf("attempt %d event %+v %v", i, ev, err)
		}
	}
	// The log names the deliveries, never the secret.
	if !strings.Contains(f.logs.String(), d.ID) || strings.Contains(f.logs.String(), strings.TrimPrefix(f.ep.Secret, SecretPrefix)) {
		t.Errorf("log %s", f.logs.String())
	}
}

func TestRetriesEndAfterAboutADay(t *testing.T) {
	f := newFixture(t)
	f.rc.statuses = make([]int, 100)
	for i := range f.rc.statuses {
		f.rc.statuses[i] = http.StatusInternalServerError
	}
	f.pub.Publish(context.Background(), LoanCheckedOut, "loan-1", map[string]string{"id": "loan-1"})
	start := f.now
	for i := 0; i < 50; i++ {
		f.run()
		d := f.deliveries()[0]
		if d.Status != store.WebhookPending {
			break
		}
		f.now = d.NextAttemptAt
	}
	d := f.deliveries()[0]
	if d.Status != store.WebhookFailed || d.Attempts != len(Backoff)+1 {
		t.Fatalf("final %+v", d)
	}
	if took := f.now.Sub(start); took < 20*time.Hour || took > MaxAge+time.Hour {
		t.Errorf("retried for %s", took)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	f := newFixture(t, http.StatusBadRequest)
	f.pub.Publish(context.Background(), LoanCheckedOut, "loan-1", map[string]string{"id": "loan-1"})
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookFailed || d.LastError != "HTTP 400" {
		t.Errorf("after a 400: %+v", d)
	}
	// 429 and 408 are retried.
	f.rc.statuses = []int{http.StatusTooManyRequests}
	f.pub.Publish(context.Background(), LoanCheckedOut, "loan-2", map[string]string{"id": "loan-2"})
	f.run()
	if d := f.deliveries()[0]; d.Subject != "loan-2" || d.Status != store.WebhookPending {
		t.Errorf("after a 429: %+v", d)
	}
}

func TestGoneDisablesTheEndpoint(t *testing.T) {
	f := newFixture(t, http.StatusGone)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		f.pub.Publish(ctx, EquipmentCreated, "item-"+strconv.Itoa(i), map[string]int{"n": i})
	}
	f.run()
	if len(f.rc.got) != 1 {
		t.Errorf("%d requests after 410 Gone", len(f.rc.got))
	}
	ep, _ := f.st.WebhookEndpoint(ctx, f.ep.ID)
	if ep.Active || ep.DisabledReason != "410 Gone" {
		t.Errorf("endpoint %+v", ep)
	}
	// An inactive endpoint gets no new events and its waiting deliveries are not sent.
	f.pub.Publish(ctx, EquipmentCreated, "item-9", nil)
	f.now = f.now.Add(time.Hour)
	if n := f.run(); n != 0 {
		t.Errorf("sent %d to an inactive endpoint", n)
	}
	if got := len(f.deliveries()); got != 3 {
		t.Errorf("%d deliveries", got)
	}
}

func TestTimeoutsAndNetworkErrorsAreRetried(t *testing.T) {
	f := newFixture(t)
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	ctx := context.Background()
	ep := f.ep
	ep.URL = slow.URL
	if err := f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	f.disp.Client = slow.Client()
	f.disp.Client.Timeout = 50 * time.Millisecond
	f.pub.Publish(ctx, LoanCheckedOut, "loan-1", nil)
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookPending || d.LastError != "timeout" {
		t.Errorf("after a timeout: %+v", d)
	}
	ep.URL = "https://127.0.0.1:1/closed"
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.now = f.now.Add(time.Hour)
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookPending || d.Attempts != 2 || d.LastError == "" {
		t.Errorf("after a refused connection: %+v", d)
	}
}

func TestTestEventGoesOnlyToItsEndpoint(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	other, _ := f.st.CreateWebhookEndpoint(ctx, store.WebhookEndpoint{URL: "https://hooks.example.com/x", Secret: NewSecret(), Active: true}, store.SystemActor)
	if err := f.pub.PublishTest(ctx, f.ep.ID, map[string]string{"message": "test"}); err != nil {
		t.Fatal(err)
	}
	if d := f.deliveries(); len(d) != 1 || d[0].EventType != WebhookTest {
		t.Errorf("test deliveries %+v", d)
	}
	if d, _ := f.st.WebhookDeliveries(ctx, other, 10); len(d) != 0 {
		t.Error("the test event went to another endpoint")
	}
}

func TestPublishOverdueOncePerDueDate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ep := f.ep
	ep.Events = nil // all types
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.pub.Attach()
	today := domain.DateOf(f.now, time.UTC)
	it, _ := f.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "T-1", Name: "Tent", Condition: domain.ConditionGood, Status: domain.StatusActive}, store.SystemActor)
	b, _ := f.st.CreateBorrower(ctx, store.BorrowerInput{Name: "Scout Group", Active: true}, store.SystemActor)
	l, err := f.st.Checkout(ctx, store.CheckoutInput{EquipmentID: it.ID, BorrowerID: b.ID, DueDate: today}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := f.pub.PublishOverdue(ctx, today); n != 0 {
		t.Errorf("due today is not overdue: %d", n)
	}
	if n, _ := f.pub.PublishOverdue(ctx, today.AddDays(1)); n != 1 {
		t.Errorf("first day overdue: %d", n)
	}
	if n, _ := f.pub.PublishOverdue(ctx, today.AddDays(2)); n != 0 {
		t.Errorf("second day: %d", n)
	}
	// A new due date that passes makes a new event.
	f.now = f.now.Add(48 * time.Hour)
	if _, err := f.st.Extend(ctx, l.ID, today.AddDays(3), store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.pub.PublishOverdue(ctx, today.AddDays(4)); n != 1 {
		t.Errorf("after the extension: %d", n)
	}
	var overdue int
	for _, d := range f.deliveries() {
		if d.EventType == LoanOverdue {
			overdue++
			var ev struct {
				Data Loan `json:"data"`
			}
			json.Unmarshal(d.Payload, &ev)
			if ev.Data.State != "overdue" || ev.Data.DaysOverdue < 1 || ev.Data.Borrower.ID != b.ID {
				t.Errorf("overdue event data %+v", ev.Data)
			}
		}
	}
	if overdue != 2 {
		t.Errorf("%d overdue events", overdue)
	}
	// A nil publisher does nothing.
	var none *Publisher
	if n, err := none.PublishOverdue(ctx, today); n != 0 || err != nil || none.Publish(ctx, LoanOverdue, "x", nil) != nil {
		t.Error("nil publisher")
	}
}

// Isolated mode sends nothing and leaves no backlog: a delivery recorded before it waits without failed attempts, and
// what happens meanwhile is not sent afterwards.
func TestIsolatedModePausesTheOutbox(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ep := f.ep
	ep.Events = nil // all types
	f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor)
	f.pub.Publish(ctx, EquipmentCreated, "item-1", map[string]string{"id": "item-1"})

	f.disp.Out = outbound.New(true)
	if n := f.run(); n != 0 || len(f.rc.got) != 0 {
		t.Errorf("isolated: %d attempts, %d requests", n, len(f.rc.got))
	}
	// The changes are not recorded (the publisher is not attached), and a loan that becomes overdue is only marked.
	today := domain.DateOf(f.now, time.UTC)
	it, _ := f.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "T-1", Name: "Tent", Condition: domain.ConditionGood, Status: domain.StatusActive}, store.SystemActor)
	b, _ := f.st.CreateBorrower(ctx, store.BorrowerInput{Name: "Scout Group", Active: true}, store.SystemActor)
	if _, err := f.st.Checkout(ctx, store.CheckoutInput{EquipmentID: it.ID, BorrowerID: b.ID, DueDate: today}, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if n, err := f.pub.PublishOverdue(ctx, today.AddDays(1)); n != 1 || err != nil {
		t.Errorf("marking the overdue loan: %d, %v", n, err)
	}
	if d := f.deliveries(); len(d) != 1 || d[0].Status != store.WebhookPending || d[0].Attempts != 0 {
		t.Fatalf("deliveries in isolated mode: %+v", d)
	}

	// The mode is turned off.
	f.pub.Attach()
	f.disp.Out = outbound.New(false)
	if n, _ := f.pub.PublishOverdue(ctx, today.AddDays(1)); n != 0 {
		t.Errorf("%d late overdue events", n)
	}
	f.run()
	if d := f.deliveries(); len(d) != 1 || d[0].Status != store.WebhookSucceeded || len(f.rc.got) != 1 {
		t.Errorf("after isolated mode: %+v, %d requests", d, len(f.rc.got))
	}
}
