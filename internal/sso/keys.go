package sso

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	keyPause   = 10 * time.Second // the provider's keys are fetched at most once in this time
	maxKeyBody = 1 << 20
)

// keyTransport fetches the provider's configuration and its keys. The verifier fetches the keys again whenever no known
// key fits a token's signature, so anybody could make the app do that with made-up tokens: a fetched answer is therefore
// given again for keyPause. A failure is not kept; failures counts them, because the verifier's error does not tell
// them from a wrong signature.
type keyTransport struct {
	base     http.RoundTripper
	failures atomic.Int64

	mu     sync.Mutex
	url    string
	at     time.Time
	header http.Header
	body   []byte
}

func (t *keyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.url != r.URL.String() || time.Since(t.at) > keyPause {
		resp, err := t.base.RoundTrip(r)
		if err != nil {
			t.failures.Add(1)
			return nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeyBody))
		if err == nil && resp.StatusCode != http.StatusOK {
			err = errors.New("the provider answered " + resp.Status)
		}
		if err != nil {
			t.failures.Add(1)
			return nil, err
		}
		t.url, t.at, t.header, t.body = r.URL.String(), time.Now(), resp.Header, body
	}
	return &http.Response{Status: "200 OK", StatusCode: http.StatusOK, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: t.header.Clone(), Body: io.NopCloser(bytes.NewReader(t.body)), ContentLength: int64(len(t.body)), Request: r}, nil
}
