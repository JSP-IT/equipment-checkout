package webhooks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The example of the Standard Webhooks specification.
func TestSignMatchesTheStandard(t *testing.T) {
	got, err := Sign("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek", 1614265330, []byte(`{"test": 2432232314}`))
	if err != nil || got != "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Errorf("signature %q, %v", got, err)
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
		"https://hooks.example.com/in":        true,
		"http://localhost:8080/in":            true,
		"http://127.0.0.1/in":                 true,
		"http://[::1]:9000/":                  true,
		"http://hooks.example.com/in":         false,
		"ftp://hooks.example.com/":            false,
		"https://user:pass@hooks.example.com": false,
		"https://":                            false,
		"hooks.example.com":                   false,
	} {
		if err := CheckURL(raw); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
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
	ep   store.WebhookEndpoint
}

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
	ts := httptest.NewServer(f.rc)
	t.Cleanup(ts.Close)
	id, err := st.CreateWebhookEndpoint(context.Background(), store.WebhookEndpoint{URL: ts.URL + "/hook", Secret: NewSecret(),
		Events: []string{EquipmentCreated, LoanCheckedOut}, Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	f.ep, _ = st.WebhookEndpoint(context.Background(), id)
	f.pub = &Publisher{Store: st, Source: Source("inst-1"), Now: clock}
	f.disp = &Dispatcher{Store: st, UserAgent: "equipment-checkout/test", Now: clock, Jitter: func() float64 { return 0.5 }}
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

	// Both attempts carried the same ID, a valid signature and the CloudEvent.
	if len(f.rc.got) != 2 {
		t.Fatalf("%d requests", len(f.rc.got))
	}
	for i, r := range f.rc.got {
		if r.Header.Get("webhook-id") != d.ID || r.Header.Get("Content-Type") != "application/cloudevents+json; charset=utf-8" ||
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
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	ctx := context.Background()
	ep := f.ep
	ep.URL = slow.URL
	if err := f.st.UpdateWebhookEndpoint(ctx, ep, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	f.disp.Client = &http.Client{Timeout: 50 * time.Millisecond}
	f.pub.Publish(ctx, LoanCheckedOut, "loan-1", nil)
	f.run()
	if d := f.deliveries()[0]; d.Status != store.WebhookPending || d.LastError != "timeout" {
		t.Errorf("after a timeout: %+v", d)
	}
	ep.URL = "http://127.0.0.1:1/closed"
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
