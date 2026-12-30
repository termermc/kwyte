// Package process is an environment for the server of an app. It builds and runs it during
// development, replaces it when its code changes, and sends it all requests that no other
// environment answers.
//
// While a new server is prepared, the old one still answers. Requests only wait while it is
// replaced.
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/internal/control"
)

// Config describes a server. It needs Main, App, or both.
type Config struct {
	// Name is the name of the environment. The default is "server".
	Name string

	// Main is a main package, such as "." or ./cmd/site. During development it must listen
	// on localhost, on the port in the environment variable PORT, or that Args give it. It
	// starts again after each change. If App is set, Main is only for builds.
	Main string
	// Args are arguments for Main during development, in which {port} is replaced, and
	// {addr} with localhost and the port.
	Args []string
	// Env has more environment variables, such as DEBUG=1.
	Env []string

	// App is a package with a function that opens the app:
	//
	//	func Open() (*Site, error)
	//
	// The result must have the methods of dev.Site. Then the server is loaded before the old
	// one stops, requests can finish, and a Runner can change it while it runs.
	App string
	// Adapter is a function that gets App's Open and returns a dev.Program, for a framework
	// whose apps have something other than a dev.Site. It has the form
	// example.com/framework/dev.New, and the default is that function of package dev.
	Adapter string
	// Runner makes the program for App. The default compiles all of it.
	Runner Runner

	// Watch has other files and directories that the server only reads when it starts, such as
	// templates. It starts again after changes to these.
	Watch []string
	// Binary is where a build writes the program of Main, relative to the output. By default
	// it does not. The program can embed the output.
	Binary string
}

// Runner makes the program of an app, and may change it while it runs.
type Runner interface {
	// Start prepares the runner. It writes generated code with h.WriteFile, to
	// directories whose names start with its own.
	Start(ctx context.Context, h *kwyte.Host, app App) error
	// Build makes the program from the current code, and returns its path. The program must
	// call serve.Run in dev/serve. An error that is not kwyte.Errors means that this runner cannot run the
	// app, and then it is compiled.
	Build(ctx context.Context) (program string, err error)
	// Updates reports whether the program has a method Update. See dev.Program.
	Updates() bool
}

// App is what a Runner runs: an expression that makes a dev.Program is a call of the
// function Func in package Adapter with Open of package Path.
type App struct{ Path, Adapter, Func string }

// New returns an environment for a server.
func New(cfg Config) *Env {
	if cfg.Name == "" {
		cfg.Name = "server"
	}
	return &Env{cfg: cfg, id: strconv.FormatInt(time.Now().UnixMilli(), 36), changed: make(chan struct{})}
}

// Env is the environment.
type Env struct {
	cfg    Config
	host   *kwyte.Host
	runner Runner
	app    App
	id     string

	// These are only for Update.
	program  string // the last one that was built
	manifest []byte // what the server has

	parts partsList

	mu      sync.Mutex
	changed chan struct{} // closed when anything below changes
	current *server       // nil if there is none
	failed  bool          // there will be none until something changes
	runs    int
}

// Name implements kwyte.Environment.
func (e *Env) Name() string { return e.cfg.Name }

// Start implements kwyte.Starter.
func (e *Env) Start(ctx context.Context, h *kwyte.Host) error {
	e.host = h
	if e.cfg.Main == "" && e.cfg.App == "" {
		return errors.New("Config.Main and Config.App are both empty")
	}
	if !h.Development() {
		return nil
	}
	h.Watch(e.cfg.Watch...)
	if e.cfg.App == "" {
		e.runner = &mainRunner{pkg: e.cfg.Main}
		e.parts.patterns = []string{e.cfg.Main}
		return e.runner.Start(ctx, h, e.app)
	}
	path, err := packageOf(ctx, h.Dir(), e.cfg.App)
	if err != nil {
		return err
	}
	adapter := e.cfg.Adapter
	if adapter == "" {
		adapter = "pkg.termer.net/kwyte/dev.New"
	}
	dot := strings.LastIndexByte(adapter, '.')
	if dot < strings.LastIndexByte(adapter, '/') || dot < 0 {
		return fmt.Errorf("Config.Adapter must be a package and a function, not %q", adapter)
	}
	e.app = App{Path: path, Adapter: adapter[:dot], Func: adapter[dot+1:]}
	e.parts.patterns = []string{path, e.app.Adapter}
	e.runner = e.cfg.Runner
	if e.runner == nil {
		e.runner = &compiler{}
	}
	return e.runner.Start(ctx, h, e.app)
}

// packageOf returns the import path of a package that generated code can import.
func packageOf(ctx context.Context, dir, pattern string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-f", "{{.Name}} {{.ImportPath}}", pattern)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", kwyte.GoErrors(dir, stderr.String(), err)
	}
	name, path, ok := strings.Cut(strings.TrimSpace(string(out)), " ")
	if !ok || name == "" || strings.Contains(path, "\n") {
		return "", fmt.Errorf("%s is not a package", pattern)
	}
	if name == "main" {
		return "", fmt.Errorf("%s is a main package, which nothing can import; the function Open must be in another one", pattern)
	}
	return path, nil
}

// Uses implements kwyte.Filter.
func (e *Env) Uses(f kwyte.File) bool { return e.watched(f.Path) || e.parts.mayUse(f) }

func (e *Env) watched(name string) bool {
	for _, p := range e.cfg.Watch {
		if !filepath.IsAbs(p) {
			p = filepath.Join(e.host.Dir(), p)
		}
		if rel, err := filepath.Rel(p, name); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// update changes the fields after mu, and tells everything that waits for that.
func (e *Env) update(f func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f()
	close(e.changed)
	e.changed = make(chan struct{})
}

// Update implements kwyte.Environment.
func (e *Env) Update(ctx context.Context, c kwyte.Change) error {
	e.update(func() { e.failed = false })
	err := e.replace(ctx, c)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		e.host.Report()
	}
	e.update(func() { e.failed = err != nil })
	return err
}

func (e *Env) replace(ctx context.Context, c kwyte.Change) error {
	start := time.Now()
	observed := e.host.Observe()
	e.mu.Lock()
	old := e.current
	e.mu.Unlock()

	var files []string
	uses := old == nil
	for _, f := range c.Files {
		files = append(files, f.Path)
		uses = uses || e.watched(f.Path) || e.parts.uses(f)
	}
	if !uses {
		manifest, err := e.host.Manifest(ctx)
		if err != nil {
			return err
		}
		if bytes.Equal(manifest, e.manifest) {
			return nil
		}
	}

	build := true
	if old != nil && e.runner.Updates() {
		manifest, err := e.host.Manifest(ctx)
		if err != nil {
			return err
		}
		// It must not stop in the middle, but it could hang.
		limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		r, err := old.send(limit, control.Command{Manifest: manifest, Files: files})
		cancel()
		switch {
		case err != nil: // another server follows
		case r.Errors != nil:
			return kwyte.Errors(r.Errors)
		case r.Restart != "":
			build = r.Rebuild
			e.host.Logf("it restarts, because %s", r.Restart)
		default:
			changed := r.Changed || !bytes.Equal(e.manifest, manifest)
			e.manifest = manifest
			if changed {
				if err := observed(ctx, old); err != nil {
					return err
				}
				e.update(func() { e.runs++ })
				e.host.Logf("updated in %v", time.Since(start).Round(time.Millisecond))
			}
			return nil
		}
	}

	program := e.program
	if build || program == "" {
		e.program = ""
		listed := make(chan error, 1)
		go func() { listed <- e.parts.list(ctx, e.host.Dir()) }()
		var err error
		program, err = e.runner.Build(ctx)
		if listErr := <-listed; err == nil && listErr != nil {
			err = listErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, mistakes := errors.AsType[kwyte.Errors](err); err != nil && !mistakes {
			return e.fallBack(ctx, c, err.Error())
		}
		if err != nil {
			return err
		}
		e.program = program
	}
	manifest, err := e.host.Manifest(ctx)
	if err != nil {
		return err
	}
	if old != nil && !e.runner.Updates() && old.runs(program) && bytes.Equal(e.manifest, manifest) && !e.anyWatched(files) {
		return nil
	}

	if e.cfg.App == "" {
		// The new server may need something that the old one still has, such as a lock.
		e.stop(old)
		next, err := e.startMain(ctx, program, manifest)
		if err != nil {
			return err
		}
		return e.serve(ctx, next, manifest, observed, start)
	}
	next, ready, err := e.startApp(ctx, program)
	if err != nil {
		if next != nil {
			next.stop()
		}
		if ctx.Err() == nil {
			e.stop(old) // it is from older code than what fails
		}
		return err
	}
	if ready.Errors != nil || ready.Unsupported != "" {
		next.stop()
		if ready.Errors != nil {
			return kwyte.Errors(ready.Errors)
		}
		return e.fallBack(ctx, c, ready.Unsupported)
	}
	e.stop(old)
	opened, err := next.send(ctx, control.Command{Manifest: manifest})
	if err != nil {
		next.stop()
		return err
	}
	next.addr = opened.Addr
	return e.serve(ctx, next, manifest, observed, start)
}

func (e *Env) anyWatched(files []string) bool {
	for _, f := range files {
		if e.watched(f) {
			return true
		}
	}
	return false
}

func (e *Env) stop(old *server) {
	e.update(func() { e.current = nil })
	if old != nil {
		old.stop()
	}
}

// serve makes a server the current one, once other environments know what is in it.
func (e *Env) serve(ctx context.Context, next *server, manifest []byte, observed func(context.Context, kwyte.Program) error, start time.Time) error {
	if err := observed(ctx, next); err != nil {
		next.stop()
		return err
	}
	next.proxy, next.idle = e.newProxy(next.addr)
	e.manifest = manifest
	e.update(func() { e.current, e.runs = next, e.runs+1 })
	e.host.Logf("ready after %v", time.Since(start).Round(time.Millisecond))
	go func() {
		<-next.exited
		crashed := false
		e.update(func() {
			if crashed = e.current == next; crashed {
				e.current, e.failed = nil, true
			}
		})
		if crashed {
			e.host.Logf("it stopped, and starts again when its code changes")
			e.host.Report(next.problem())
		}
	}()
	return nil
}

// fallBack compiles the server from now on, because another runner cannot run the app.
func (e *Env) fallBack(ctx context.Context, c kwyte.Change, reason string) error {
	if _, ok := e.runner.(*compiler); ok || e.cfg.App == "" {
		return errors.New(reason)
	}
	select {
	case <-ctx.Done(): // the code changed in the middle, which may be the reason
		return ctx.Err()
	case <-time.After(300 * time.Millisecond):
	}
	e.host.Logf("compiling it, because the runner cannot run it: %s", reason)
	r := &compiler{}
	if err := r.Start(ctx, e.host, e.app); err != nil {
		return err
	}
	before := e.runner
	e.runner, e.program = r, ""
	err := e.replace(ctx, c)
	if _, mistakes := errors.AsType[kwyte.Errors](err); mistakes || ctx.Err() != nil {
		e.runner, e.program = before, "" // the code is the reason, or it is not known yet
	}
	return err
}

// State implements kwyte.Follower.
func (e *Env) State() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.id + "-" + strconv.Itoa(e.runs)
}

// Since implements kwyte.Follower.
func (e *Env) Since(string) (string, any) { return e.State(), nil }

// Handler implements kwyte.Handler.
func (e *Env) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, e.host.Root()) {
			next.ServeHTTP(w, r)
			return
		}
		for waited := false; ; waited = true {
			if waited {
				e.host.Waited(r)
			}
			e.mu.Lock()
			s, failed, changed := e.current, e.failed, e.changed
			e.mu.Unlock()
			if s != nil {
				s.proxy.ServeHTTP(w, r)
				return
			}
			if failed {
				e.host.Problem(w, http.StatusInternalServerError, "the server does not run")
				return
			}
			select {
			case <-changed:
			case <-r.Context().Done():
				return
			}
		}
	})
}

func (e *Env) newProxy(addr string) (proxy *httputil.ReverseProxy, idle func()) {
	transport := &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: 100}
	return &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", addr
			r.Out.Host = r.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			if req.Context().Err() == nil {
				e.host.Problem(w, http.StatusBadGateway, "the server did not answer: "+err.Error())
			}
		},
	}, transport.CloseIdleConnections
}

// Close implements io.Closer.
func (e *Env) Close() error {
	e.mu.Lock()
	s := e.current
	e.mu.Unlock()
	e.update(func() { e.current, e.failed = nil, true })
	if s != nil {
		s.stop()
	}
	return nil
}

// Build implements kwyte.Builder.
func (e *Env) Build(ctx context.Context, o *kwyte.Output) error {
	if e.cfg.Binary == "" {
		return nil
	}
	if e.cfg.Main == "" {
		return errors.New("Config.Binary needs Config.Main")
	}
	if err := o.Flush(); err != nil { // it may embed the files
		return err
	}
	out := filepath.Join(o.Dir(), filepath.FromSlash(e.cfg.Binary))
	return goBuild(ctx, e.host.Dir(), nil, out, e.cfg.Main, "-trimpath")
}

// mainRunner builds a main package.
type mainRunner struct{ dir, program, pkg string }

func (r *mainRunner) Start(_ context.Context, h *kwyte.Host, _ App) error {
	r.dir, r.program = h.Dir(), ProgramPath(h, "main")
	return h.WriteFile("main/.keep", "") // so that Git ignores the directory
}

func (r *mainRunner) Build(ctx context.Context) (string, error) {
	return r.program, GoBuild(ctx, r.dir, nil, r.program, r.pkg)
}

func (r *mainRunner) Updates() bool { return false }

// compiler compiles the whole app. Every change needs a new server.
type compiler struct{ dir, program, pkg string }

func (r *compiler) Start(_ context.Context, h *kwyte.Host, app App) error {
	r.dir, r.program, r.pkg = h.Dir(), ProgramPath(h, "compiled"), "./"+h.Work()+"/compiled"
	return h.WriteFile("compiled/main.go", fmt.Sprintf(`//go:build !js

// Code generated by Kwyte. DO NOT EDIT.

package main

import (
	"pkg.termer.net/kwyte/dev/serve"
	adapter %q
	app %q
)

func main() { serve.Run(adapter.%s(app.Open)) }
`, app.Adapter, app.Path, app.Func))
}

func (r *compiler) Build(ctx context.Context) (string, error) {
	return r.program, GoBuild(ctx, r.dir, nil, r.program, r.pkg)
}

func (r *compiler) Updates() bool { return false }

// ProgramPath returns where a Runner can write its program, in a directory of h.Work.
func ProgramPath(h *kwyte.Host, dir string) string {
	path := filepath.Join(h.Dir(), filepath.FromSlash(h.Work()), dir, "server")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	return path
}

// GoBuild builds a program for development. The error is kwyte.Errors if there are mistakes
// in the code.
func GoBuild(ctx context.Context, dir string, env []string, out, pkg string) error {
	if strings.Contains(os.Getenv("GOFLAGS"), "-ldflags") {
		return goBuild(ctx, dir, env, out, pkg)
	}
	return goBuild(ctx, dir, env, out, pkg, "-ldflags=-s -w") // links faster
}

func goBuild(ctx context.Context, dir string, env []string, out, pkg string, flags ...string) error {
	cmd := exec.CommandContext(ctx, "go", append(append([]string{"build"}, flags...), "-o", out, pkg)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	return kwyte.GoErrors(dir, string(output), err)
}
