package settings

import "testing"

func TestProxyLANKeepOwnAndRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := Save(Settings{Proxy: "http://127.0.0.1:7890", ProxyLAN: true}); err != nil {
		t.Fatal(err)
	}
	got := Load()
	if !got.ProxyLAN {
		t.Fatal("ProxyLAN did not round-trip")
	}
	from := Settings{ProxyLAN: false}
	from.KeepOwn(got)
	if !from.ProxyLAN {
		t.Fatal("KeepOwn dropped ProxyLAN")
	}
	from = Settings{ProxyLAN: true}
	from.KeepOwn(Settings{})
	if from.ProxyLAN {
		t.Fatal("KeepOwn brought another machine's ProxyLAN")
	}
}
