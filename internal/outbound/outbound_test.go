package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// listener counts the connections it gets.
func listener(t *testing.T) (address string, connections *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	connections = &atomic.Int32{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			c.Close()
		}
	}()
	return l.Addr().String(), connections
}

func TestAClosedGateRefusesWithoutConnecting(t *testing.T) {
	address, connections := listener(t)
	ctx := context.Background()
	for name, gate := range map[string]Gate{"isolated": New(true), "zero": {}} {
		if !gate.Isolated() {
			t.Errorf("%s: not isolated", name)
		}
		for _, c := range []*http.Client{gate.Client(time.Second), gate.Direct()} {
			if _, err := c.Get("http://" + address); !errors.Is(err, ErrClosed) {
				t.Errorf("%s: GET: %v", name, err)
			}
			if _, err := c.Post("http://"+address, "text/plain", strings.NewReader("x")); !errors.Is(err, ErrClosed) {
				t.Errorf("%s: POST: %v", name, err)
			}
		}
		for _, config := range []*tls.Config{nil, {ServerName: "localhost"}} {
			if _, err := gate.Dial(ctx, address, config); !errors.Is(err, ErrClosed) {
				t.Errorf("%s: dial: %v", name, err)
			}
		}
	}
	// The open gate connects, which also shows that the listener would have noticed the others.
	open := New(false)
	if open.Isolated() {
		t.Error("the open gate is isolated")
	}
	c, err := open.Dial(ctx, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := open.Client(time.Second).Get("http://" + address); err == nil || errors.Is(err, ErrClosed) {
		t.Errorf("open GET: %v", err)
	}
	for wait := time.Now().Add(2 * time.Second); connections.Load() < 2 && time.Now().Before(wait); {
		time.Sleep(5 * time.Millisecond)
	}
	if n := connections.Load(); n < 2 || n > 3 { // the client may try a closed connection once more
		t.Errorf("%d connections, want only those of the open gate", n)
	}
}

// ways are the ways to connect without the gate.
var ways = regexp.MustCompile(`http\.(Client\{|DefaultClient|DefaultTransport|Transport\{|Get\(|Head\(|Post\(|PostForm\()|net\.(Dial|Dialer)\b|net\.DialTimeout|tls\.(Dial|Dialer|DialWithDialer)\b|smtp\.(Dial|SendMail)\(`)

func TestNothingElseConnects(t *testing.T) {
	// The exceptions, by file: the health check asks the application itself on this computer.
	allowed := map[string]int{"cmd/equipment-checkout/main.go": 1, "internal/webhooks/guard.go": 3}
	root := filepath.Join("..", "..")
	found := map[string]int{}
	files := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name, _ := filepath.Rel(root, path)
			name = filepath.ToSlash(name)
			if d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
				strings.HasPrefix(name, "internal/outbound/") || strings.HasPrefix(name, "internal/sso/ssotest/") {
				return nil
			}
			files++
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(b), "\n") {
				if !strings.HasPrefix(strings.TrimSpace(line), "//") && ways.MatchString(line) {
					found[name]++
					if found[name] > allowed[name] {
						t.Errorf("%s connects past the gate: %s", name, strings.TrimSpace(line))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 20 {
		t.Errorf("only %d files were read", files)
	}
}
