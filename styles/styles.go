// Package styles is an environment for package css. During development, a change to only CSS
// appears on open pages without building anything.
package styles

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/assets"
	"pkg.termer.net/kwyte/css"
)

// Config describes the styles of an app.
type Config struct {
	// Packages has patterns of packages, such as ./..., for an app without a server. Kwyte
	// then runs a small program that has only the styles of these, and a build writes them
	// to files. By default they come from the server, which also serves them in production.
	Packages []string
	// Rules, if set, returns the styles instead, for a tool that imports the packages that
	// have them. It is css.Rules then. If the app also has a server, its styles replace
	// these during development.
	Rules func() []css.Rule
}

// own reports whether the styles do not come from a server.
func (cfg *Config) own() bool { return len(cfg.Packages) > 0 || cfg.Rules != nil }

// New returns an environment with the name "styles".
func New(cfg Config) *Env { return &Env{cfg: cfg} }

// Env is the environment.
type Env struct {
	cfg  Config
	host *kwyte.Host
	live liveStyles

	mu     sync.Mutex
	sheets []string // for Describe, unless a server has them
	server bool     // it has the styles
}

// Name implements kwyte.Environment.
func (e *Env) Name() string { return "styles" }

// Start implements kwyte.Starter.
func (e *Env) Start(_ context.Context, h *kwyte.Host) error {
	e.host = h
	return nil
}

// Uses implements kwyte.Filter.
func (e *Env) Uses(f kwyte.File) bool {
	return e.cfg.own() && slices.Contains([]string{".go", ".mod", ".sum", ".work"}, filepath.Ext(f.Path))
}

// Claim implements kwyte.Claimer.
func (e *Env) Claim(c kwyte.Change) []kwyte.File {
	others := e.live.see(c.Files)
	_, errs := e.live.status()
	e.host.Report(errs...)
	return others
}

// Update implements kwyte.Environment.
func (e *Env) Update(ctx context.Context, c kwyte.Change) error {
	if e.cfg.Rules != nil && !c.First {
		return nil // this program does not change
	}
	e.mu.Lock()
	server := e.server
	e.mu.Unlock()
	if !e.cfg.own() || server {
		return nil // see Observe
	}
	built := e.live.source()
	rules, err := e.collect(ctx)
	if err != nil {
		return err
	}
	e.live.follow(rules, built)
	_, errs := e.live.status()
	e.host.Report(errs...)
	e.mu.Lock()
	e.sheets = nil
	for _, f := range css.NewFiles(rules) {
		e.sheets = append(e.sheets, f.Sheet)
	}
	e.mu.Unlock()
	return nil
}

// Observe implements kwyte.Observer.
func (e *Env) Observe() func(context.Context, kwyte.Program) error {
	built := e.live.source()
	return func(ctx context.Context, p kwyte.Program) error {
		if len(e.cfg.Packages) > 0 {
			return nil
		}
		data, err := p.Rules(ctx)
		if err != nil || data == nil {
			return err
		}
		var rules []css.Rule
		if err := json.Unmarshal(data, &rules); err != nil {
			return fmt.Errorf("the server did not send its styles: %w", err)
		}
		e.mu.Lock()
		e.server, e.sheets = true, nil
		e.mu.Unlock()
		e.live.follow(rules, built)
		_, errs := e.live.status()
		e.host.Report(errs...)
		return nil
	}
}

// State implements kwyte.Follower.
func (e *Env) State() string {
	if state, _ := e.live.status(); state != "" {
		return state
	}
	return "0"
}

func parseState(s string) map[string]string {
	out := map[string]string{}
	for part := range strings.SplitSeq(s, "~") {
		if name, hash, ok := strings.Cut(part, "."); ok {
			out[name] = hash
		}
	}
	return out
}

// Since implements kwyte.Follower.
func (e *Env) Since(state string) (string, any) {
	next := e.State()
	old, now := parseState(state), parseState(next)
	sheets := map[string]string{}
	for name, hash := range now {
		if old[name] != hash {
			sheets[e.url(name)] = hash
		}
	}
	for name := range old {
		if now[name] == "" {
			sheets[e.url(name)] = "removed"
		}
	}
	return next, kwyte.Swap{Sheets: sheets}
}

func (e *Env) url(sheet string) string { return e.host.Path() + sheet + ".css" }

// Handler implements kwyte.Handler.
func (e *Env) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, e.host.Path())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		// A page can have a sheet that is empty now.
		text, _ := e.live.text(strings.TrimSuffix(name, ".css"))
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		io.WriteString(w, text)
	})
}

// Describe implements kwyte.Describer.
func (e *Env) Describe(m *assets.Manifest) {
	m.Styles = "@" + e.Name() + "/"
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, name := range e.sheets {
		if m.Sheets == nil {
			m.Sheets = map[string]string{}
		}
		m.Sheets[name] = m.Styles + name + ".css"
	}
}

// Build implements kwyte.Builder.
func (e *Env) Build(ctx context.Context, o *kwyte.Output) error {
	if !e.cfg.own() {
		return nil // the server has them
	}
	rules, err := e.collect(ctx)
	if err != nil {
		return err
	}
	o.Manifest().Sheets = map[string]string{}
	for _, f := range css.NewFiles(rules) {
		text := o.RewriteCSS("x.css", []byte(f.Text))
		name := kwyte.HashedName(f.Sheet+".css", text)
		o.Manifest().Sheets[f.Sheet] = name
		if err := o.Write(name, text); err != nil {
			return err
		}
	}
	return nil
}

// collect runs a program that has only the packages with styles, and returns their rules.
func (e *Env) collect(ctx context.Context) ([]css.Rule, error) {
	if e.cfg.Rules != nil {
		return e.cfg.Rules(), nil
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = e.host.Dir()
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, kwyte.GoErrors(e.host.Dir(), stderr.String(), err)
		}
		return out, nil
	}
	out, err := run(append([]string{"list", "-json=ImportPath,Name,Dir,GoFiles,Deps"}, e.cfg.Packages...)...)
	if err != nil {
		return nil, err
	}
	var code strings.Builder
	code.WriteString("// Code generated by Kwyte. DO NOT EDIT.\n\npackage main\n\nimport (\n\t\"encoding/json/v2\"\n\t\"os\"\n\n\t" + strconv.Quote(cssPath) + "\n\n")
	var paths []string
	for d := jsontext.NewDecoder(bytes.NewReader(out)); ; {
		var p struct {
			ImportPath, Name, Dir string
			GoFiles, Deps         []string
		}
		if err := json.UnmarshalDecode(d, &p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if p.ImportPath == cssPath || !slices.Contains(p.Deps, cssPath) || !slices.ContainsFunc(p.GoFiles, func(name string) bool {
			data, err := os.ReadFile(filepath.Join(p.Dir, name))
			return err == nil && mayHaveStyles(string(data))
		}) {
			continue
		}
		if p.Name == "main" {
			return nil, fmt.Errorf("%s has styles, but it is a main package, which nothing can import; move them to another one", p.ImportPath)
		}
		paths = append(paths, p.ImportPath)
		fmt.Fprintf(&code, "\t_ %q\n", p.ImportPath)
	}
	if err := Check(ctx, e.host.Dir(), paths); err != nil {
		return nil, err
	}
	code.WriteString(")\n\nfunc main() { json.MarshalWrite(os.Stdout, css.Rules()) }\n")
	if err := e.host.WriteFile("main.go", code.String()); err != nil {
		return nil, err
	}
	if out, err = run("run", "./"+e.host.Work()); err != nil {
		return nil, err
	}
	var rules []css.Rule
	return rules, json.Unmarshal(out, &rules)
}
