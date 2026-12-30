// Package browser is an environment for programs that esgo compiles for browsers. During
// development, changes to functions apply to open pages, and a framework can keep the state
// of its components.
package browser

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"

	"pkg.termer.net/esgo/compiler"
	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/assets"
	"pkg.termer.net/kwyte/hot"
	"pkg.termer.net/kwyte/styles"
)

// Config describes programs for the browser. Those of one environment share code, and a page
// can have several of them.
type Config struct {
	// Name is the name of the environment. The default is "browser".
	Name string
	// Entries are what a page can load.
	Entries []Entry
	// Find returns more entries, for a framework that finds them in the code. Mark says when
	// that is needed again: it returns what in a Go file matters to Find, such as the calls of
	// a function, and must be fast. The default is to never do it again.
	Find func(ctx context.Context) ([]Entry, error)
	Mark func(f kwyte.File) string

	// Refresh is a function of a framework, such as example.com/ui.Refresh, that renders the
	// page again after functions were replaced:
	//
	//	func Refresh(latest, stale js.Value)
	//
	// latest(f) returns the newest version of a function. stale(f, result) says whether a
	// function must be called again, given what it returned before, because more changed than
	// the functions in its result. See package hot. By default, pages load again
	// after each change. The package cannot be main.
	Refresh string
	// Start is JavaScript that replaces how entries start during development. It is a module
	// that exports a function start, which can import ./browser.js. See start.js in this
	// package for the default.
	Start string
	// Modules are the import paths of packages whose modules Start needs. It gets their URLs.
	Modules []string

	// Compiler has more options for esgo, such as Tags. Dir, Development, and Bundle must be
	// empty, because the environment sets them. SourceMaps is for production, since builds for
	// development always have them. Its Output runs before the one below.
	Compiler compiler.Config
	// Output, if set, can change each file. styled has the packages in it that have styles of
	// package css, but is nil during development. See compiler.Config.Output.
	Output func(f *compiler.File, styled []string) error
}

// Entry is a program, or a part of one that pages load when they need it.
type Entry struct {
	// Name identifies the entry in the manifest. It can have letters, digits, - and _.
	Name string
	// Package is the package, as an import path or a path that starts with ./
	Package string
	// Source is the code of a package that does not exist, instead of Package. It can import
	// internal packages of the app.
	Source string
}

// New returns an environment.
func New(cfg Config) *Env {
	if cfg.Name == "" {
		cfg.Name = "browser"
	}
	return &Env{cfg: cfg, compiled: make(chan struct{}), marks: map[string]string{}}
}

// Env is the environment.
type Env struct {
	cfg  Config
	host *kwyte.Host
	hot  *hot.Program

	marks    map[string]string // by file
	find     bool              // the entries may be different
	patterns []string          // of the entries

	mu       sync.Mutex
	compiled chan struct{}     // closed once it is known whether the entries compile
	entries  map[string]string // import paths, by name
	styled   []string
	latest   string // version
	current  string // the version that pages get, which may be older
}

// Name implements kwyte.Environment.
func (e *Env) Name() string { return e.cfg.Name }

// Start implements kwyte.Starter.
func (e *Env) Start(ctx context.Context, h *kwyte.Host) error {
	e.host = h
	if e.cfg.Refresh != "" && splitFunc(e.cfg.Refresh)[0] == "" {
		return fmt.Errorf("Config.Refresh must be a package and a function, not %q", e.cfg.Refresh)
	}
	if c := e.cfg.Compiler; c.Dir != "" || c.Development || c.Bundle {
		return errors.New("Config.Compiler cannot have Dir, Development, or Bundle, because the environment sets them")
	}
	e.find = true
	if e.cfg.Refresh != "" {
		pkg := splitFunc(e.cfg.Refresh)[0]
		pkgs, err := packages.Load(&packages.Config{Context: ctx, Mode: packages.NeedName, Dir: h.Dir(), Env: e.env()}, pkg)
		if err == nil && len(pkgs) == 1 && pkgs[0].Name == "main" {
			return fmt.Errorf("Config.Refresh cannot be in %s, because nothing can import a main package", pkg)
		}
	}
	if h.Development() {
		h.AllowEval()
		cfg := e.compiler(func(*compiler.File) []string { return nil })
		cfg.SourceMaps = true
		e.hot = hot.New(cfg)
	}
	return nil
}

// compiler returns the configuration for esgo. styled says which packages in a file have
// styles.
func (e *Env) compiler(styled func(*compiler.File) []string) compiler.Config {
	cfg := e.cfg.Compiler
	cfg.Dir = e.host.Dir()
	first := cfg.Output
	cfg.Output = func(f *compiler.File) error {
		if first != nil {
			if err := first(f); err != nil {
				return err
			}
		}
		if e.cfg.Output == nil {
			return nil
		}
		return e.cfg.Output(f, styled(f))
	}
	return cfg
}

// env returns the environment variables for the go command.
func (e *Env) env() []string {
	return append(append(os.Environ(), e.cfg.Compiler.Env...), "GOOS=js", "GOARCH=wasm")
}

// splitFunc returns the package and the name of a function, or empty strings.
func splitFunc(s string) [2]string {
	dot := strings.LastIndexByte(s, '.')
	if dot <= strings.LastIndexByte(s, '/') || dot == len(s)-1 {
		return [2]string{}
	}
	return [2]string{s[:dot], s[dot+1:]}
}

// Update implements kwyte.Environment.
func (e *Env) Update(ctx context.Context, c kwyte.Change) error {
	defer func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		select {
		case <-e.compiled:
		default:
			if ctx.Err() == nil { // otherwise the next Update follows
				close(e.compiled)
			}
		}
	}()
	if e.cfg.Mark != nil {
		for _, f := range c.Files {
			mark := ""
			if f.Text != nil {
				mark = e.cfg.Mark(f)
			}
			if mark != e.marks[f.Path] {
				e.marks[f.Path], e.find = mark, true
			}
		}
	}
	for _, f := range c.Files {
		if filepath.Ext(f.Path) == ".mod" || filepath.Ext(f.Path) == ".work" {
			e.find = true
		}
	}
	if e.find {
		p, err := e.prepare(ctx)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.mu.Lock()
		e.entries, e.styled = map[string]string{}, p.styled
		for i, entry := range p.entries {
			e.entries[entry.Name] = p.paths[i]
		}
		if !e.has(e.current) {
			// Programs already know the new ones, so pages can ask for them.
			select {
			case <-e.compiled:
				e.compiled = make(chan struct{})
			default:
			}
		}
		e.mu.Unlock()
		e.patterns, e.find = p.patterns, false
	}
	e.host.Described()
	if len(e.entries) == 0 {
		return nil
	}
	version, err := e.hot.Compile(e.patterns...)
	if err != nil {
		return problems(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.latest = version
	// Only changes that apply to pages do not wait for the others. See Commit.
	if from := e.hot.Version(e.current); from == nil || len(hot.Plan(from, from, e.hot.Version(version), hot.NeedsReload).Reload) == 0 {
		e.current = version
	}
	return nil
}

// problems returns the errors of the compiler as a list.
func problems(err error) error {
	list, ok := errors.AsType[compiler.Errors](err)
	if !ok {
		return err
	}
	var errs kwyte.Errors
	for _, d := range list {
		errs = append(errs, d.String())
	}
	return errs
}

// has reports whether a version has all entries. e.mu must be locked.
func (e *Env) has(version string) bool {
	v := e.hot.Version(version)
	if v == nil {
		return false
	}
	files := map[string]bool{}
	for _, f := range v.Files {
		files[f.Package] = true
	}
	for _, pkg := range e.entries {
		if !files[pkg] {
			return false
		}
	}
	return true
}

// Commit implements kwyte.Committer.
func (e *Env) Commit() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.current = e.latest
}

// State implements kwyte.Follower. Only scripts know which version a page has.
func (e *Env) State() string { return "" }

// update is for browser.js.
type update struct {
	Update hot.Update `json:"update"`
}

// Since implements kwyte.Follower. The state has the version that the page loaded, and the one
// to which it was updated since.
func (e *Env) Since(state string) (string, any) {
	loaded, applied, _ := strings.Cut(state, ".")
	e.mu.Lock()
	now := e.current
	e.mu.Unlock()
	if now == applied {
		return state, nil
	}
	next := loaded + "." + now
	base, from, to := e.hot.Version(loaded), e.hot.Version(applied), e.hot.Version(now)
	if base == nil || from == nil || to == nil {
		return next, update{hot.Update{Reload: []string{"the page has a version that is not known anymore"}}}
	}
	return next, update{hot.Plan(base, from, to, hot.NeedsReload)}
}

// Describe implements kwyte.Describer.
func (e *Env) Describe(m *assets.Manifest) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m.Entries == nil {
		m.Entries = map[string]assets.Entry{}
	}
	for name := range e.entries {
		m.Entries[name] = assets.Entry{File: "@" + e.cfg.Name + "/start/" + name + ".js"}
	}
	m.Styled = append(m.Styled, e.styled...)
}

var (
	//go:embed start.js
	startJS string
	//go:embed browser.js
	browserJS string
)

// Handler implements kwyte.Handler.
func (e *Env) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, e.host.Path())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		switch name {
		case "start.js":
			if e.cfg.Start != "" {
				kwyte.SendScript(w, e.cfg.Start)
			} else {
				kwyte.SendScript(w, startJS)
			}
			return
		case "browser.js":
			kwyte.SendScript(w, browserJS)
			return
		case "hot.js":
			kwyte.SendScript(w, hot.Client())
			return
		}
		if entry, ok := strings.CutPrefix(name, "start/"); ok {
			e.mu.Lock()
			compiled := e.compiled
			e.mu.Unlock()
			select {
			case <-compiled:
			case <-r.Context().Done():
				return
			}
			if text, ok := e.start(strings.TrimSuffix(entry, ".js")); ok {
				kwyte.SendScript(w, text)
				return
			}
			http.NotFound(w, r)
			return
		}
		http.StripPrefix(strings.TrimSuffix(e.host.Path(), "/"), e.hot).ServeHTTP(w, r)
	})
}

// start returns the script that loads an entry. All modules of a page have the same version,
// also those that load later, so URLs in HTML do not have one.
func (e *Env) start(entry string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.entries[entry] == "" {
		return "", false
	}
	files := map[string]string{} // by package
	version := e.current
	if v := e.hot.Version(version); v != nil {
		for _, f := range v.Files {
			files[f.Package] = f.Path
		}
	}
	if !e.has(version) {
		version = "" // it never compiled, or not since there is one of the entries
	}
	base := e.host.Path() + "@" + version + "/"
	entries, modules := map[string]string{}, map[string]string{}
	options := map[string]any{"environment": e.cfg.Name, "entry": entry, "version": version, "states": e.host.States(), "entries": entries, "modules": modules}
	if version != "" {
		options["base"] = base
		for name, pkg := range e.entries {
			if files[pkg] != "" {
				entries[name] = base + files[pkg]
			}
		}
		for _, pkg := range e.cfg.Modules {
			if files[pkg] != "" {
				modules[pkg] = base + files[pkg]
			}
		}
		if f := splitFunc(e.cfg.Refresh); f[0] != "" && files[f[0]] != "" {
			options["refresh"] = map[string]string{"url": base + files[f[0]], "name": f[1]}
		}
	}
	data, err := json.Marshal(options, json.Deterministic(true))
	if err != nil {
		panic(err) // not possible for strings
	}
	return "import { start } from \"../start.js\"\nawait start(" + string(data) + ")\n", true
}

// prepared is what the compiler needs.
type prepared struct {
	entries  []Entry
	patterns []string // of the entries
	paths    []string // import paths of the entries
	styled   []string // packages with styles that they use
}

var validName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// prepare finds the entries, and writes those that have only their code.
func (e *Env) prepare(ctx context.Context) (*prepared, error) {
	p := &prepared{entries: slices.Clone(e.cfg.Entries)}
	if e.cfg.Find != nil {
		more, err := e.cfg.Find(ctx)
		if err != nil {
			return nil, err
		}
		p.entries = append(p.entries, more...)
	}
	seen, keep := map[string]bool{}, []string{}
	for _, entry := range p.entries {
		if !validName.MatchString(entry.Name) {
			return nil, fmt.Errorf("%q cannot be the name of an entry", entry.Name)
		}
		if seen[strings.ToLower(entry.Name)] { // file systems can ignore case
			return nil, fmt.Errorf("there are two entries with the name %q", entry.Name)
		}
		seen[strings.ToLower(entry.Name)] = true
		if entry.Source == "" {
			p.patterns = append(p.patterns, entry.Package)
			continue
		}
		if err := e.host.WriteFile(entry.Name+"/"+entry.Name+".go", entry.Source); err != nil {
			return nil, err
		}
		keep = append(keep, entry.Name)
		p.patterns = append(p.patterns, "./"+e.host.Work()+"/"+entry.Name)
	}
	if err := e.host.KeepOnly(keep...); err != nil {
		return nil, err
	}
	if len(p.patterns) == 0 {
		return p, nil
	}
	pkgs, err := packages.Load(&packages.Config{
		Context: ctx, Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps, Dir: e.host.Dir(),
		Env: e.env(), BuildFlags: []string{"-tags=" + strings.Join(append([]string{"esgo"}, e.cfg.Compiler.Tags...), ",")},
	}, p.patterns...)
	if err != nil {
		return nil, err
	}
	for _, pattern := range p.patterns {
		full := filepath.Join(e.host.Dir(), filepath.FromSlash(pattern))
		i := slices.IndexFunc(pkgs, func(p *packages.Package) bool {
			return p.PkgPath == pattern || len(p.GoFiles) > 0 && filepath.Dir(p.GoFiles[0]) == full
		})
		if i < 0 {
			return nil, fmt.Errorf("%s is not a package for the browser", pattern)
		}
		p.paths = append(p.paths, pkgs[i].PkgPath)
	}
	packages.Visit(pkgs, nil, func(q *packages.Package) {
		if q.Imports["pkg.termer.net/kwyte/css"] != nil {
			p.styled = append(p.styled, q.PkgPath)
		}
	})
	slices.Sort(p.styled)
	return p, nil
}

// Build implements kwyte.Builder.
func (e *Env) Build(ctx context.Context, o *kwyte.Output) error {
	p, err := e.prepare(ctx)
	if err != nil || len(p.entries) == 0 {
		return err
	}
	if err := styles.Check(ctx, e.host.Dir(), p.styled); err != nil {
		return err
	}
	stylesIn := func(f *compiler.File) []string {
		pkgs := slices.DeleteFunc(append(slices.Clone(f.Packages), f.Package), func(q string) bool { return !slices.Contains(p.styled, q) })
		slices.Sort(pkgs)
		return slices.Compact(pkgs)
	}
	cfg := e.compiler(stylesIn)
	cfg.Bundle, cfg.Development = !o.Development(), o.Development()
	cfg.SourceMaps = cfg.SourceMaps || o.Development()
	res, err := compiler.Compile(cfg, p.patterns...)
	if err != nil {
		return problems(err)
	}
	for _, d := range res.Warnings {
		e.host.Logf("%s", d)
	}

	// Two environments can have modules with the same names, which only differ in a bundle.
	prefix := ""
	if o.Development() {
		prefix = e.cfg.Name + "/"
	}
	m := o.Manifest()
	files := map[string]*compiler.File{}
	entries := map[string]string{} // by package
	for i := range res.Files {
		f := &res.Files[i]
		files[f.Path] = f
		if f.Package != "" && slices.Contains(res.Entries, f.Path) {
			entries[f.Package] = f.Path
		}
		if err := o.Write(prefix+f.Path, []byte(f.Code)); err != nil {
			return err
		}
		if f.SourceMap != "" {
			if err := o.Write(prefix+f.Path+".map", []byte(f.SourceMap)); err != nil {
				return err
			}
		}
	}
	if m.Entries == nil {
		m.Entries = map[string]assets.Entry{}
	}
	for i, entry := range p.entries {
		file := entries[p.paths[i]]
		if file == "" {
			return fmt.Errorf("the compiler has no output for %s", p.paths[i])
		}
		if _, ok := m.Entries[entry.Name]; ok {
			return fmt.Errorf("another environment also has an entry with the name %q", entry.Name)
		}
		out := assets.Entry{File: prefix + file}
		seen := map[string]bool{file: true}
		used := map[string]bool{}
		for list := []string{file}; len(list) > 0; list = list[1:] {
			for _, pkg := range stylesIn(files[list[0]]) {
				used[pkg] = true
			}
			for _, imp := range files[list[0]].Imports {
				if files[imp.Path] != nil && !imp.Dynamic && !seen[imp.Path] {
					seen[imp.Path] = true
					out.Imports = append(out.Imports, path.Join(prefix, imp.Path))
					list = append(list, imp.Path)
				}
			}
		}
		out.Styles = slices.Sorted(maps.Keys(used))
		m.Entries[entry.Name] = out
	}
	m.Styled = append(m.Styled, p.styled...)
	return nil
}
