package kwyte

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"pkg.termer.net/kwyte/assets"
)

// Host is what Kwyte offers to an environment.
type Host struct {
	cfg    *Config
	name   string
	server *Server // nil for a build
	member *member
}

// Dir returns the absolute path of the app's directory.
func (h *Host) Dir() string { return h.cfg.Dir }

// Development reports whether this is a development server, and not a build.
func (h *Host) Development() bool { return h.server != nil }

// Root returns the path of the URLs of all files, with a slash at both ends. Path has those
// of this environment during development, such as /_app/@browser/.
func (h *Host) Root() string { return h.cfg.Path }
func (h *Host) Path() string { return h.cfg.Path + "@" + h.name + "/" }

// Work returns a directory for generated files of this environment, relative to Dir and
// with slashes, so that ./ and it are the pattern of a package. Go ignores it for patterns
// such as ./..., and so does the watcher.
func (h *Host) Work() string { return h.cfg.Work + "/" + h.name }

// WriteFile writes a file in the directory Work, unless it already has that content.
func (h *Host) WriteFile(name, text string) error {
	top, _, _ := cutPath(h.cfg.Work)
	if err := writeFile(filepath.Join(h.cfg.Dir, top, ".gitignore"), []byte("*\n")); err != nil {
		return err
	}
	return writeFile(filepath.Join(h.cfg.Dir, filepath.FromSlash(h.Work()), filepath.FromSlash(name)), []byte(text))
}

// KeepOnly removes all files and directories in the directory Work that have other names.
func (h *Host) KeepOnly(names ...string) error {
	dir := filepath.Join(h.cfg.Dir, filepath.FromSlash(h.Work()))
	list, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range list {
		if !slices.Contains(names, d.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, d.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// Logf writes a line to the log.
func (h *Host) Logf(format string, args ...any) {
	h.cfg.Log.Print(h.name + ": " + fmt.Sprintf(format, args...))
}

// The methods below do nothing during a build.

// Watch makes changes to files count that are not part of the Go code. A path is that of a
// file, or of a directory with everything in it. It is relative to Dir, or absolute.
func (h *Host) Watch(paths ...string) {
	if h.server == nil {
		return
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(h.cfg.Dir, p)
		}
		h.server.watch.add(filepath.Clean(p))
	}
}

// Report replaces the problems of this environment that do not come from Update, such as a
// server that stopped. No errors means that there are none anymore.
func (h *Host) Report(errs ...string) {
	if h.server == nil {
		return
	}
	h.server.mu.Lock()
	same := slices.Equal(h.member.reported, errs)
	h.member.reported = errs
	h.server.mu.Unlock()
	if !same {
		h.server.settle()
	}
}

// Changed tells pages that State returns something else.
func (h *Host) Changed() {
	if h.server != nil {
		h.server.notify()
	}
}

// Described tells programs that Describe has what the last change needs.
func (h *Host) Described() {
	if h.server == nil {
		return
	}
	h.server.mu.Lock()
	h.member.described = true
	h.server.mu.Unlock()
	h.server.notify()
}

// Manifest returns a manifest for programs that run during development, as JSON. It waits
// until all environments have seen the last change. If one of them does not know what to
// describe because of a mistake, the error is ErrWaiting. There is still a manifest then, if
// the environment had one before.
func (h *Host) Manifest(ctx context.Context) ([]byte, error) {
	m := &assets.Manifest{Path: h.cfg.Path, Development: true}
	if h.server != nil {
		old, err := h.server.describe(ctx, m)
		if err != nil && !old {
			return nil, err
		}
		data, _ := json.Marshal(m, json.Deterministic(true)) // it only has strings
		return data, err
	}
	return json.Marshal(m, json.Deterministic(true))
}

// Observe calls Observe of all environments that have it. See Observer.
func (h *Host) Observe() func(ctx context.Context, p Program) error {
	var list []func(context.Context, Program) error
	for _, e := range h.cfg.Environments {
		if o, ok := e.(Observer); ok {
			list = append(list, o.Observe())
		}
	}
	return func(ctx context.Context, p Program) error {
		for _, f := range list {
			if err := f(ctx, p); err != nil {
				return err
			}
		}
		return nil
	}
}

// States returns the states of all environments, as client.js expects them.
func (h *Host) States() string {
	if h.server == nil {
		return ""
	}
	return h.server.states()
}

// AllowEval makes pages work with a Content-Security-Policy that forbids eval, which
// changes to code in a browser need.
func (h *Host) AllowEval() {
	if h.server != nil {
		h.server.eval.Store(true)
	}
}
