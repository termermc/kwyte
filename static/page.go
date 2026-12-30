package static

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/assets"
)

// PageConfig describes an HTML page of an app that has no server for it.
type PageConfig struct {
	// Name is the name of the environment. The default is "page".
	Name string
	// File is a template of html/template, relative to the app's directory. It has the
	// functions of assets.Funcs, such as {{script "main"}}.
	File string
	// Path is the path of the page. The default is /, for index.html. The page /about is in
	// about/index.html.
	Path string
	// Exact is for a page that only answers its path. By default it answers every request
	// for HTML that arrives here, for an app that has its routes in the browser. A server
	// for the files must do the same.
	Exact bool
}

// NewPage returns an environment for a page.
func NewPage(cfg PageConfig) *Page {
	if cfg.Name == "" {
		cfg.Name = "page"
	}
	cfg.Path = "/" + strings.Trim(cfg.Path, "/")
	return &Page{cfg: cfg, log: newLog()}
}

// Page is the environment for a page.
type Page struct {
	cfg  PageConfig
	host *kwyte.Host
	file string
	log  *changeLog
}

// Name implements kwyte.Environment.
func (p *Page) Name() string { return p.cfg.Name }

// Start implements kwyte.Starter.
func (p *Page) Start(_ context.Context, h *kwyte.Host) error {
	p.host = h
	p.file = filepath.Join(h.Dir(), p.cfg.File)
	h.Watch(p.file)
	return nil
}

// Uses implements kwyte.Filter.
func (p *Page) Uses(f kwyte.File) bool { return f.Path == p.file }

// Update implements kwyte.Environment.
func (p *Page) Update(_ context.Context, c kwyte.Change) error {
	if _, err := p.parse(&assets.Manifest{Path: p.host.Root()}); err != nil {
		return err
	}
	if !c.First {
		p.log.add(p.cfg.File)
	}
	return nil
}

func (p *Page) parse(m *assets.Manifest) (*template.Template, error) {
	return template.New(filepath.Base(p.file)).Funcs(assets.New(nil, m).Funcs()).ParseFiles(p.file)
}

func (p *Page) render(m *assets.Manifest) ([]byte, error) {
	t, err := p.parse(m)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = t.Execute(&out, nil)
	return out.Bytes(), err
}

// State implements kwyte.Follower.
func (p *Page) State() string { return p.log.state() }

// Since implements kwyte.Follower.
func (p *Page) Since(string) (string, any) { return p.log.state(), nil }

// Handler implements kwyte.Handler.
func (p *Page) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mine := r.URL.Path == p.cfg.Path || !p.cfg.Exact && strings.Contains(r.Header.Get("Accept"), "text/html")
		if !mine || r.Method != http.MethodGet && r.Method != http.MethodHead || strings.HasPrefix(r.URL.Path, p.host.Root()) {
			next.ServeHTTP(w, r)
			return
		}
		var page []byte
		data, err := p.host.Manifest(r.Context())
		if len(data) > 0 {
			err = nil // the script of the page shows what is wrong
		}
		if r.Context().Err() != nil {
			return
		}
		p.host.Waited(r)
		if err == nil {
			var m *assets.Manifest
			if m, err = assets.ParseManifest(data); err == nil {
				page, err = p.render(m)
			}
		}
		if err != nil {
			p.host.Problem(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
}

// Build implements kwyte.Builder.
func (p *Page) Build(_ context.Context, o *kwyte.Output) error {
	page, err := p.render(o.Manifest())
	if err != nil {
		return err
	}
	return o.WriteRoot(strings.TrimPrefix(path.Join(p.cfg.Path, "index.html"), "/"), page)
}
