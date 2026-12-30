package kwyte

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The names of the files for pages, and of the stream of events, after Config.Path.
const (
	clientPath = "@kwyte/client.js"
	pagePath   = "@kwyte/page.js"
	eventsPath = "@kwyte/events"
	// problemPath is for pages of Host.Problem, if others have another script.
	problemPath = "@kwyte/problem.js"
)

var (
	//go:embed client.js
	clientJS string
	//go:embed page.js
	pageJS string
)

const problemJS = "import { follow, names, reload } from \"./client.js\"\nfor (const name of names) follow(name, { changed: () => reload(name + \" changed\") })\n"

// pages serves what pages need during development, and adds it to HTML.
func (s *Server) pages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, ok := strings.CutPrefix(r.URL.Path, s.cfg.Path); ok {
			switch name {
			case clientPath:
				SendScript(w, clientJS)
			case problemPath:
				SendScript(w, problemJS)
			case pagePath:
				if s.cfg.Script != "" {
					SendScript(w, s.cfg.Script)
				} else {
					SendScript(w, pageJS)
				}
			case eventsPath:
				s.events(w, r)
			default:
				next.ServeHTTP(w, r)
			}
			return
		}
		p := &page{ResponseWriter: w, server: s, states: s.states(), method: r.Method}
		if !s.cfg.NoScript && r.Method != http.MethodHead {
			switch dest := r.Header.Get("Sec-Fetch-Dest"); dest {
			case "document", "iframe", "frame":
				p.wants = true
			case "": // an old browser, or a site without HTTPS that is not localhost
				p.wants = strings.Contains(r.Header.Get("Accept"), "text/html")
			}
		}
		if p.wants {
			r.Header.Del("Accept-Encoding") // so that the script can be added
		}
		next.ServeHTTP(p, r.WithContext(context.WithValue(r.Context(), pageKey{}, p)))
		p.finish()
	})
}

type pageKey struct{}

// Waited must be called by a Handler that made a request wait for a newer version, before it
// answers. Otherwise the page would seem to be older than it is, and load again.
func (h *Host) Waited(r *http.Request) {
	if p, ok := r.Context().Value(pageKey{}).(*page); ok {
		p.states = p.server.states()
	}
}

// SendScript responds with JavaScript that must not be cached.
func SendScript(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, text)
}

// page is a response that may be a page.
type page struct {
	http.ResponseWriter
	server         *Server
	states, method string
	wants          bool // a script, if it is HTML

	wrote  bool
	script string // to add
	start  []byte // what was written before there was a place for it
}

func (p *page) Unwrap() http.ResponseWriter { return p.ResponseWriter }

func (p *page) WriteHeader(status int) {
	if p.wrote || status < 200 {
		p.ResponseWriter.WriteHeader(status)
		return
	}
	p.wrote = true
	h := p.Header()
	states := p.states
	if p.method == http.MethodPost {
		states += "&@sent=1" // see reload in client.js
	}
	h.Add("Server-Timing", `kwyte;desc="`+states+`"`)
	isHTML := strings.HasPrefix(h.Get("Content-Type"), "text/html")
	if p.wants && isHTML && h.Get("Content-Encoding") == "" && status != http.StatusNotModified && status != http.StatusNoContent {
		h.Del("Content-Length")
		p.script = `<script type="module" src="` + p.server.cfg.Path + pagePath + `"></script>`
	}
	for i, policy := range h["Content-Security-Policy"] {
		if p.server.eval.Load() {
			policy = allow(policy, "script-src", "'unsafe-eval'")
		}
		if p.script != "" {
			if m := nonce.FindStringSubmatch(policy); m != nil {
				p.script = strings.Replace(p.script, "<script ", `<script nonce="`+html.EscapeString(m[1])+`" `, 1)
			} else {
				policy = allow(policy, "script-src", "'self'")
			}
		}
		if p.script != "" || isHTML && p.server.cfg.NoScript {
			policy = allow(policy, "connect-src", "'self'")
		}
		h["Content-Security-Policy"][i] = policy
	}
	p.ResponseWriter.WriteHeader(status)
}

var (
	nonce = regexp.MustCompile(`'nonce-([^']+)'`)
	// The script comes after one of these, whichever is last. HTML can leave them out.
	opening = regexp.MustCompile(`(?i)^(?:\x{FEFF})?(?:\s|<!--(?s:.*?)-->)*(?:<!doctype[^>]*>)?(?:\s|<!--(?s:.*?)-->)*(?:<html(?:\s(?:[^>"']|"[^"]*"|'[^']*')*)?>)?(?:\s|<!--(?s:.*?)-->)*(?:<head(?:\s(?:[^>"']|"[^"]*"|'[^']*')*)?>)?`)
	tag     = regexp.MustCompile(`^<(/?[a-zA-Z][^\s>]*)[\s>]`)
)

// place returns where the script goes, and whether that is certain.
func place(text []byte) (at int, ok bool) {
	at = len(opening.Find(text))
	rest := bytes.TrimSpace(text[at:])
	if len(rest) == 0 || len(text) < 3 { // there could be a byte order mark
		return at, false
	}
	if rest[0] != '<' {
		return at, true
	}
	m := tag.FindSubmatch(rest)
	return at, m != nil && !strings.EqualFold(string(m[1]), "html") && !strings.EqualFold(string(m[1]), "head")
}

// maxStart limits how much is kept while waiting for the start of the page.
const maxStart = 16 << 10

func (p *page) Write(b []byte) (int, error) {
	if !p.wrote {
		if p.Header().Get("Content-Type") == "" {
			p.Header().Set("Content-Type", http.DetectContentType(b))
		}
		p.WriteHeader(http.StatusOK)
	}
	if p.script == "" {
		return p.ResponseWriter.Write(b)
	}
	p.start = append(p.start, b...)
	at, ok := place(p.start)
	if !ok && len(p.start) < maxStart {
		return len(b), nil // the rest follows
	}
	return len(b), p.add(at)
}

// add writes what was kept, with the script.
func (p *page) add(at int) error {
	text := slices.Concat(p.start[:at], []byte(p.script), p.start[at:])
	p.start, p.script = nil, ""
	_, err := p.ResponseWriter.Write(text)
	return err
}

// Flush implements http.Flusher.
func (p *page) Flush() {
	if !p.wrote {
		p.WriteHeader(http.StatusOK)
	}
	http.NewResponseController(p.ResponseWriter).Flush()
}

// finish writes what is left of a page that is short.
func (p *page) finish() {
	if p.script != "" && len(bytes.TrimSpace(p.start)) > 0 {
		at, _ := place(p.start)
		p.add(at)
	}
}

// allow adds a source to a directive of a Content-Security-Policy.
func allow(header, directive, source string) string {
	policies := strings.Split(header, ",")
	for i, policy := range policies {
		parts := strings.Split(policy, ";")
		find := func(name string) int {
			return slices.IndexFunc(parts, func(p string) bool {
				f := strings.Fields(p)
				return len(f) > 0 && strings.EqualFold(f[0], name)
			})
		}
		at := find(directive)
		if at < 0 {
			if at = find("default-src"); at < 0 {
				continue // everything is allowed
			}
			parts = append(parts, " "+directive+" "+strings.Join(strings.Fields(parts[at])[1:], " "))
			at = len(parts) - 1
		}
		sources := slices.DeleteFunc(strings.Fields(parts[at]), func(s string) bool { return s == "'none'" || s == source })
		parts[at] = " " + strings.Join(append(sources, source), " ")
		policies[i] = strings.Join(parts, ";")
	}
	return strings.TrimSpace(strings.Join(policies, ","))
}

// message is what a page gets. Only what changed is set.
type message struct {
	Errors *[]string         `json:"errors,omitzero"`
	States map[string]string `json:"states,omitempty"` // new ones, by environment
	Data   map[string]any    `json:"data,omitempty"`   // from Follower.Since
	Order  []string          `json:"order,omitempty"`  // of States
}

// events tells a page about changes for as long as it is connected. The page says which
// states it has. The ID of the last event has them too, which browsers send when they
// connect again.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	query := r.FormValue("states")
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		query = last
	}
	has, err := url.ParseQuery(query)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	flush := http.NewResponseController(w).Flush
	if flush() != nil {
		return
	}
	shown := "\x00" // the first message always has the errors, since the page could have old ones
	for {
		s.mu.Lock()
		changed := s.changed
		s.mu.Unlock()
		var m message
		for _, member := range s.members {
			name := member.env.Name()
			f, ok := member.env.(Follower)
			if !ok || !has.Has(name) {
				continue
			}
			old := has.Get(name)
			var now string
			var data any
			if old == unknown {
				now = f.State()
			} else {
				now, data = f.Since(old)
			}
			if old == now {
				continue
			}
			if m.States == nil {
				m.States, m.Data = map[string]string{}, map[string]any{}
			}
			if old != unknown {
				m.Data[name] = data
			}
			m.States[name] = now
			m.Order = append(m.Order, name)
			has.Set(name, now)
		}
		errs := s.errors()
		if text := strings.Join(errs, "\n"); text != shown {
			shown = text
			m.Errors = &errs
		}
		if m.Errors != nil || m.States != nil {
			data, err := json.Marshal(m)
			if err != nil {
				s.cfg.Log.Print("kwyte: ", err)
				return
			}
			fmt.Fprintf(w, "id: %s\ndata: %s\n\n", has.Encode(), data)
			if flush() != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
	}
}

// unknown is the state of a page that does not know it. It gets the current one, and
// nothing else.
const unknown = "?"

// Problem responds with a page that shows the current errors, or some text if there are
// none. It loads again after a change.
func (h *Host) Problem(w http.ResponseWriter, status int, text string) {
	errs := []string{text}
	if h.server != nil {
		if list := h.server.errors(); len(list) > 0 {
			errs = list
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	script := ""
	if h.cfg.NoScript || h.cfg.Script != "" {
		script = `<script type="module" src="` + h.cfg.Path + problemPath + `"></script>`
	}
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Error</title>%s</head><body><pre id="kwyte-errors">%s</pre></body></html>`,
		script, html.EscapeString(strings.Join(errs, "\n")))
}
