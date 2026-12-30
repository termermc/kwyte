// Package static has environments for files that need no compiler: directories, and the HTML
// pages of apps without a server.
package static

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pkg.termer.net/kwyte"
)

// Config describes a directory of files, such as images, fonts, and style sheets.
type Config struct {
	// Name is the name of the environment. The default is "static".
	Name string
	// Dir is the directory, relative to the app's. Names that start with a dot or @ are
	// left out.
	Dir string
	// Prefix is what the names of the files start with, such as "fonts/". The default is
	// nothing.
	Prefix string
	// AtRoot is for files that need an exact URL, such as /robots.txt. By default they are
	// at the path of all assets, and get another name when their content changes, so an app
	// finds them with assets.URL. With AtRoot, a build writes them next to that, and the
	// app's own server must serve them in production.
	AtRoot bool
}

// New returns an environment for a directory. Changes to style sheets appear on open pages,
// and those to other files load pages again.
func New(cfg Config) *Env {
	if cfg.Name == "" {
		cfg.Name = "static"
	}
	return &Env{cfg: cfg, log: newLog()}
}

// Env is the environment for a directory.
type Env struct {
	cfg  Config
	host *kwyte.Host
	dir  string
	log  *changeLog
}

// Name implements kwyte.Environment.
func (e *Env) Name() string { return e.cfg.Name }

// Start implements kwyte.Starter.
func (e *Env) Start(_ context.Context, h *kwyte.Host) error {
	e.host = h
	e.dir = filepath.Join(h.Dir(), e.cfg.Dir)
	if info, err := os.Stat(e.dir); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", e.dir)
	}
	h.Watch(e.dir)
	return nil
}

// name returns the name of a file, or "" if it is not one of these.
func (e *Env) name(file string) string {
	rel, err := filepath.Rel(e.dir, file)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if hidden(rel) {
		return ""
	}
	return e.cfg.Prefix + rel
}

func hidden(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasPrefix(part, "@") {
			return true
		}
	}
	return false
}

// base is the path of the URLs.
func (e *Env) base() string {
	if e.cfg.AtRoot {
		return "/"
	}
	return e.host.Root()
}

// Uses implements kwyte.Filter.
func (e *Env) Uses(f kwyte.File) bool { return e.name(f.Path) != "" }

// Update implements kwyte.Environment.
func (e *Env) Update(_ context.Context, c kwyte.Change) error {
	if c.First {
		return nil
	}
	var names []string
	for _, f := range c.Files {
		names = append(names, e.name(f.Path))
	}
	e.log.add(names...)
	return nil
}

// State implements kwyte.Follower.
func (e *Env) State() string { return e.log.state() }

// Since implements kwyte.Follower.
func (e *Env) Since(state string) (string, any) {
	names, now, ok := e.log.since(state)
	if !ok {
		return now, nil
	}
	sheets := map[string]string{}
	for _, name := range names {
		if path.Ext(name) != ".css" {
			return now, nil
		}
		sheets[e.base()+name] = now
	}
	return now, kwyte.Swap{Sheets: sheets}
}

// Handler implements kwyte.Handler.
func (e *Env) Handler(next http.Handler) http.Handler {
	files := os.DirFS(e.dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, e.base()+e.cfg.Prefix)
		if !ok || !fs.ValidPath(name) || hidden(name) {
			next.ServeHTTP(w, r)
			return
		}
		if info, err := fs.Stat(files, name); err != nil || info.IsDir() {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, files, name)
	})
}

// Build implements kwyte.Builder.
func (e *Env) Build(_ context.Context, o *kwyte.Output) error {
	files := map[string][]byte{}
	err := filepath.WalkDir(e.dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := e.name(file)
		if name == "" {
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if e.cfg.AtRoot {
			return o.WriteRoot(name, data)
		}
		if path.Ext(name) == ".css" {
			files[name] = data
			return nil
		}
		return o.WriteFile(name, data)
	})
	if err != nil {
		return err
	}
	// Style sheets have the names of others, which depend on their content, so those that
	// are imported come first.
	done := map[string]bool{}
	var write func(name string, from []string) error
	write = func(name string, from []string) error {
		if done[name] {
			return nil
		}
		for _, f := range from {
			if f == name {
				return fmt.Errorf("%s imports itself", name)
			}
		}
		for other := range files {
			if other != name && strings.Contains(string(files[name]), path.Base(other)) && imports(files[name], name, other, o.Path()) {
				if err := write(other, append(from, name)); err != nil {
					return err
				}
			}
		}
		done[name] = true
		return o.WriteFile(name, o.RewriteCSS(name, files[name]))
	}
	for name := range files {
		if err := write(name, nil); err != nil {
			return err
		}
	}
	return nil
}

func imports(text []byte, name, other, root string) bool {
	for _, ref := range kwyte.CSSURLs(name, text, root) {
		if ref == other {
			return true
		}
	}
	return false
}

// changeLog remembers which files changed in each version.
type changeLog struct {
	run string

	mu    sync.Mutex
	names [][]string
}

func newLog() *changeLog { return &changeLog{run: strconv.FormatInt(time.Now().UnixMilli(), 36)} }

func (l *changeLog) add(names ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = append(l.names, names)
}

func (l *changeLog) state() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current()
}

func (l *changeLog) current() string { return l.run + "-" + strconv.Itoa(len(l.names)) }

// since returns the current state and what changed, or false if the state is not from this
// program.
func (l *changeLog) since(state string) (names []string, now string, ok bool) {
	run, count, _ := strings.Cut(state, "-")
	n, err := strconv.Atoi(count)
	l.mu.Lock()
	defer l.mu.Unlock()
	if run != l.run || err != nil || n < 0 || n > len(l.names) {
		return nil, l.current(), false
	}
	return slices.Concat(l.names[n:]...), l.current(), true
}
