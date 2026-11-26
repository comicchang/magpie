package settings

import "testing"

func TestNoProxyKeepOwnAndRememberCustom(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const custom = "192.168.0.0/16, *.local"
	if err := Save(Settings{Proxy: "http://127.0.0.1:7890", NoProxy: custom}); err != nil {
		t.Fatal(err)
	}
	got := Load()
	if got.NoProxy != custom || got.NoProxyCustom != custom {
		t.Fatalf("custom save: NoProxy=%q NoProxyCustom=%q", got.NoProxy, got.NoProxyCustom)
	}
	// Switching to "none" or "" preserves NoProxyCustom.
	for _, next := range []string{"NONE", ""} {
		s := Load()
		s.NoProxy = next
		if err := Save(s); err != nil {
			t.Fatal(err)
		}
		got = Load()
		want := next
		if next == "NONE" {
			want = "none"
		}
		if got.NoProxy != want || got.NoProxyCustom != custom {
			t.Fatalf("switch to %q: NoProxy=%q NoProxyCustom=%q", next, got.NoProxy, got.NoProxyCustom)
		}
	}
	// KeepOwn preserves this computer's NoProxy / NoProxyCustom across sync.
	cur := Settings{NoProxy: "none", NoProxyCustom: custom}
	from := Settings{NoProxy: "10.0.0.0/8", NoProxyCustom: "10.0.0.0/8"}
	from.KeepOwn(cur)
	if from.NoProxy != "none" || from.NoProxyCustom != custom {
		t.Fatalf("KeepOwn did not keep local NoProxy: %+v", from)
	}
}
