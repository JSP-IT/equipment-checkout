package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// Webhook endpoints are https only, and addresses of this computer, link-local and other special addresses are
// refused when they are saved; private networks only with WEBHOOKS_ALLOW_PRIVATE_NETWORKS. Host names are checked
// again at every connection (internal/webhooks).
func TestWebhookEndpointAddresses(t *testing.T) {
	for _, allowPrivate := range []bool{false, true} {
		e := newEnvWith(t, func(c *Config) { c.WebhookGuard = webhooks.Guard{AllowPrivateNetworks: allowPrivate} })
		admin := e.login("admin@example.com")
		for addr, ok := range map[string]bool{
			"https://hooks.example.com/in":   true,
			"http://hooks.example.com/in":    false,
			"http://localhost:8080/in":       false,
			"https://localhost:8443/in":      false,
			"https://127.0.0.1/in":           false,
			"https://[::1]/in":               false,
			"https://169.254.169.254/latest": false,
			"https://10.0.0.5/in":            allowPrivate,
			"https://192.168.1.20/in":        allowPrivate,
		} {
			before, _ := e.st.WebhookEndpoints(context.Background())
			resp, body := admin.postBody("/settings/webhooks", url.Values{"url": {addr}, "events": {webhooks.LoanCheckedOut}})
			after, _ := e.st.WebhookEndpoints(context.Background())
			saved := len(after) == len(before)+1
			if saved != ok || (ok && resp.StatusCode != http.StatusOK) || (!ok && resp.StatusCode != http.StatusUnprocessableEntity) {
				t.Errorf("private networks %v, %s: status %d, saved %v", allowPrivate, addr, resp.StatusCode, saved)
			}
			if !ok && !strings.Contains(body, "https://") {
				t.Errorf("%s: the form does not explain the rule", addr)
			}
		}
	}
}
