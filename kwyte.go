// Package kwyte is a foundation for web frameworks. It has a development server, which
// applies changes to open pages and running servers, and production builds.
//
// An app consists of environments, which are parts that are built in their own way or run
// in their own place: a server, a program for the browser, or a directory of files. The
// packages process, browser, styles, static, and command have some, and anything that
// implements Environment is one.
//
//	func main() {
//		kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
//			static.New(static.Config{Dir: "public"}),
//			styles.New(styles.Config{}),
//			process.New(process.Config{Main: "."}),
//		}})
//	}
//
// Only a tool imports this package. An app imports package assets to find its files.
package kwyte

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"pkg.termer.net/kwyte/assets"
)

// Config describes an app.
type Config struct {
	// Dir is the directory of the app's module. Other paths are relative to it. The default
	// is the current one.
	Dir string
	// Environments are the parts of the app. They see changes and requests in this order, so
	// one that answers all requests, such as a server, is last.
	Environments []Environment
	// Path is the URL path of everything that a build writes. The default is /_app/.
	// Nothing else can be there.
	Path string
	// Work is a directory for generated files, relative to Dir. The default is .kwyte. Two
	// development servers must not use the same one.
	Work string
	// Script is JavaScript that replaces what each HTML page runs during development. It is a
	// module, and can import ./client.js. The default swaps style sheets, and loads the
	// page again for other changes.
	Script string
	// NoScript leaves pages as they are, for a framework whose pages load client.js
	// themselves.
	NoScript bool
	// Log is where to write what happens. The default is the standard logger.
	Log *log.Logger
}

// Environment is a part of an app. It can also implement Starter, Filter, Claimer,
// Handler, Follower, Committer, Observer, Describer, Builder, and io.Closer.
//
// A development server calls Update of each environment on its own, and everything else at
// any time.
type Environment interface {
	// Name returns a unique name of letters, digits, and dashes.
	Name() string
	// Update makes the environment match the source code. It is called when the development
	// server starts, and after changes. ctx is canceled if something changes meanwhile, and
	// then its result does not matter.
	//
	// If there is an error, the last version must still work. Pages show the error, and
	// Update is called again after any change. Errors has several.
	Update(ctx context.Context, c Change) error
}

// Change has what is different since the last Update that succeeded.
type Change struct {
	// First is set until an Update succeeds. Files then has all files.
	First bool
	Files []File
}

// File is a file that was changed, added, or removed.
type File struct {
	Path    string // absolute
	Removed bool
	// Text is the content of a Go file. It must not be changed.
	Text []byte

	seq int
}

// Errors are mistakes in the source code. Each starts with a position if it has one, as in
// /app/main.go:3:7: undefined: x.
type Errors []string

func (e Errors) Error() string { return strings.Join(e, "\n") }

// Logged is an error for Update whose text already is in the log, such as the output of a
// program. Pages show it.
type Logged struct{ Err error }

func (e Logged) Error() string { return e.Err.Error() }

func (e Logged) Unwrap() error { return e.Err }

// ErrWaiting is an error for Update that needs another environment to succeed first. Pages
// do not show it.
var ErrWaiting = errors.New("another environment has errors")

// Starter is an Environment that needs a Host.
type Starter interface {
	// Start is called once, before anything else, for development and for builds. ctx is
	// canceled when the development server stops.
	Start(ctx context.Context, h *Host) error
}

// Filter is an Environment for which some files never matter.
type Filter interface {
	// Uses reports whether Update must be called if this file changes. It must be fast.
	Uses(f File) bool
}

// Claimer is an Environment that can apply some changes alone, such as those of only CSS
// in a Go file. Then no other one gets them, except those with errors, because the change
// may fix these.
type Claimer interface {
	// Claim gets every change before any Update, including the first, and returns the files
	// that also have other changes. The environments wait for it. Mistakes are for
	// Host.Report.
	Claim(c Change) (others []File)
}

// Handler is an Environment that answers requests during development.
type Handler interface {
	// Handler returns a handler that calls next for what is not for this environment. It
	// must leave URLs that start with Host.Root to next, except for its own ones.
	Handler(next http.Handler) http.Handler
}

// Follower is an Environment with something that pages have, such as code. A page keeps a
// state for it, which is a string of letters, digits, and -_.~ that only the environment
// understands.
type Follower interface {
	// State returns the state of pages that are created now, or an empty string if pages
	// only follow the environment once a script says so. It must be fast.
	State() string
	// Since returns the next state of a page, and what the page needs to get there, for its
	// script. That is encoded as JSON. If the page has everything, the state is the same. The
	// default script swaps style sheets if it gets a Swap, and loads the page again for
	// anything else.
	//
	// Host.Changed must be called if there is something new, unless that happens in Update,
	// Claim, or Commit.
	Since(state string) (next string, data any)
}

// Swap is a result of Follower.Since that says that only style sheets changed. It has the
// path of the URL of each, and something that identifies its version.
type Swap struct {
	Sheets map[string]string `json:"sheets"`
}

// Committer is an Environment with changes that must wait for the others, such as code for
// the browser that needs a new server.
type Committer interface {
	// Commit is called whenever all environments are up to date and have no errors.
	Commit()
}

// Observer is an Environment that needs to know what a program of the app has.
type Observer interface {
	// Observe is called before a program is built. The function is called once it runs, and
	// before pages know about it.
	Observe() func(ctx context.Context, p Program) error
}

// Program is a program that runs. See Observer.
type Program interface {
	// Rules returns the rules of package css as JSON, or nil if it does not have the package.
	Rules(ctx context.Context) ([]byte, error)
}

// Describer is an Environment that programs know something about.
type Describer interface {
	// Describe adds to a manifest for development. Update must call Host.Described as soon
	// as it knows what to add.
	Describe(m *assets.Manifest)
}

// Builder is an Environment that a production build needs.
type Builder interface {
	// Build writes the files of the environment. It is called in the order of
	// Config.Environments.
	Build(ctx context.Context, o *Output) error
}

const defaultPath = "/_app/"

var (
	validPath = regexp.MustCompile(`^[A-Za-z0-9/._~-]+$`)
	validName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// check completes the configuration.
func (cfg *Config) check() error {
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return err
	}
	cfg.Dir = dir
	if cfg.Path == "" {
		cfg.Path = defaultPath
	}
	p := path.Clean("/"+cfg.Path) + "/"
	if p == "//" || !validPath.MatchString(p) {
		return fmt.Errorf("kwyte: Config.Path cannot be %q", cfg.Path)
	}
	cfg.Path = p
	if cfg.Work == "" {
		cfg.Work = ".kwyte"
	}
	if !filepath.IsLocal(cfg.Work) || !strings.HasPrefix(cfg.Work, ".") {
		return fmt.Errorf("kwyte: Config.Work cannot be %q; it must be in Dir, and start with a dot, so that Go ignores it", cfg.Work)
	}
	cfg.Work = filepath.ToSlash(filepath.Clean(cfg.Work))
	if cfg.Log == nil {
		cfg.Log = log.Default()
	}
	names := map[string]bool{"kwyte": true}
	for _, e := range cfg.Environments {
		name := e.Name()
		if !validName.MatchString(name) {
			return fmt.Errorf("kwyte: %q cannot be the name of an environment", name)
		}
		if names[name] {
			return fmt.Errorf("kwyte: there are two environments with the name %q", name)
		}
		names[name] = true
	}
	return nil
}

func list(err error) []string {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrWaiting) {
		return []string{}
	}
	if e, ok := errors.AsType[Errors](err); ok {
		return e
	}
	return strings.Split(err.Error(), "\n")
}
