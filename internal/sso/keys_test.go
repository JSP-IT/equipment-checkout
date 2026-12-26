package sso

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestKeysAreFetchedAtMostOnceInAPause(t *testing.T) {
	hits, status := 0, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(status)
		_, _ = io.WriteString(w, strconv.Itoa(hits))
	}))
	defer srv.Close()
	keys := &keyTransport{base: http.DefaultTransport}
	get := func(want string) {
		t.Helper()
		resp, err := (&http.Client{Transport: keys}).Get(srv.URL + "/keys")
		if err != nil {
			if want != "" {
				t.Errorf("want %s, got %v", want, err)
			}
			return
		}
		defer resp.Body.Close()
		if body, _ := io.ReadAll(resp.Body); string(body) != want {
			t.Errorf("want %q, got %q", want, body)
		}
	}
	get("1")
	get("1")
	// Later the keys are fetched again, so that new ones are found.
	keys.at = time.Now().Add(-keyPause - time.Second)
	get("2")
	// A failure is counted but not kept.
	keys.at, status = time.Time{}, http.StatusInternalServerError
	get("")
	if keys.failures.Load() != 1 {
		t.Errorf("%d failures", keys.failures.Load())
	}
	status = http.StatusOK
	get("4")
}
