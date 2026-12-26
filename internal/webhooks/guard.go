package webhooks

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
)

// Protection of the deliveries against server-side request forgery: endpoint addresses are https only, and the
// register connects only to public addresses. The address is checked when the connection is made, after the name
// has been resolved (net.Dialer.Control), so a name that resolves to another address later (DNS rebinding) is
// refused too. Loopback, link-local (including the cloud metadata address 169.254.169.254), unspecified, multicast,
// broadcast, documentation, benchmarking and other reserved addresses are always refused. Private networks
// (10/8, 172.16/12, 192.168/16, 100.64/10 and fc00::/7) are refused unless AllowPrivateNetworks is set
// (WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true), for a receiver inside the organisation's own network. Redirects are not
// followed and no proxy is used.

// ErrAddressNotAllowed is the error of a connection to an address that the Guard refuses.
var ErrAddressNotAllowed = errors.New("the address is not allowed for webhooks")

// Guard decides which addresses deliveries may connect to.
type Guard struct {
	// AllowPrivateNetworks allows the private ranges; the special addresses stay refused.
	AllowPrivateNetworks bool
}

var (
	// Always refused, besides what netip reports as loopback, link-local, multicast and unspecified.
	refused = prefixes("0.0.0.0/8", "::/96", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"240.0.0.0/4", "100::/64", "2001::/23", "2001:db8::/32", "fec0::/10", "3fff::/20")
	// Refused unless private networks are allowed.
	private = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7")
	// IPv6 ranges that carry an IPv4 address, which is checked as well.
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	nat64Loc  = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, p := range list {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// Allowed reports whether a delivery may connect to ip.
func (g Guard) Allowed(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return false
	}
	for _, p := range refused {
		if p.Contains(ip) {
			return false
		}
	}
	for _, p := range private {
		if p.Contains(ip) {
			return g.AllowPrivateNetworks
		}
	}
	if ip.Is6() {
		b := ip.As16()
		switch {
		case nat64.Contains(ip):
			return g.Allowed(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		case nat64Loc.Contains(ip):
			return false // a local translation prefix: where it leads is not known
		case sixToFour.Contains(ip):
			return g.Allowed(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		}
	}
	return true
}

// CheckURL checks an endpoint address before it is saved: an absolute https URL of at most 500 characters,
// without a user name, password or fragment, whose host is not localhost or an address that the Guard refuses.
// Host names are checked again at every connection.
func (g Guard) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(raw) > 500 || u.Opaque != "" {
		return errors.New("not a valid address")
	}
	if u.Scheme != "https" {
		return errors.New("use https")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrAddressNotAllowed
	}
	if ip, err := netip.ParseAddr(host); err == nil && !g.Allowed(ip) {
		return ErrAddressNotAllowed
	}
	return nil
}

// control is the dialer's check of every address it is about to connect to.
func (g Guard) control(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !g.Allowed(ap.Addr()) {
		return ErrAddressNotAllowed
	}
	return nil
}

// Client returns the HTTP client of the deliveries: Timeout per attempt, connections only to allowed addresses,
// no proxy, no redirects. It connects through out.
func (g Guard) Client(out outbound.Gate) *http.Client {
	return &http.Client{
		Timeout:       Timeout,
		Transport:     out.Transport(g.transport()),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (g Guard) transport() *http.Transport {
	dialer := &net.Dialer{Timeout: Timeout, Control: g.control}
	return &http.Transport{
		Proxy:                 nil, // a proxy would hide where the request goes
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   Timeout,
		ResponseHeaderTimeout: Timeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
	}
}
