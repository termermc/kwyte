//go:build !js

// Package assets finds and serves the files of a build, such as scripts, style sheets, and
// images:
//
//	//go:embed all:dist
//	var dist embed.FS
//
//	site, err := assets.Load(dist, "dist")
//	http.Handle(site.Path(), site)
//	page.Execute(w, ...) // with site.Funcs()
//
// During development the same program gets the URLs of the development server, so it needs
// no build then, and dist can be empty.
package assets

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"pkg.termer.net/kwyte/css"
	"pkg.termer.net/kwyte/internal/control"
)

// ManifestFile is the default name of a build's manifest.
const ManifestFile = "manifest.json"

// Manifest describes the output of a build, or what a development server has.
type Manifest struct {
	// Path is the path of the URLs of all files, with a slash at both ends.
	Path string `json:"path"`
	// Entries are the programs for the browser, by name.
	Entries map[string]Entry `json:"entries,omitempty"`
	// Files has the current name of each static file and style sheet, by its original one.
	Files map[string]string `json:"files,omitempty"`
	// Sheets has the files of the sheets of package css, by the name of the sheet, if the
	// build wrote them. Otherwise the program has them.
	Sheets map[string]string `json:"sheets,omitempty"`
	// Styled has the Go packages whose code is in the browser, and that have styles.
	Styled []string `json:"styled,omitempty"`
	// Development is set for output that is not for production.
	Development bool `json:"development,omitempty"`
	// Styles is where a development server has the sheets of package css, or empty.
	Styles string `json:"styles,omitempty"`
}

// Entry is a program for the browser. The names of files are relative to Manifest.Path.
type Entry struct {
	File    string   `json:"file"`
	Imports []string `json:"imports,omitempty"` // the files that it always loads
	// Styles has the Go packages in these files that have styles.
	Styles []string `json:"styles,omitempty"`
}

// ParseManifest parses a manifest, and checks that it is from this version of Kwyte.
func ParseManifest(data []byte) (*Manifest, error) {
	m := &Manifest{}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, fmt.Errorf("assets: invalid manifest: %w", err)
	}
	if len(m.Path) < 3 || m.Path[0] != '/' || m.Path[len(m.Path)-1] != '/' {
		return nil, errors.New("assets: the manifest is not from this version of Kwyte")
	}
	return m, nil
}

// Assets are the files of a build.
type Assets struct {
	files    http.Handler
	manifest *Manifest // nil during development, when it can change
	path     string
}

// Load returns the assets that a build wrote to the directory dir in files. During
// development it ignores both.
func Load(files fs.FS, dir string) (*Assets, error) {
	if control.Load() != nil {
		return development()
	}
	sub, err := fs.Sub(files, path.Clean(dir))
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(sub, ManifestFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("assets: there is no build in %s: %w", dir, err)
	}
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(data)
	if err != nil {
		return nil, err
	}
	return New(sub, m), nil
}

// New returns the assets of a manifest. files has them at the paths of their URLs.
func New(files fs.FS, m *Manifest) *Assets {
	return &Assets{files: http.FileServerFS(files), manifest: m, path: m.Path}
}

func development() (*Assets, error) {
	m, err := ParseManifest(control.Manifest())
	if err != nil {
		return nil, err
	}
	return &Assets{files: http.NotFoundHandler(), path: m.Path}, nil
}

// Manifest returns the manifest, which must not be changed. During development, another
// call can return another one.
func (a *Assets) Manifest() *Manifest {
	if a.manifest != nil {
		return a.manifest
	}
	m, err := ParseManifest(control.Manifest())
	if err != nil {
		return &Manifest{Path: a.path, Development: true}
	}
	return m
}

// Path returns the path of the URLs of all files, with a slash at both ends, such as
// /_app/.
func (a *Assets) Path() string { return a.path }

// ServeHTTP serves the files, which browsers can cache forever, because their names have a
// hash.
func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, a.path)
	if !ok || name == "" || strings.HasSuffix(name, "/") {
		http.NotFound(w, r) // instead of a list of the files
		return
	}
	if a.manifest == nil {
		// Requests of browsers for this never arrive here.
		if name == control.StylesPath {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(css.Rules())
			return
		}
		http.NotFound(w, r)
		return
	}
	cache := "public, max-age=31536000, immutable"
	if a.manifest.Development {
		cache = "no-cache"
	}
	if file, ok := a.manifest.Files[name]; ok && file != name {
		// The original name, for example in the CSS of package css. The hash is in the other.
		cache = "no-cache"
		w.Header().Set("ETag", strconv.Quote(file))
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = a.path+file, ""
	}
	if strings.HasSuffix(name, ".css") && len(a.manifest.Sheets) == 0 {
		for _, f := range css.Files() {
			if f.Name() == name {
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
				w.Header().Set("Cache-Control", cache)
				io.WriteString(w, f.Text)
				return
			}
		}
	}
	// A missing file must not be cached.
	a.files.ServeHTTP(&found{w, cache}, r)
}

type found struct {
	http.ResponseWriter
	cache string
}

func (w *found) WriteHeader(status int) {
	if status < 400 {
		w.Header().Set("Cache-Control", w.cache)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *found) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// URL returns the URL of a static file, given its original name, such as logo.svg. If there
// is no such file, nor is there anything at the URL.
func (a *Assets) URL(name string) string {
	name = strings.TrimPrefix(name, "/")
	if file, ok := a.Manifest().Files[name]; ok {
		name = file
	}
	return a.path + (&url.URL{Path: name}).EscapedPath()
}

// Script returns the elements that load a program for the browser, given the name of its
// entry.
func (a *Assets) Script(name string) (template.HTML, error) {
	e, ok := a.Manifest().Entries[name]
	if !ok {
		return "", fmt.Errorf("assets: there is no entry %q", name)
	}
	var b strings.Builder
	for _, file := range e.Imports {
		b.WriteString(`<link rel="modulepreload" href="` + html.EscapeString(a.path+file) + `">`)
	}
	b.WriteString(`<script type="module" src="` + html.EscapeString(a.path+e.File) + `"></script>`)
	return template.HTML(b.String()), nil
}

// Stylesheet returns the element that loads a static style sheet, given its name.
func (a *Assets) Stylesheet(name string) template.HTML { return link(a.URL(name)) }

func link(url string) template.HTML {
	return template.HTML(`<link rel="stylesheet" href="` + html.EscapeString(url) + `">`)
}

// Styles returns the elements that load sheets of package css. Without names it is all of
// them, with css.Global first.
func (a *Assets) Styles(sheets ...string) (template.HTML, error) {
	m := a.Manifest()
	names := sheets
	if len(names) == 0 {
		if len(m.Sheets) > 0 {
			for name := range m.Sheets {
				names = append(names, name)
			}
		} else {
			for _, f := range css.Files() {
				names = append(names, f.Sheet)
			}
		}
		slices.SortFunc(names, func(a, b string) int {
			if (a == css.GlobalName) != (b == css.GlobalName) {
				if a == css.GlobalName {
					return -1
				}
				return 1
			}
			return strings.Compare(a, b)
		})
	}
	var b strings.Builder
	for _, name := range names {
		url, err := a.sheetURL(m, name)
		if err != nil {
			return "", err
		}
		b.WriteString(string(link(url)))
	}
	return template.HTML(b.String()), nil
}

func (a *Assets) sheetURL(m *Manifest, sheet string) (string, error) {
	if m.Styles != "" {
		return a.path + m.Styles + sheet + ".css", nil
	}
	if file, ok := m.Sheets[sheet]; ok {
		return a.path + file, nil
	}
	for _, f := range css.Files() {
		if f.Sheet == sheet {
			return a.path + f.Name(), nil
		}
	}
	return "", fmt.Errorf("assets: there is no style sheet %q", sheet)
}

// Funcs returns functions for templates of html/template:
//
//	{{asset "logo.svg"}}         URL
//	{{stylesheet "site.css"}}    Stylesheet
//	{{styles}} {{styles "blog"}} Styles
//	{{script "main"}}            Script
func (a *Assets) Funcs() template.FuncMap {
	return template.FuncMap{"asset": a.URL, "stylesheet": a.Stylesheet, "styles": a.Styles, "script": a.Script}
}
