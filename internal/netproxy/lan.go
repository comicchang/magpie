package netproxy

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A host on the user's own network — another computer's magpie (a Remote
// magpie), an Ollama on the NAS — is reached directly, whatever proxy the
// settings, the environment or the system name (#982: a Remote magpie at
// a LAN name was asked through the Mac's proxy, which answered 502 Bad
// Gateway, and its model list never came), unless the user configures
// settings.NoProxy (#1139: "none" to proxy all non-loopback addresses, or a
// custom comma-separated list of hosts, domain suffixes, and CIDRs). A proxy
// is for reaching vendors; one elsewhere can't reach the user's network, and
// one on this computer would only go there directly itself. A provider's own
// proxy (With) is still taken as it is: that one was set for it. The plugin
// host applies the same rule to plugins' requests (onLAN / matchNoProxy in
// internal/plugin/host.js, #1572): a change here is made there too.

// lanLookup resolves a name to its addresses; tests replace it.
var lanLookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// lanWait is how long a name is looked up for before it is taken as not
// on the network: a vendor whose name doesn't resolve here (reached only
// through the proxy) waits no longer than this, once a minute.
const lanWait = 400 * time.Millisecond

// lanKeep is how long what a name resolved to is kept.
const lanKeep = time.Minute

var lanCache = struct {
	sync.Mutex
	m map[string]lanSeen
}{m: map[string]lanSeen{}}

type lanSeen struct {
	lan   bool
	addrs []net.IPAddr
	ok    bool
	at    time.Time
}

func resolveLAN(host string) ([]net.IPAddr, bool) {
	lanCache.Lock()
	s, ok := lanCache.m[host]
	lanCache.Unlock()
	if ok && time.Since(s.at) < lanKeep {
		return s.addrs, s.ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), lanWait)
	addrs, err := lanLookup(ctx, host)
	cancel()
	good := err == nil && len(addrs) > 0
	if !good {
		addrs = nil
	}
	lanCache.Lock()
	if len(lanCache.m) >= 256 {
		clear(lanCache.m)
	}
	lanCache.m[host] = lanSeen{addrs: addrs, ok: good, at: time.Now()}
	lanCache.Unlock()
	return addrs, good
}

// onLAN reports whether host is on the user's own network: a private,
// link-local or carrier-grade NAT (Tailscale's 100.64/10) address, a
// .local name, or a name every address of which is one of those and not
// solely loopback (#1139: a local or proxy DNS resolver that maps a
// vendor domain to 127.0.0.1/::1 must not bypass the proxy). A name that
// doesn't resolve is not.
func onLAN(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return lanIP(ip)
	}
	if strings.HasSuffix(host, ".local") {
		return true
	}
	addrs, ok := resolveLAN(host)
	if !ok {
		return false
	}
	allLoopback := true
	for _, a := range addrs {
		if !lanIP(a.IP) {
			return false
		}
		if !a.IP.IsLoopback() {
			allLoopback = false
		}
	}
	return !allLoopback
}

// matchNoProxy reports whether host matches a comma-separated NoProxy list:
// "*", "<local>" (dotless hostnames), CIDRs (matched against literal IPs and
// DNS-resolved addresses with the #1139 loopback-only guard), exact hosts/IPs,
// and ".domain" / "*.domain" / "domain" suffixes. Loopback always matches.
func matchNoProxy(host, list string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), "."))
	if host == "" {
		return false
	}
	if loopback(host) {
		return true
	}
	ip := net.ParseIP(host)
	var cidrs []*net.IPNet
	for _, raw := range strings.Split(list, ",") {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		if e == "*" {
			return true
		}
		if e == "<local>" {
			if !strings.Contains(host, ".") {
				return true
			}
			continue
		}
		if strings.Contains(e, "/") {
			if _, ipNet, err := net.ParseCIDR(e); err == nil {
				if ip != nil {
					if ipNet.Contains(ip) {
						return true
					}
				} else {
					cidrs = append(cidrs, ipNet)
				}
				continue
			}
		}
		if net.ParseIP(e) == nil {
			if h, _, err := net.SplitHostPort(e); err == nil {
				e = h
			}
		}
		e = strings.TrimSuffix(strings.Trim(e, "[]"), ".")
		if e == "" {
			continue
		}
		if eIP := net.ParseIP(e); eIP != nil {
			if ip != nil && ip.Equal(eIP) {
				return true
			}
			continue
		}
		e = strings.TrimPrefix(strings.TrimPrefix(e, "*"), ".")
		if e != "" && (host == e || strings.HasSuffix(host, "."+e)) {
			return true
		}
	}
	if ip != nil || len(cidrs) == 0 {
		return false
	}
	addrs, ok := resolveLAN(host)
	if !ok {
		return false
	}
	allLoopback := true
	for _, a := range addrs {
		if !a.IP.IsLoopback() {
			allLoopback = false
		}
		matched := false
		for _, ipNet := range cidrs {
			if ipNet.Contains(a.IP) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return !allLoopback
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func lanIP(ip net.IP) bool {
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback() || cgnat.Contains(ip)
}

// lanDial is how long a connection to an address on the user's own
// network is waited for: one there is taken within milliseconds, while
// one nobody holds any more (a Remote magpie whose computer's router
// handed it another address, le13ure on X) went unanswered until the
// system gave up, over a minute on macOS and two on Linux, each try of a
// request, before its retries, or the look for where it went
// (provider's SeekMoved), could begin.
var lanDial = 5 * time.Second

// lanDialCap has t give up on connecting to a private or link-local
// address after lanDial. A name is left to the system's wait: it may
// stand for an address outside, and Tailscale's (100.64/10), relayed on
// its first packets, may take longer, unless another address of the same
// remote is left to try (WithFailover): then any address is given
// failoverTry.
func lanDialCap(t *http.Transport) {
	dial := t.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if c := tryCap(ctx); c > 0 {
			// an address with another to try after it (WithFailover)
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c)
			defer cancel()
		}
		if h, _, err := net.SplitHostPort(addr); err == nil {
			if ip := net.ParseIP(h); ip != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
				ctx, cancel := context.WithTimeout(ctx, lanDial)
				defer cancel()
				return dial(ctx, network, addr)
			}
		}
		return dial(ctx, network, addr)
	}
}
