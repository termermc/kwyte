// Package app is a small site for notes that only a server renders. It has no framework, and
// nothing in it is for development.
package app

import (
	"embed"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"pkg.termer.net/kwyte/assets"
	"pkg.termer.net/kwyte/css"
)

var (
	//go:embed templates
	templates embed.FS
	// The output of a build. It is not used during development.
	//go:embed all:dist
	dist embed.FS
)

var _ = css.Raw(`
:root { --accent: teal }
body {
	font: 16px/1.5 system-ui;
	max-width: 40rem;
	margin: 2rem auto;
}
`)

// Styles are classes for the templates.
var classes = map[string]string{
	"note": css.Class("note", `
		border-left: 3px solid var(--accent);
		padding-left: 1rem;
	`),
}

// Site is a running app.
type Site struct {
	files *assets.Assets

	mu    sync.Mutex
	notes []string
}

// Open opens the app. Notes are only in memory, so they are lost when it closes.
func Open() (*Site, error) {
	files, err := assets.Load(dist, "dist")
	if err != nil {
		return nil, err
	}
	return &Site{files: files, notes: []string{"Buy milk"}}, nil
}

// Handler returns the routes.
func (s *Site) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle(s.files.Path(), s.files)
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("POST /{$}", s.add)
	return http.NewCrossOriginProtection().Handler(mux)
}

func title(count int) string {
	return "Notes (" + strconv.Itoa(count) + ")"
}

func (s *Site) home(w http.ResponseWriter, r *http.Request) { s.render(w, http.StatusOK, "") }

func (s *Site) add(w http.ResponseWriter, r *http.Request) {
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		s.render(w, http.StatusUnprocessableEntity, "A note needs some text.")
		return
	}
	s.mu.Lock()
	s.notes = append(s.notes, text)
	s.mu.Unlock()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Site) render(w http.ResponseWriter, status int, problem string) {
	t, err := template.New("").Funcs(s.files.Funcs()).ParseFS(templates, "templates/*.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'")
	w.WriteHeader(status)
	t.ExecuteTemplate(w, "home.html", map[string]any{
		"Title": title(len(s.notes)), "Notes": s.notes, "Problem": problem, "Class": classes,
	})
}
