package agent

// Cherry Studio (an Electron desktop app for chats and agents) keeps its
// model providers in its own database, so there is nothing for magpie to
// write there. It takes a new one through its provider-import link, which
// the user confirms in Cherry Studio:
//
//	cherrystudio://provider/import?v=1&data=<base64url of the provider's JSON>
//
// So magpie's row is the link, magpie as one custom provider with an
// endpoint for each protocol Cherry Studio speaks, and whether Cherry
// Studio has it already, read from its database and never written.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/sessions"
	_ "github.com/yetone/magpie/internal/sqlitedb"
)

// CherryScheme begins every Cherry Studio import link.
const CherryScheme = "cherrystudio://provider/import?"

// cherryEndpoint is one protocol of the provider a link adds, with the
// base URL each client of the protocol is given (Cherry Studio appends the
// protocol's own path to it) and where its model list is asked.
type cherryEndpoint struct {
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"baseUrl"`
	ModelsURL string `json:"modelsUrl"`
}

// CherryLink is the link that adds the gateway at url to Cherry Studio as
// the provider Magpie, keyed so that its requests are counted as Cherry
// Studio's. The base URLs follow the link spec Cherry Studio's import
// takes: the OpenAI and Anthropic clients get the gateway's /v1 (the
// Anthropic one appends /messages to it), the Google client /v1beta, and
// every protocol reads the same /v1/models. Whether each protocol lands
// as sent is checked in Cherry Studio itself (UNVERIFIED here: the import
// has been read from Cherry Studio's source, not tried end to end).
func CherryLink(url string) string {
	v1 := url + "/v1"
	models := v1 + "/models"
	payload := struct {
		Kind      string           `json:"kind"`
		Name      string           `json:"name"`
		ID        string           `json:"id"`
		Auth      map[string]any   `json:"auth"`
		Endpoints []cherryEndpoint `json:"endpoints"`
	}{
		Kind: "custom", Name: "Magpie", ID: magpieID,
		Auth: map[string]any{"method": "apiKey", "apiKey": agentKeyAt("cherry", url)},
		Endpoints: []cherryEndpoint{
			{"openai-chat-completions", v1, models},
			{"openai-responses", v1, models},
			{"anthropic-messages", v1, models},
			{"google-generate-content", url + "/v1beta", models},
		},
	}
	b, _ := json.Marshal(payload)
	return CherryScheme + "v=1&data=" + base64.RawURLEncoding.EncodeToString(b)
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
