package agent

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCherryLink(t *testing.T) {
	link := CherryLink("http://127.0.0.1:3425")
	data, ok := strings.CutPrefix(link, CherryScheme+"v=1&data=")
	if !ok {
		t.Fatalf("link = %s", link)
	}
	if strings.ContainsAny(data, "=+/") {
		t.Fatalf("data isn't base64url without padding: %s", data)
	}
	b, err := base64.RawURLEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		ID        string `json:"id"`
		Auth      struct {
			Method string `json:"method"`
			APIKey string `json:"apiKey"`
		} `json:"auth"`
		Endpoints []struct {
			Protocol  string `json:"protocol"`
			BaseURL   string `json:"baseUrl"`
			ModelsURL string `json:"modelsUrl"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Kind != "custom" || p.Name != "Magpie" || p.ID != "magpie" || p.Auth.Method != "apiKey" || p.Auth.APIKey != "magpie-cherry" || len(p.Endpoints) != 4 {
		t.Fatalf("payload = %+v", p)
	}
	want := map[string]string{
		"openai-chat-completions":  "http://127.0.0.1:3425/v1",
		"openai-responses":         "http://127.0.0.1:3425/v1",
		"anthropic-messages":       "http://127.0.0.1:3425/v1",
		"google-generate-content":  "http://127.0.0.1:3425/v1beta",
	}
	for _, e := range p.Endpoints {
		if want[e.Protocol] != e.BaseURL || e.ModelsURL != "http://127.0.0.1:3425/v1/models" {
			t.Fatalf("endpoint %+v, want baseUrl %s and the same /v1/models", e, want[e.Protocol])
		}
		delete(want, e.Protocol)
	}
	if len(want) != 0 {
		t.Fatalf("endpoints missing %v", want)
	}
	// a gateway URL a caller spelled with a trailing slash keeps its /v1
	if e := CherryLink("http://127.0.0.1:3425/"); e == link {
		t.Fatal("a trailing slash went into the endpoints untouched")
	}
}

func TestCherryHas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Data", "cherrystudio.sqlite")
	gw := "http://127.0.0.1:3425"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(path, gw); has || !known {
		t.Fatal("no database, yet has magpie or unknown")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE user_provider (provider_id text PRIMARY KEY, preset_provider_id text, name text NOT NULL, endpoint_configs text, is_enabled integer NOT NULL DEFAULT 1, order_key text NOT NULL, created_at integer NOT NULL, updated_at integer NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(path, gw); has || !known {
		t.Fatal("empty, yet has magpie or unknown")
	}
	if _, err := db.Exec(`INSERT INTO user_provider (provider_id, name, endpoint_configs, order_key, created_at, updated_at)
		VALUES ('p1', 'Other', '{"openai-chat-completions":{"baseUrl":"https://api.example.com/v1"}}', 'a0', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if has, _ := cherryHas(path, gw); has {
		t.Fatal("another provider taken for magpie")
	}
	// a provider of another gateway's address isn't magpie's either
	if _, err := db.Exec(`INSERT INTO user_provider (provider_id, name, endpoint_configs, order_key, created_at, updated_at)
		VALUES ('p2', 'Mine', '{"anthropic-messages":{"baseUrl":"http://127.0.0.1:3426/v1"}}', 'a1', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(path, gw); has || !known {
		t.Fatal("another gateway's provider counted as magpie")
	}
	if _, err := db.Exec(`INSERT INTO user_provider (provider_id, name, endpoint_configs, order_key, created_at, updated_at)
		VALUES ('magpie', 'Magpie', '{"openai-chat-completions":{"baseUrl":"` + gw + `/v1"},"google-generate-content":{"baseUrl":"` + gw + `/v1beta"}}', 'a2', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(path, gw); !has || !known {
		t.Fatal("the gateway's provider not found")
	}
}

// Cherry Studio runs with its database in WAL mode: magpie in the log of a
// running one is still found, and nothing is written in Cherry Studio's
// folder; the poll reads it again only once it or its log changed.
func TestCherryHasClosedWALAndStatus(t *testing.T) {
	gw := "http://127.0.0.1:3425"
	path := filepath.Join(t.TempDir(), "Data", "cherrystudio.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
		CREATE TABLE user_provider (provider_id text PRIMARY KEY, name text NOT NULL, endpoint_configs text, is_enabled integer NOT NULL DEFAULT 1, order_key text NOT NULL, created_at integer NOT NULL, updated_at integer NOT NULL);
		INSERT INTO user_provider (provider_id, name, endpoint_configs, order_key, created_at, updated_at)
		VALUES ('magpie', 'Magpie', '{"openai-chat-completions":{"baseUrl":"` + gw + `/v1"}}', 'a0', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	st := &cherryStatus{}
	before := dirNames(t, filepath.Dir(path))
	// the row is in the log only (no checkpoint), read from a copy
	if has, known := st.read(path, gw); !has || !known {
		t.Fatalf("running Cherry Studio's database: has %v known %v", has, known)
	}
	if after := dirNames(t, filepath.Dir(path)); after != before {
		t.Fatalf("Cherry Studio's folder changed: %s -> %s", before, after)
	}
	if has, known := st.read(path, gw); !has || !known {
		t.Fatal("the kept read lost magpie")
	}
	// Cherry Studio closed: its log checkpointed and gone
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	os.Remove(path + "-wal")
	os.Remove(path + "-shm")
	before = dirNames(t, filepath.Dir(path))
	if has, known := st.read(path, gw); !has || !known {
		t.Fatalf("closed Cherry Studio's database: has %v known %v", has, known)
	}
	if after := dirNames(t, filepath.Dir(path)); after != before {
		t.Fatalf("Cherry Studio's folder changed: %s -> %s", before, after)
	}
}

// A file that is no database, or one of another shape (no user_provider
// table), is unknown, never "not added".
func TestCherryUnreadableIsUnknown(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "cherrystudio.sqlite")
	if err := os.WriteFile(junk, []byte("not a database, Cherry Studio mid-write"), 0o600); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(junk, "http://127.0.0.1:3425"); has || known {
		t.Fatalf("an unreadable database read as has=%v known=%v, want unknown", has, known)
	}
	other := filepath.Join(dir, "other.sqlite")
	db, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE x (a)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if has, known := cherryHas(other, "http://127.0.0.1:3425"); has || known {
		t.Fatalf("no user_provider table read as has=%v known=%v, want unknown", has, known)
	}
}

func TestCherryDetect(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	a := cherry()
	if a.detect() {
		t.Fatal("detected with no Cherry Studio folder")
	}
	cfg, _ := os.UserConfigDir()
	if a.Dir != filepath.Join(cfg, "CherryStudio") {
		t.Fatalf("Cherry Studio's folder %s", a.Dir)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "CherryStudio", "Data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !a.detect() {
		t.Fatal("Cherry Studio's userData not detected")
	}
	if has, known := a.Added(); has || !known {
		t.Fatalf("no database yet: has=%v known=%v, want known no", has, known)
	}
	if a.Import() == "" || !strings.HasPrefix(a.Import(), CherryScheme) {
		t.Fatalf("no import link: %s", a.Import())
	}
}
