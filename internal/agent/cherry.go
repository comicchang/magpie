package agent

// Cherry Studio (an Electron desktop app for chats and agents) keeps its
// model providers in its own database, so there is nothing for magpie to
// write there. It takes a new one through its own provider-import link,
// which the user confirms in Cherry Studio (handlers/providersImport.ts:
// the link lands in its renderer, a popup says what it would add, and on
// the user's yes the provider is created or updated with the key added):
//
//	cherrystudio://providers/api-keys?v=1&data=<base64 of the provider's JSON>
//
// So magpie's row is the link, magpie as one custom OpenAI provider at the
// gateway's /v1, and whether Cherry Studio has it already, read from its
// database and never written.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/sessions"
	_ "github.com/yetone/magpie/internal/sqlitedb"
)

// CherryScheme begins every Cherry Studio import link.
const CherryScheme = "cherrystudio://providers/api-keys?"

// CherryLink is the link that adds the gateway at url to Cherry Studio as
// the provider Magpie, keyed so that its requests are counted as Cherry
// Studio's. The payload is Cherry Studio's own import schema, one custom
// OpenAI provider at the gateway's /v1 — an OpenAI client appends
// /chat/completions to it. Should Cherry Studio one day take several
// endpoints in this payload, a link could carry one per protocol, each
// with the base URL its client is given and /v1/models as its model list:
// Chat Completions and Responses at /v1, Anthropic Messages at /v1 (its
// client there appends /messages), Google Generate Content at /v1beta.
// The data parameter is standard base64, percent-encoded: the reader
// takes its search raw and turns _ and - back to / and + itself, which
// standard base64 never meets, and a + of it left bare would be read as
// a space (URLSearchParams).
func CherryLink(base string) string {
	payload := struct {
		ID      string `json:"id"`
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
		Name    string `json:"name"`
		Type    string `json:"type"`
	}{
		ID: magpieID, BaseURL: base + "/v1", APIKey: agentKeyAt("cherry", base),
		Name: "Magpie", Type: "openai",
	}
	b, _ := json.Marshal(payload)
	return CherryScheme + "v=1&data=" + url.QueryEscape(base64.StdEncoding.EncodeToString(b))
}

// cherryDB is the database Cherry Studio keeps its providers in
// (Data/cherrystudio.sqlite in its Electron userData).
func cherryDB(dir string) string {
	return filepath.Join(dir, "Data", "cherrystudio.sqlite")
}

// cherryHas reports whether Cherry Studio's database at path has magpie
// among its providers: by the id or name the link gives it, or by the
// gateway's address in its endpoints' base URLs. Read untouched, whether
// Cherry Studio runs or not (sessions.OpenUntouched); no database is no,
// and one that can't be read is unknown (known false), never "not added".
func cherryHas(path, gw string) (has, known bool) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, true
	} else if err != nil {
		return false, false
	}
	db, done, err := sessions.OpenUntouched(path)
	if err != nil {
		return false, false
	}
	defer done()
	var n int
	err = db.QueryRow(`SELECT count(*) FROM user_provider
		WHERE provider_id = ? OR lower(name) = ? OR instr(endpoint_configs, ?) > 0`, magpieID, magpieID, gw).Scan(&n)
	if err != nil {
		return false, false
	}
	return n > 0, true
}

// cherryStatus keeps the last read of Cherry Studio's database while
// neither it nor its log changed, for at most reachedFor (a coarse clock
// can miss a write that kept the size), so the Agents page's poll doesn't
// copy a running Cherry Studio's database each time.
type cherryStatus struct {
	mu         sync.Mutex
	gw         string
	db, wal    fileStamp
	at         time.Time
	has, known bool
}

func (s *cherryStatus) read(path, gw string) (bool, bool) {
	db, wal := stampOf(path), stampOf(path+"-wal")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known && s.gw == gw && s.db == db && s.wal == wal && time.Since(s.at) < reachedFor {
		return s.has, s.known
	}
	// a read that failed is tried again on the next poll
	s.has, s.known = cherryHas(path, gw)
	s.gw, s.db, s.wal, s.at = gw, db, wal, time.Now()
	return s.has, s.known
}

// cherryDir is Cherry Studio's Electron userData (~/Library/Application
// Support/CherryStudio on a Mac, %APPDATA%\CherryStudio on Windows,
// ~/.config/CherryStudio on Linux).
func cherryDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "CherryStudio")
}

func cherry() *Agent {
	dir := cherryDir()
	db := cherryDB(dir)
	st := &cherryStatus{}
	return &Agent{
		ID: "cherry", Name: "Cherry Studio", Icon: "cherry",
		// UNVERIFIED: no request of Cherry Studio's has said a User-Agent
		// of its own yet (its providers go through the vendors' SDKs); the
		// key magpie-cherry names its requests to the gateway instead.
		UA: []string{"cherrystudio"},
		Dir: dir, Path: dir,
		detect: func() bool { return dir != "" && isDir(dir) },
		Import: func() string { return CherryLink(gateway.URL()) },
		Added:  func() (bool, bool) { return st.read(db, gateway.URL()) },
	}
}
