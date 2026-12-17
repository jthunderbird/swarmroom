// Package agy reads what Google's Antigravity CLI (agy) keeps on this computer: its list of
// conversations, in ~/.gemini/antigravity-cli/conversation_summaries.db (SQLite).
//
// The database is opened read-only. agy keeps writing it while it runs (write-ahead log), so a
// read may briefly wait for it; a read that fails is reported as no conversations, never an error
// the caller has to show.
//
// What is known of its format comes from agy 1.6.0's schema and the run states compiled into
// its binary (CASCADE_RUN_STATUS_IDLE, RUNNING, BUSY, CANCELING). Values this package does not
// recognize are passed through untouched.
package agy

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Dir is agy's data folder for this user.
func Dir() string {
	if d := os.Getenv("SR_AGY_DIR"); d != "" { // tests
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// Conv is one agy conversation.
type Conv struct {
	ID           string
	Title        string // set by agy or by /rename; may be empty
	Preview      string // the start of the conversation
	Workspaces   []string
	Modified     time.Time
	UserInput    time.Time // the last prompt
	Status       string    // CASCADE_RUN_STATUS_*
	NotFullyIdle bool      // background work is still going
	Killed       bool
	Parent       string // a subagent's parent conversation
	Depth        int    // 0 for a conversation started by a person
	Steps        int
}

// Running is true while the conversation is working on a turn.
func (c Conv) Running() bool {
	s := strings.ToUpper(c.Status)
	return !c.Killed && (c.NotFullyIdle || strings.Contains(s, "RUNNING") || strings.Contains(s, "BUSY") || strings.Contains(s, "CANCELING"))
}

// Name is the conversation's title, or else the first line of its start.
func (c Conv) Name() string {
	t := strings.TrimSpace(c.Title)
	if t == "" {
		t = strings.TrimSpace(c.Preview)
		if i := strings.IndexByte(t, '\n'); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
	}
	if r := []rune(t); len(r) > 80 {
		t = string(r[:79]) + "…"
	}
	return t
}

// Cwd is the conversation's first workspace folder ("" if it has none).
func (c Conv) Cwd() string {
	if len(c.Workspaces) == 0 {
		return ""
	}
	return c.Workspaces[0]
}

// List reads up to limit conversations (0: all), most recently changed first. With topOnly,
// subagents are left out.
func List(ctx context.Context, limit int, topOnly bool) []Conv {
	db := open(ctx, filepath.Join(Dir(), "conversation_summaries.db"))
	if db == nil {
		return nil
	}
	defer db.Close()
	q := `SELECT conversation_id, title, preview, workspace_uris, CAST(last_modified_time AS TEXT),
		CAST(last_user_input_time AS TEXT), status, not_fully_idle, killed, parent_conversation_id,
		nesting_depth, step_count FROM conversation_summaries`
	if topOnly {
		q += ` WHERE nesting_depth = 0 AND parent_conversation_id = ''`
	}
	q += ` ORDER BY last_modified_time DESC`
	if limit > 0 {
		q += ` LIMIT ` + itoa(limit)
	}
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Conv
	for rows.Next() {
		var c Conv
		var ws, mod, in string
		var nfi, killed any
		if rows.Scan(&c.ID, &c.Title, &c.Preview, &ws, &mod, &in, &c.Status, &nfi, &killed, &c.Parent, &c.Depth, &c.Steps) != nil {
			continue
		}
		c.Workspaces = Workspaces(ws)
		c.Modified, c.UserInput = ParseTime(mod), ParseTime(in)
		c.NotFullyIdle, c.Killed = truthy(nfi), truthy(killed)
		out = append(out, c)
	}
	return out
}

func open(ctx context.Context, path string) *sql.DB {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	p := strings.ReplaceAll(path, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "busy_timeout(500)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(1)
	if db.PingContext(ctx) != nil {
		db.Close()
		return nil
	}
	return db
}

var fileURI = regexp.MustCompile(`file://[^\s",\]]+`)

// Workspaces reads workspace_uris: file:// URIs (one or several, possibly as a JSON list), or
// plain paths.
func Workspaces(s string) []string {
	var out []string
	for _, m := range fileURI.FindAllString(s, -1) {
		u, err := url.Parse(m)
		if err != nil {
			continue
		}
		p := u.Path
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' { // file:///C:/x
			p = filepath.FromSlash(p[1:])
		}
		if p != "" {
			out = append(out, strings.TrimRight(p, `/\`))
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' || r == '[' || r == ']' || r == '"' }) {
		if f = strings.TrimSpace(f); f != "" && (strings.HasPrefix(f, "/") || (len(f) > 2 && f[1] == ':')) {
			out = append(out, f)
		}
	}
	return out
}

var timeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

// ParseTime reads a time the way the SQLite driver agy uses stores it.
func ParseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " m=+"); i > 0 { // a Go time.String() with a monotonic reading
		s = s[:i]
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	if t, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", s); err == nil {
		return t
	}
	return time.Time{}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x == "1" || strings.EqualFold(x, "true")
	case []byte:
		return string(x) == "1" || strings.EqualFold(string(x), "true")
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
