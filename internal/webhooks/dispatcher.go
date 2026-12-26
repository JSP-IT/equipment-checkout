package webhooks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// Delivery rules.
const (
	// Timeout of one attempt.
	Timeout = 10 * time.Second
	// MaxAge is how long a delivery is retried before it fails for good.
	MaxAge = 24 * time.Hour
	// KeepLog is how long finished deliveries stay in the log.
	KeepLog = 30 * 24 * time.Hour
)

// Backoff is the wait after each failed attempt; with up to 20 % jitter either way they add up to about a day.
var Backoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour,
	2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 8 * time.Hour}

// Dispatcher sends the recorded deliveries.
type Dispatcher struct {
	Store *store.Store
	// Guard decides which addresses may be connected to; it makes the client when Client is nil.
	Guard Guard
	// Out is the way of every delivery.
	Out outbound.Gate
	// Client sends the deliveries; nil is Guard.Client(Out) (tests give their own).
	Client    *http.Client
	UserAgent string
	Logger    *slog.Logger
	Now       func() time.Time
	Jitter    func() float64 // a number in [0, 1); nil: random
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Dispatcher) client() *http.Client {
	if d.Client == nil {
		d.Client = d.Guard.Client(d.Out)
	}
	return d.Client
}

// RunOnce sends the deliveries that are due and returns how many it attempted. In isolated mode it attempts none:
// deliveries recorded before the mode was turned on keep waiting, without failed attempts.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	if d.Out.Isolated() {
		return 0, nil
	}
	due, err := d.Store.DueWebhookDeliveries(ctx, 50)
	if err != nil {
		return 0, err
	}
	endpoints := map[string]store.WebhookEndpoint{}
	for _, del := range due {
		ep, ok := endpoints[del.EndpointID]
		if !ok {
			if ep, err = d.Store.WebhookEndpoint(ctx, del.EndpointID); err != nil {
				return 0, err
			}
			endpoints[del.EndpointID] = ep
		}
		if !ep.Active {
			continue // turned off during this run (410 Gone)
		}
		res := d.attempt(ctx, ep, del)
		if err := d.Store.FinishWebhookAttempt(ctx, del.ID, res); err != nil {
			return 0, err
		}
		if res.StatusCode == http.StatusGone {
			ep.Active = false
			endpoints[ep.ID] = ep
			if err := d.Store.DisableWebhookEndpoint(ctx, ep.ID, "410 Gone"); err != nil {
				return 0, err
			}
		}
		d.log().Info("webhook delivery", "endpoint", ep.ID, "delivery", del.ID, "type", del.EventType, "status", res.Status,
			"code", res.StatusCode, "attempt", del.Attempts+1)
	}
	return len(due), nil
}

// attempt sends one delivery and decides what happens next: success on 2xx; a retry on 5xx, 408, 429, a timeout or
// a network error while MaxAge and Backoff allow; otherwise, also for an address the Guard refuses, a failure for
// good.
func (d *Dispatcher) attempt(ctx context.Context, ep store.WebhookEndpoint, del store.WebhookDelivery) store.WebhookAttempt {
	now := d.now()
	ts := now.Unix()
	if ep.SecretUnreadable {
		return store.WebhookAttempt{Status: store.WebhookFailed, Error: store.ErrSecretUnreadable.Error()}
	}
	// The message ID is the event's ID, as the interoperability standard asks: the same on every retry, and the
	// same for an event whichever endpoint gets it.
	msgID := del.EventID
	if msgID == "" {
		msgID = del.ID
	}
	sig, err := Sign(ep.Secret, msgID, ts, del.Payload)
	if err != nil {
		return store.WebhookAttempt{Status: store.WebhookFailed, Error: err.Error()}
	}
	// Addresses saved by version 0.1 may use http to this computer; deliveries now go over https only.
	if !strings.HasPrefix(ep.URL, "https://") {
		return store.WebhookAttempt{Status: store.WebhookFailed, Error: "use https"}
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(del.Payload))
	if err != nil {
		return store.WebhookAttempt{Status: store.WebhookFailed, Error: "bad address"}
	}
	req.Header.Set("Content-Type", "application/cloudevents+json; charset=utf-8")
	req.Header.Set("User-Agent", d.UserAgent)
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("webhook-signature", sig)
	resp, err := d.client().Do(req)
	var res store.WebhookAttempt
	retry := false
	switch {
	case errors.Is(err, ErrAddressNotAllowed):
		// A refused address is a setting to fix, not a passing failure: it is not retried.
		res.Error = ErrAddressNotAllowed.Error()
	case err != nil:
		res.Error, retry = shortError(err), true
	default:
		// The receiver's answer is not stored: only its status.
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		res.StatusCode = resp.StatusCode
		switch c := resp.StatusCode; {
		case c >= 200 && c < 300:
			res.Status = store.WebhookSucceeded
			return res
		case c >= 500, c == http.StatusRequestTimeout, c == http.StatusTooManyRequests:
			retry = true
		}
		res.Error = "HTTP " + strconv.Itoa(resp.StatusCode)
	}
	n := del.Attempts // attempts before this one
	if retry && n < len(Backoff) {
		wait := Backoff[n]
		j := rand.Float64()
		if d.Jitter != nil {
			j = d.Jitter()
		}
		wait = time.Duration(float64(wait) * (0.8 + 0.4*j))
		if next := now.Add(wait); next.Sub(del.CreatedAt) <= MaxAge+time.Hour {
			res.Status, res.Next = store.WebhookPending, next
			return res
		}
	}
	res.Status = store.WebhookFailed
	return res
}

func shortError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		var urlErr interface{ Timeout() bool }
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return "timeout"
		}
		return "connection failed"
	}
}

// Loop sends due deliveries every interval until ctx ends, and prunes the old log once an hour.
func (d *Dispatcher) Loop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var pruned time.Time
	for {
		if _, err := d.RunOnce(ctx); err != nil && ctx.Err() == nil {
			d.log().Error("webhook deliveries failed", "error", err)
		}
		if d.now().Sub(pruned) > time.Hour {
			if err := d.Store.PruneWebhookDeliveries(ctx, KeepLog); err != nil && ctx.Err() == nil {
				d.log().Warn("pruning the webhook log failed", "error", err)
			}
			pruned = d.now()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Dispatcher) log() *slog.Logger {
	if d.Logger != nil {
		return d.Logger
	}
	return slog.Default()
}
