package reminders

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/demo"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// fakeSMTP is a minimal SMTP server that records what it receives.
type fakeSMTP struct {
	ln       net.Listener
	starttls bool
	mu       sync.Mutex
	data     []string
	rcpt     []string
}

func newFakeSMTP(t *testing.T, starttls bool) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, starttls: starttls}
	t.Cleanup(func() { ln.Close() })
	go f.serve()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakeSMTP) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	say := func(s string) { io.WriteString(conn, s+"\r\n") }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			if f.starttls {
				say("250-fake")
				say("250 STARTTLS")
			} else {
				say("250 fake")
			}
		case strings.HasPrefix(cmd, "MAIL FROM"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO"):
			f.mu.Lock()
			f.rcpt = append(f.rcpt, strings.TrimSpace(line[len("RCPT TO:"):]))
			f.mu.Unlock()
			say("250 ok")
		case cmd == "DATA":
			say("354 go ahead")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.data = append(f.data, b.String())
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

func TestSMTPMailerSends(t *testing.T) {
	srv := newFakeSMTP(t, false)
	m := &SMTPMailer{Out: outbound.New(false), Config: SMTPConfig{Host: "127.0.0.1", Port: srv.port(), From: "Lending <lending@example.com>", Security: SecurityNone}}
	msg := Message{To: "borrower@example.com", Subject: "Muistutus: Kävelysauvat\r\nBcc: evil@example.com", Text: "Rivi 1\nRivi 2 äö"}
	if err := m.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.data) != 1 || len(srv.rcpt) != 1 || srv.rcpt[0] != "<borrower@example.com>" {
		t.Fatalf("received %d messages to %v", len(srv.data), srv.rcpt)
	}
	data := srv.data[0]
	if strings.Contains(data, "\r\nBcc:") {
		t.Error("header injection through the subject")
	}
	for _, want := range []string{"From: \"Lending\" <lending@example.com>\r\n", "To: borrower@example.com\r\n", "Subject: =?utf-8?q?",
		"Auto-Submitted: auto-generated\r\n", "Content-Transfer-Encoding: quoted-printable\r\n", "Rivi 1\r\nRivi 2 =C3=A4=C3=B6"} {
		if !strings.Contains(data, want) {
			t.Errorf("message lacks %q:\n%s", want, data)
		}
	}
}

func TestSMTPMailerRequiresSTARTTLS(t *testing.T) {
	srv := newFakeSMTP(t, false)
	m := &SMTPMailer{Out: outbound.New(false), Config: SMTPConfig{Host: "127.0.0.1", Port: srv.port(), From: "lending@example.com", Security: SecurityStartTLS}}
	err := m.Send(context.Background(), Message{To: "borrower@example.com", Subject: "x", Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("sent without STARTTLS: %v", err)
	}
	if len(srv.data) != 0 {
		t.Error("data was sent")
	}
}

// In isolated mode the mailer refuses before it connects, also when something still calls it.
func TestSMTPMailerRefusesInIsolatedMode(t *testing.T) {
	f := newFakeSMTP(t, false)
	m := &SMTPMailer{Config: SMTPConfig{Host: "127.0.0.1", Port: f.port(), Security: SecurityNone, From: "app@example.com", Timeout: 5 * time.Second},
		Out: outbound.New(true)}
	if err := m.Send(context.Background(), Message{To: "person@example.com", Subject: "x", Text: "x"}); !errors.Is(err, outbound.ErrClosed) {
		t.Errorf("sending in isolated mode: %v", err)
	}
}

func TestConfigValidate(t *testing.T) {
	ok := SMTPConfig{Host: "smtp.example.com", Port: 587, From: "lending@example.com", Security: SecurityStartTLS, Username: "u"}
	if err := ok.Validate(); err != nil {
		t.Error(err)
	}
	for name, c := range map[string]SMTPConfig{
		"credentials in clear": {Host: "h", Port: 25, From: "a@example.com", Security: SecurityNone, Username: "u"},
		"bad port":             {Host: "h", Port: 0, From: "a@example.com", Security: SecurityTLS},
		"bad from":             {Host: "h", Port: 465, From: "nobody", Security: SecurityTLS},
		"bad security":         {Host: "h", Port: 465, From: "a@example.com", Security: "ssl3"},
	} {
		if c.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if (SMTPConfig{}).Validate() != nil {
		t.Error("an empty configuration (email off) is valid")
	}
}

func TestValidAddress(t *testing.T) {
	for _, a := range []string{"borrower@example.com", "first.last+tag@sub.example.org"} {
		if !ValidAddress(a) {
			t.Errorf("%q refused", a)
		}
	}
	for _, a := range []string{"", "borrower", "Borrower <borrower@example.com>", "a@example.com\r\nBcc: x@example.com", "a@example.com,b@example.com"} {
		if ValidAddress(a) {
			t.Errorf("%q accepted", a)
		}
	}
}

// recorder is a Mailer that keeps the messages and can fail.
type recorder struct {
	msgs []Message
	fail bool
}

func (r *recorder) Send(_ context.Context, m Message) error {
	if r.fail {
		return errors.New("connection refused")
	}
	r.msgs = append(r.msgs, m)
	return nil
}

type schedEnv struct {
	st    *store.Store
	now   time.Time
	mail  *recorder
	sched *Scheduler
	admin store.Actor
	staff store.Actor
}

func newSchedEnv(t *testing.T) *schedEnv {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &schedEnv{st: st, now: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC), mail: &recorder{}}
	st.Now = func() time.Time { return e.now }
	ctx := context.Background()
	admin, err := st.CreateUser(ctx, store.User{Email: "admin@example.com", Name: "Admin", Role: store.RoleAdmin, Language: "en", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	staff, err := st.CreateUser(ctx, store.User{Email: "staff@example.com", Name: "Staff", Role: store.RoleUser, Language: "fi", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	e.admin, e.staff = store.Actor{UserID: admin, Name: "Admin"}, store.Actor{UserID: staff, Name: "Staff"}
	e.sched = &Scheduler{Store: st, Mailer: e.mail, Location: time.UTC, BaseURL: "https://lending.example.com", DefaultLang: "en",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return e.now }}
	return e
}

func (e *schedEnv) today() domain.Date { return domain.DateOf(e.now, time.UTC) }

// lend checks out a new item to a new borrower (with email when given) on behalf of by.
func (e *schedEnv) lend(t *testing.T, tag, borrower, email string, due domain.Date, by store.Actor) store.Loan {
	t.Helper()
	ctx := context.Background()
	it, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: tag, Name: "Item " + tag, Condition: domain.ConditionGood,
		Status: domain.StatusActive}, by)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.st.CreateBorrower(ctx, store.BorrowerInput{Name: borrower, Email: email, Active: true}, by)
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: it.ID, BorrowerID: b.ID, DueDate: due}, by)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *schedEnv) run(t *testing.T) Result {
	t.Helper()
	res, err := e.sched.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *schedEnv) to(addr string) []Message {
	var out []Message
	for _, m := range e.mail.msgs {
		if m.To == addr {
			out = append(out, m)
		}
	}
	return out
}

func TestSchedulerSendsEachStepOnce(t *testing.T) {
	e := newSchedEnv(t)
	l := e.lend(t, "T-1", "Scout Group", "scouts@example.com", e.today().AddDays(1), e.staff)

	// The day before the due date: the borrower and the staff member who lent.
	if res := e.run(t); res.Sent != 2 || res.Items != 2 {
		t.Fatalf("first run %+v", res)
	}
	borrower, staff := e.to("scouts@example.com"), e.to("staff@example.com")
	if len(borrower) != 1 || len(staff) != 1 {
		t.Fatalf("emails %+v", e.mail.msgs)
	}
	if borrower[0].Subject != "Reminder: Item T-1 is due tomorrow" || strings.Contains(borrower[0].Text, "https://") ||
		strings.Contains(borrower[0].Text, "Scout Group") {
		t.Errorf("borrower email %q:\n%s", borrower[0].Subject, borrower[0].Text)
	}
	// Staff get it in their own language, with the borrower and a link.
	if !strings.HasPrefix(staff[0].Subject, "Muistutus:") || !strings.Contains(staff[0].Text, "Scout Group") ||
		!strings.Contains(staff[0].Text, "https://lending.example.com/loans/"+l.ID) {
		t.Errorf("staff email %q:\n%s", staff[0].Subject, staff[0].Text)
	}
	// Again the same day: nothing new.
	if res := e.run(t); res.Sent != 0 {
		t.Errorf("second run %+v", res)
	}
	// The due date itself has no step by default; the day after it the first overdue reminder goes.
	e.now = e.now.Add(24 * time.Hour)
	if res := e.run(t); res.Sent != 0 {
		t.Errorf("due date %+v", res)
	}
	e.now = e.now.Add(24 * time.Hour)
	if res := e.run(t); res.Sent != 2 {
		t.Errorf("one day overdue %+v", res)
	}
	if m := e.to("scouts@example.com"); m[len(m)-1].Subject != "Overdue: please return Item T-1" {
		t.Errorf("overdue subject %q", m[len(m)-1].Subject)
	}
	// Extending the loan starts the reminders again for the new due date.
	if _, err := e.st.Extend(context.Background(), l.ID, e.today().AddDays(1), e.staff); err != nil {
		t.Fatal(err)
	}
	if res := e.run(t); res.Sent != 2 {
		t.Errorf("after extending %+v", res)
	}
	// A returned loan has no more reminders.
	if _, err := e.st.Return(context.Background(), l.ID, "", "", e.staff); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(3 * 24 * time.Hour)
	if res := e.run(t); res.Sent != 0 {
		t.Errorf("after the return %+v", res)
	}
}

func TestSchedulerCombinesRemindersPerRecipient(t *testing.T) {
	e := newSchedEnv(t)
	for _, tag := range []string{"A-1", "A-2", "A-3"} {
		e.lend(t, tag, "Borrower "+tag, "", e.today().AddDays(1), e.staff)
	}
	if res := e.run(t); res.Sent != 1 || res.Items != 3 {
		t.Fatalf("run %+v", res)
	}
	if m := e.mail.msgs[0]; m.To != "staff@example.com" || m.Subject != "Muistutus: 3 lainattua välinettä" {
		t.Errorf("email %q to %s", m.Subject, m.To)
	}
}

func TestSchedulerFollowsTheSettingsAndFallsBackToAdmins(t *testing.T) {
	e := newSchedEnv(t)
	ctx := context.Background()
	l := e.st.Lending(ctx)
	l.RemindStaff = false
	if err := e.st.SaveLending(ctx, l); err != nil {
		t.Fatal(err)
	}
	e.lend(t, "B-1", "No Email", "", e.today().AddDays(1), e.staff)
	e.lend(t, "B-2", "Has Email", "has.email@example.com", e.today().AddDays(1), e.staff)
	res := e.run(t)
	if res.Sent != 1 || res.Skipped != 1 || len(e.to("has.email@example.com")) != 1 || len(e.to("staff@example.com")) != 0 {
		t.Fatalf("before the due date %+v, %+v", res, e.mail.msgs)
	}
	// Once overdue, a loan nobody would hear about goes to the administrators.
	e.now = e.now.Add(48 * time.Hour)
	e.run(t)
	if m := e.to("admin@example.com"); len(m) != 1 || !strings.Contains(m[0].Text, "No Email") {
		t.Errorf("admin emails %+v", m)
	}
	// With borrowers off too, every overdue loan goes to the administrators... once per step.
	l.RemindBorrowers = false
	e.st.SaveLending(ctx, l)
	e.now = e.now.Add(6 * 24 * time.Hour)
	e.run(t)
	if m := e.to("admin@example.com"); len(m) != 2 || !strings.Contains(m[1].Text, "Has Email") || !strings.Contains(m[1].Text, "No Email") {
		t.Errorf("admin emails after a week %+v", m)
	}
}

func TestSchedulerRetriesFailures(t *testing.T) {
	e := newSchedEnv(t)
	e.lend(t, "C-1", "Retry Person", "retry.person@example.com", e.today().AddDays(1), e.staff)
	e.mail.fail = true
	if res := e.run(t); res.Failed != 2 || res.Sent != 0 {
		t.Fatalf("failing run %+v", res)
	}
	e.mail.fail = false
	// A failed reminder waits before the next attempt.
	if res := e.run(t); res.Sent != 0 {
		t.Errorf("retried at once %+v", res)
	}
	e.now = e.now.Add(store.RetryAfter)
	if res := e.run(t); res.Sent != 2 {
		t.Errorf("retry %+v", res)
	}
	if res := e.run(t); res.Sent != 0 {
		t.Errorf("after the retry %+v", res)
	}
}

func TestSchedulerSkipsInactiveStaff(t *testing.T) {
	e := newSchedEnv(t)
	ctx := context.Background()
	e.lend(t, "D-1", "Someone", "", e.today().AddDays(1), e.staff)
	u, _ := e.st.UserByID(ctx, e.staff.UserID)
	u.Active = false
	if err := e.st.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if res := e.run(t); res.Sent != 0 || res.Skipped != 1 {
		t.Errorf("run %+v", res)
	}
}

func TestSchedulerNeverRemindsOfDemoLoans(t *testing.T) {
	e := newSchedEnv(t)
	if _, err := e.st.ReplaceDemo(context.Background(), demo.Data("en", e.now, time.UTC), e.admin); err != nil {
		t.Fatal(err)
	}
	e.lend(t, "REAL-1", "Real Borrower", "real.borrower@example.com", e.today().AddDays(1), e.admin)
	for i := 0; i < 10; i++ {
		e.run(t)
		e.now = e.now.Add(24 * time.Hour)
	}
	if len(e.mail.msgs) == 0 {
		t.Fatal("no emails at all")
	}
	for _, m := range e.mail.msgs {
		if !strings.Contains(m.Subject+m.Text, "REAL-1") || strings.HasSuffix(m.To, "demo.invalid") {
			t.Errorf("email about demo data to %s: %q", m.To, m.Subject)
		}
	}
}

func TestBuildRefusesBadRecipient(t *testing.T) {
	if _, err := Build("lending@example.com", Message{To: "a@example.com\r\nBcc: b@example.com"}, time.Now()); err == nil {
		t.Error("accepted")
	}
}
