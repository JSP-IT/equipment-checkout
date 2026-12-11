// Package webhooks sends the register's events to other systems: CloudEvents 1.0 JSON documents (structured
// mode), delivered with the Standard Webhooks headers and signature, retried with exponential backoff for about a
// day, as the JSP-IT interoperability standard 1.0.0 describes. The events of a change are recorded in the change's
// own database transaction (see store/outbox.go) and sent afterwards by the Dispatcher.
package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// App is the app's ID in event types and sources.
const App = "equipment-checkout"

// Event types: fi.jsp-it.<app>.<entity>.<action>.v1, with lowercase words joined by hyphens.
const (
	EquipmentCreated = "fi.jsp-it.equipment-checkout.equipment.created.v1"
	EquipmentUpdated = "fi.jsp-it.equipment-checkout.equipment.updated.v1"
	EquipmentDeleted = "fi.jsp-it.equipment-checkout.equipment.deleted.v1"
	LoanCheckedOut   = "fi.jsp-it.equipment-checkout.loan.checked-out.v1"
	LoanReturned     = "fi.jsp-it.equipment-checkout.loan.returned.v1"
	LoanExtended     = "fi.jsp-it.equipment-checkout.loan.extended.v1"
	LoanOverdue      = "fi.jsp-it.equipment-checkout.loan.overdue.v1"
	WebhookTest      = "fi.jsp-it.equipment-checkout.webhook.test.v1"
)

// Types lists the event types an endpoint can choose from.
var Types = []string{EquipmentCreated, EquipmentUpdated, EquipmentDeleted, LoanCheckedOut, LoanReturned, LoanExtended, LoanOverdue}

// KnownType reports whether typ is one of Types.
func KnownType(typ string) bool {
	for _, t := range Types {
		if t == typ {
			return true
		}
	}
	return false
}

// Event is a CloudEvents 1.0 event in the JSON format.
type Event struct {
	SpecVersion     string `json:"specversion"`
	ID              string `json:"id"`
	Source          string `json:"source"`
	Type            string `json:"type"`
	Time            string `json:"time"`
	Subject         string `json:"subject"`
	DataContentType string `json:"datacontenttype"`
	Data            any    `json:"data"`
}

// Source returns the events' source for an installation: urn:jsp-it:equipment-checkout:<installation id>.
func Source(installationID string) string { return "urn:jsp-it:" + App + ":" + installationID }

// Publisher makes the register's events. A nil Publisher makes none.
type Publisher struct {
	Store  *store.Store
	Source string
	// Location is the register's time zone, for the loans' state in the events; nil is time.Local.
	Location *time.Location
	Now      func() time.Time
}

// Attach makes the store record the event of every change in the change's transaction, with this publisher.
func (p *Publisher) Attach() {
	if p != nil {
		p.Store.SetEventMaker(p.Event)
	}
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Event turns a stored change into its event (a store.EventMaker).
func (p *Publisher) Event(c store.Change) (*store.OutboxEvent, error) {
	today := c.Today
	if today.IsZero() {
		loc := p.Location
		if loc == nil {
			loc = time.Local
		}
		today = domain.DateOf(p.now(), loc)
	}
	switch c.Kind {
	case store.ChangeEquipmentCreated:
		return p.event(EquipmentCreated, c.Equipment.ID, EquipmentOf(c.Equipment))
	case store.ChangeEquipmentUpdated:
		return p.event(EquipmentUpdated, c.Equipment.ID, EquipmentOf(c.Equipment))
	case store.ChangeEquipmentDeleted:
		return p.event(EquipmentDeleted, c.Equipment.ID, DeletedEquipment{ID: c.Equipment.ID, AssetTag: c.Equipment.AssetTag})
	case store.ChangeLoanCheckedOut:
		return p.event(LoanCheckedOut, c.Loan.ID, LoanOf(c.Loan, today))
	case store.ChangeLoanReturned:
		return p.event(LoanReturned, c.Loan.ID, LoanOf(c.Loan, today))
	case store.ChangeLoanExtended:
		return p.event(LoanExtended, c.Loan.ID, LoanOf(c.Loan, today))
	case store.ChangeLoanOverdue:
		return p.event(LoanOverdue, c.Loan.ID, LoanOf(c.Loan, today))
	}
	return nil, fmt.Errorf("no event for the change %q", c.Kind)
}

// event builds an event: a new ID, the time now in UTC and the data as JSON.
func (p *Publisher) event(typ, subject string, data any) (*store.OutboxEvent, error) {
	ev := Event{SpecVersion: "1.0", ID: store.NewID(), Source: p.Source, Type: typ, Time: p.now().UTC().Format(time.RFC3339),
		Subject: subject, DataContentType: "application/json", Data: data}
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	return &store.OutboxEvent{ID: ev.ID, Type: typ, Subject: subject, Payload: body}, nil
}

// Publish records an event that is not about a stored change for every active endpoint that wants it. The events
// of changes are recorded by the store, in the change's transaction.
func (p *Publisher) Publish(ctx context.Context, typ, subject string, data any) error {
	return p.publish(ctx, typ, subject, data, "")
}

// PublishTest records a test event for one endpoint.
func (p *Publisher) PublishTest(ctx context.Context, endpointID string, data any) error {
	return p.publish(ctx, WebhookTest, endpointID, data, endpointID)
}

func (p *Publisher) publish(ctx context.Context, typ, subject string, data any, endpointID string) error {
	if p == nil {
		return nil
	}
	ev, err := p.event(typ, subject, data)
	if err != nil {
		return err
	}
	_, err = p.Store.EnqueueWebhook(ctx, *ev, endpointID)
	return err
}

// PublishOverdue records a loan.overdue event for each open loan that has become overdue on today, once per due
// date (see store.NotifyOverdue). It returns the number of loans.
func (p *Publisher) PublishOverdue(ctx context.Context, today domain.Date) (int, error) {
	if p == nil {
		return 0, nil
	}
	return p.Store.NotifyOverdue(ctx, today)
}

// SecretPrefix starts every signing secret, as in the Standard Webhooks specification.
const SecretPrefix = "whsec_"

// NewSecret makes a signing secret: whsec_ and 32 random bytes in base64.
func NewSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(b)
}

func secretKey(secret string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, SecretPrefix))
	if err != nil || len(key) == 0 {
		return nil, errors.New("the signing secret is not valid")
	}
	return key, nil
}

// Sign returns the webhook-signature header value: v1, and the base64 HMAC-SHA256 of "id.timestamp.body" with
// the secret's key. The secret may be given with or without the whsec_ prefix.
func Sign(secret, id string, timestamp int64, body []byte) (string, error) {
	key, err := secretKey(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%d.", id, timestamp)
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// Tolerance is how far a received timestamp may be from the receiver's clock.
const Tolerance = 5 * time.Minute

// Verify checks a received delivery as a receiver should: the timestamp is within Tolerance of now and one of the
// space-separated signatures matches. It is here for the tests and as an example for receivers.
func Verify(secret, id, timestamp, signatures string, body []byte, now time.Time) error {
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errors.New("bad timestamp")
	}
	if d := now.Sub(time.Unix(ts, 0)); d > Tolerance || d < -Tolerance {
		return errors.New("timestamp too old or too new")
	}
	want, err := Sign(secret, id, ts, body)
	if err != nil {
		return err
	}
	for _, sig := range strings.Fields(signatures) {
		if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) == 1 {
			return nil
		}
	}
	return errors.New("no matching signature")
}
