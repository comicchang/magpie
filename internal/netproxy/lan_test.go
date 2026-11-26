package netproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// stubLookup answers names from m for the test, and forgets what earlier
// lookups found.
func stubLookup(t *testing.T, m map[string]string) {
	old := lanLookup
	lanLookup = func(_ context.Context, host string) ([]net.IPAddr, error) {
		ip, ok := m[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
	clear(lanCache.m)
	t.Cleanup(func() { lanLookup = old; clear(lanCache.m) })
}

// #982: with a proxy set, a Remote magpie on the user's network is asked
// directly; a vendor still goes through the proxy, and so does a provider
// with a proxy of its own.
func TestLANGoesAroundTheProxy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	settings.Save(settings.Settings{Proxy: "127.0.0.1:7890"})
	stubLookup(t, map[string]string{"server.lan": "192.168.131.20", "nas.tail1234.ts.net": "100.101.102.103", "api.openai.com": "162.159.140.245"})
	req := func(host, choice string) *http.Request {
		return (&http.Request{URL: &url.URL{Scheme: "http", Host: host}}).WithContext(With(context.Background(), choice))
	}
	for _, h := range []string{"192.168.131.20:3425", "10.0.0.5:3425", "172.20.1.1", "100.101.102.103:3425", "[fd7a:115c:a1e0::1]:3425", "server.lan:3425", "nas.tail1234.ts.net:3425", "mac-mini.local:3425"} {
		if p, err := Func(req(h, "")); p != nil || err != nil {
			t.Errorf("%s: through %v (%v), want direct", h, p, err)
		}
	}
	for _, h := range []string{"api.openai.com", "unresolvable.example", "8.8.8.8"} {
		if p, _ := Func(req(h, "")); p == nil || p.Host != "127.0.0.1:7890" {
			t.Errorf("%s: %v, want the proxy", h, p)
		}
	}
	if p, _ := Func(req("192.168.131.20:3425", "socks5://127.0.0.1:1080")); p == nil || p.Host != "127.0.0.1:1080" {
		t.Errorf("a provider's own proxy: %v", p)
	}
}

// The reporter's case end to end: a proxy that answers 502 Bad Gateway to
// whatever it is asked (as Clash does for a host it can't reach), set in
// magpie, and another magpie at this computer's LAN address. The list
// comes from the other magpie, not the proxy's 502.
func TestLANModelListNotThroughProxy(t *testing.T) {
	var lan net.IP
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			lan = n.IP
			break
		}
	}
	if lan == nil {
		t.Skip("no private IPv4 address on this computer")
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	ln, err := net.Listen("tcp", net.JoinHostPort(lan.String(), "0"))
	if err != nil {
		t.Skip("can't listen on", lan, err)
	}
	remote := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-magpie-key" {
			http.Error(w, "no API key was sent", http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"object":"list","data":[{"id":"codex/gpt-6.1-sol"}]}`)
	}))
	remote.Listener = ln
	remote.Start()
	defer remote.Close()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	settings.Save(settings.Settings{Proxy: proxy.URL})
	clear(lanCache.m)
	c := &http.Client{Transport: Dispatch(&http.Transport{Proxy: Func})}
	req, _ := http.NewRequest("GET", remote.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-magpie-key")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("%s: %s %s", remote.URL, res.Status, b)
	}
	if !strings.Contains(string(b), "codex/gpt-6.1-sol") {
		t.Fatalf("not the other magpie's list: %s", b)
	}
}

// #1139: a name whose local DNS answers only loopback (e.g. a proxy DNS stub
// or local resolver returning 127.0.0.1/::1 for an external vendor) must
// still go through the global proxy instead of being mistaken for a LAN host.
// Explicit localhost names (including trailing dot) and literal loopback IPs
// still stay direct.
func TestLoopbackResolvedNameGoesThroughTheProxy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := settings.Save(settings.Settings{Proxy: "127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	stubLookup(t, map[string]string{
		"api.vendor.example":  "127.0.0.1",
		"ipv6.vendor.example": "::1",
		"server.lan":          "192.168.131.20",
	})
	req := func(host string) *http.Request {
		return &http.Request{URL: &url.URL{Scheme: "https", Host: host}}
	}
	for _, h := range []string{"api.vendor.example", "ipv6.vendor.example"} {
		if p, err := Func(req(h)); err != nil || p == nil || p.Host != "127.0.0.1:7890" {
			t.Errorf("%s: got (%v, %v), want proxy 127.0.0.1:7890", h, p, err)
		}
	}
	for _, h := range []string{"localhost:3425", "localhost.:3425", "sub.localhost:3425", "127.0.0.1:3425", "[::1]:3425", "server.lan:3425"} {
		if p, err := Func(req(h)); err != nil || p != nil {
			t.Errorf("%s: got (%v, %v), want direct", h, p, err)
		}
	}
}

// #1139: settings.NoProxy controls which hosts bypass the global proxy:
//   - "none" (Off): private/link-local/.local/CGNAT hosts go through the proxy
//     (ignoring env NO_PROXY), while loopback and explicit per-provider "direct"
//     still stay direct.
//   - custom comma-separated hosts/domains/CIDRs: only matching hosts (including
//     DNS-resolved CIDR matches, with the loopback-only guard) bypass the proxy.
//
// Watch reports NoProxy changes so idle connections drop, and EnvWith reflects
// NoProxy in NO_PROXY for child CLIs.
func TestNoProxyModesAndCIDR(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("NO_PROXY", "10.0.0.5")
	if err := settings.Save(settings.Settings{Proxy: "127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	moved := Watch()
	if moved() {
		t.Fatal("first Watch call reported moved")
	}
	if err := settings.Save(settings.Settings{Proxy: "127.0.0.1:7890", NoProxy: "none"}); err != nil {
		t.Fatal(err)
	}
	if !moved() {
		t.Fatal("Watch did not report NoProxy change to none")
	}
	if moved() {
		t.Fatal("Watch reported moved without further change")
	}
	stubLookup(t, map[string]string{
		"server.lan":          "192.168.131.20",
		"corp.internal":       "10.0.0.5",
		"nas.tail1234.ts.net": "100.101.102.103",
		"api.vendor.example":  "127.0.0.1",
	})
	req := func(host, choice string) *http.Request {
		return (&http.Request{URL: &url.URL{Scheme: "http", Host: host}}).WithContext(With(context.Background(), choice))
	}
	// Mode Off ("none"): every private/LAN host goes via proxy; loopback and explicit direct stay direct.
	for _, h := range []string{"10.0.0.5:3425", "172.20.1.1:8080", "192.168.131.20:3425", "169.254.1.1:8080", "100.101.102.103:3425", "[fd7a:115c:a1e0::1]:3425", "server.lan:3425", "corp.internal:8080", "nas.tail1234.ts.net:3425", "mac-mini.local:3425"} {
		if p, err := Func(req(h, "")); err != nil || p == nil || p.Host != "127.0.0.1:7890" {
			t.Errorf("%s with NoProxy=none: got (%v, %v), want proxy 127.0.0.1:7890", h, p, err)
		}
	}
	for _, h := range []string{"localhost:3425", "localhost.:3425", "127.0.0.1:3425", "[::1]:3425"} {
		if p, err := Func(req(h, "")); err != nil || p != nil {
			t.Errorf("%s with NoProxy=none: got (%v, %v), want direct loopback", h, p, err)
		}
	}
	if p, err := Func(req("10.0.0.5:3425", "direct")); err != nil || p != nil {
		t.Errorf("provider direct choice with NoProxy=none: got (%v, %v), want direct", p, err)
	}
	// EnvWith reflects NoProxy=none as loopback-only NO_PROXY.
	envNone := EnvWith("", []string{"HTTPS_PROXY=http://127.0.0.1:7890", "NO_PROXY=10.0.0.0/8"})
	if got := findEnv(envNone, "NO_PROXY"); got != "localhost,127.0.0.1,::1" {
		t.Errorf("EnvWith NoProxy=none: NO_PROXY=%q, want loopback-only", got)
	}

	// Custom mode: keep 192.168/16, *.local, .china.example direct while 10/8 and 172.16/12 go via proxy.
	if err := settings.Save(settings.Settings{Proxy: "127.0.0.1:7890", NoProxy: "192.168.0.0/16, *.local, .china.example"}); err != nil {
		t.Fatal(err)
	}
	if !moved() {
		t.Fatal("Watch did not report NoProxy change to custom list")
	}
	for _, h := range []string{"192.168.131.20:3425", "server.lan:3425", "mac-mini.local:3425", "api.china.example", "localhost:3425", "localhost.:3425"} {
		if p, err := Func(req(h, "")); err != nil || p != nil {
			t.Errorf("%s with custom NoProxy: got (%v, %v), want direct", h, p, err)
		}
	}
	for _, h := range []string{"10.0.0.5:3425", "corp.internal:8080", "172.20.1.1:8080", "100.101.102.103:3425", "api.vendor.example"} {
		if p, err := Func(req(h, "")); err != nil || p == nil || p.Host != "127.0.0.1:7890" {
			t.Errorf("%s with custom NoProxy: got (%v, %v), want proxy 127.0.0.1:7890", h, p, err)
		}
	}
	envCustom := EnvWith("", []string{"HTTPS_PROXY=http://127.0.0.1:7890"})
	if got := findEnv(envCustom, "NO_PROXY"); got != "localhost,127.0.0.1,::1,192.168.0.0/16,.local,.china.example" {
		t.Errorf("EnvWith custom NoProxy: NO_PROXY=%q", got)
	}
}

func findEnv(env []string, key string) string {
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok && k == key {
			return v
		}
	}
	return ""
}
