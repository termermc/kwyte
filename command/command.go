// Package command is an environment for files that another program makes, such as esbuild
// for a library from npm:
//
//	command.New(command.Config{
//		Name:    "pdf",
//		Command: []string{"npx", "esbuild", "viewer.js", "--bundle", "--outdir={out}"},
//		Dir:     "pdf",
//		Watch:   []string{"pdf"},
//		Entries: map[string]string{"pdf": "viewer.js"},
//	})
package command

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/assets"
)

// Config describes a program that writes files.
type Config struct {
	// Name is the name of the environment. The default is "command".
	Name string
	// Command is the program and its arguments. {out} is replaced with the absolute path of an
	// empty directory, to which it must write its files, and {mode} with development or
	// production.
	Command []string
	// Dir is where it runs, relative to the app's directory.
	Dir string
	// Env has more environment variables.
	Env []string
	// Watch has the files and directories that it reads. It runs again when they change.
	Watch []string
	// Entries are the scripts that pages load, by the name for assets.Script. The values are
	// names of files that the program writes. All files are also static files with their
	// names, for assets.URL.
	Entries map[string]string
}

// New returns an environment.
func New(cfg Config) *Env {
	if cfg.Name == "" {
		cfg.Name = "command"
	}
	return &Env{cfg: cfg, id: strconv.FormatInt(time.Now().UnixMilli(), 36)}
}

// Env is the environment.
type Env struct {
	cfg   Config
	host  *kwyte.Host
	watch []string
	id    string
	runs  int

	mu      sync.Mutex
	version int
	files   map[string][]byte
}

// Name implements kwyte.Environment.
func (e *Env) Name() string { return e.cfg.Name }

// Start implements kwyte.Starter.
func (e *Env) Start(_ context.Context, h *kwyte.Host) error {
	e.host = h
	if len(e.cfg.Command) == 0 {
		return errors.New("Config.Command is empty")
	}
	for _, p := range e.cfg.Watch {
		if !filepath.IsAbs(p) {
			p = filepath.Join(h.Dir(), p)
		}
		e.watch = append(e.watch, filepath.Clean(p))
	}
	h.Watch(e.watch...)
	return nil
}

// Uses implements kwyte.Filter.
func (e *Env) Uses(f kwyte.File) bool {
	return slices.ContainsFunc(e.watch, func(p string) bool {
		rel, err := filepath.Rel(p, f.Path)
		return err == nil && filepath.IsLocal(rel)
	})
}

// Update implements kwyte.Environment.
func (e *Env) Update(ctx context.Context, c kwyte.Change) error {
	if !c.First && len(c.Files) == 0 {
		return nil
	}
	files, err := e.run(ctx, "development")
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.files = files
	e.version++
	e.mu.Unlock()
	return nil
}

// run runs the program, and returns what it wrote.
func (e *Env) run(ctx context.Context, mode string) (map[string][]byte, error) {
	e.runs++
	name := "out-" + strconv.Itoa(e.runs%2) // one that was canceled may still write to its own
	if err := e.host.KeepOnly(); err != nil {
		return nil, err
	}
	if err := e.host.WriteFile(".keep", ""); err != nil { // so that Git ignores the directory
		return nil, err
	}
	out := filepath.Join(e.host.Dir(), filepath.FromSlash(e.host.Work()), name)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	var args []string
	for _, arg := range e.cfg.Command {
		args = append(args, strings.NewReplacer("{out}", out, "{mode}", mode).Replace(arg))
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = filepath.Join(e.host.Dir(), e.cfg.Dir)
	cmd.Env = append(os.Environ(), e.cfg.Env...)
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", args[0], err, bytes.TrimSpace(output))
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(out, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(out, file)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)], err = os.ReadFile(file)
		return err
	})
	if err != nil {
		return nil, err
	}
	for entry, file := range e.cfg.Entries {
		if _, ok := files[file]; !ok {
			return nil, fmt.Errorf("%s did not write %s, which is the entry %q", args[0], file, entry)
		}
	}
	return files, nil
}

// State implements kwyte.Follower.
func (e *Env) State() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.id + "-" + strconv.Itoa(e.version)
}

// Since implements kwyte.Follower.
func (e *Env) Since(string) (string, any) { return e.State(), nil }

// Describe implements kwyte.Describer.
func (e *Env) Describe(m *assets.Manifest) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.describe(m, "@"+e.cfg.Name+"/", e.files)
}

func (e *Env) describe(m *assets.Manifest, dir string, files map[string][]byte) error {
	if m.Files == nil {
		m.Files = map[string]string{}
	}
	if m.Entries == nil {
		m.Entries = map[string]assets.Entry{}
	}
	for name := range files {
		if _, ok := m.Files[name]; ok {
			return fmt.Errorf("another environment also has a file with the name %q", name)
		}
		m.Files[name] = dir + name
	}
	for entry, file := range e.cfg.Entries {
		if _, ok := m.Entries[entry]; ok {
			return fmt.Errorf("another environment also has an entry with the name %q", entry)
		}
		m.Entries[entry] = assets.Entry{File: dir + file}
	}
	return nil
}

// Handler implements kwyte.Handler.
func (e *Env) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, e.host.Path())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		e.mu.Lock()
		data, ok := e.files[name]
		e.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(data))
	})
}

// Build implements kwyte.Builder. The files refer to each other by name, so their directory
// has the hash of all.
func (e *Env) Build(ctx context.Context, o *kwyte.Output) error {
	mode := "production"
	if o.Development() {
		mode = "development"
	}
	files, err := e.run(ctx, mode)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s %d\n", name, len(files[name]))
		h.Write(files[name])
	}
	dir := e.cfg.Name + "-" + kwyte.ShortHash(string(h.Sum(nil))) + "/"
	for _, name := range names {
		if err := o.Write(dir+name, files[name]); err != nil {
			return err
		}
	}
	return e.describe(o.Manifest(), dir, files)
}
