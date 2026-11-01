package agent

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cherryHandlerData reads the data parameter the way Cherry Studio's
// providersImport handler does: its search raw, _ and - turned back to +
// and / (as its replaceAll does, a no-op on standard base64), then base64.
func cherryHandlerData(t *testing.T, link string) []byte {
	t.Helper()
	raw, ok := strings.CutPrefix(link, CherryScheme)
	if !ok {
		t.Fatalf("link = %s", link)
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	if v.Get("v") != "1" || len(v) != 2 {
		t.Fatalf("query = %v", v)
	}
	data := strings.NewReplacer("_", "+", "-", "/").Replace(v.Get("data"))
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCherryLink(t *testing.T) {
	link := CherryLink("http://127.0.0.1:3425")
	if !strings.HasPrefix(link, "cherrystudio://providers/api-keys?v=1&data=") {
		t.Fatalf("link = %s", link)
	}
	b := cherryHandlerData(t, link)
	var p struct {
		ID      string `json:"id"`
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
		Name    string `json:"name"`
		Type    string `json:"type"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.ID != "magpie" || p.BaseURL != "http://127.0.0.1:3425/v1" || p.APIKey != "magpie-cherry" || p.Name != "Magpie" || p.Type != "openai" {
		t.Fatalf("payload = %+v", p)
	}
	// the data parameter is percent-encoded standard base64: a + of it
	// never reads as a space, and the handler's own _/- unescaping never
	// meets it
	data := link[strings.Index(link, "data=")+len("data="):]
	if strings.ContainsAny(data, " +-_") {
		t.Fatalf("data parameter holds %q, want percent-encoded standard base64", data)
	}
}

// A payload whose base64 holds + and / (a longer gateway address makes
// one) survives the reader: the percent-encoded data parameter decodes
// back to the same JSON through the handler's own steps.
func TestCherryLinkRoundTripsPlusAndSlash(t *testing.T) {
	link := CherryLink("http://192.168.1.20:34251")
	data := link[strings.Index(link, "data=")+len("data="):]
	if !strings.ContainsAny(data, "%2F%2B") {
		t.Skip("the payload's base64 happens to hold neither / nor +")
	}
	b := cherryHandlerData(t, link)
	var p struct {
		BaseURL string `json:"baseUrl"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.BaseURL != "http://192.168.1.20:34251/v1" {
		t.Fatalf("base URL %q", p.BaseURL)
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
		VALUES ('p2', 'Mine', '{"openai-chat-completions":{"baseUrl":"http://127.0.0.1:3426/v1"}}', 'a1', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if has, known := cherryHas(path, gw); has || !known {
		t.Fatal("another gateway's provider counted as magpie")
	}
	if _, err := db.Exec(`INSERT INTO user_provider (provider_id, name, endpoint_configs, order_key, created_at, updated_at)
		VALUES ('magpie', 'Magpie', '{"openai-chat-completions":{"baseUrl":"` + gw + `/v1"}}', 'a2', 1, 1)`); err != nil {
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
