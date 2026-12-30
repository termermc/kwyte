package hot

import (
	_ "embed"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"pkg.termer.net/esgo/compiler"
)

//go:embed client.js
var client string

// Client returns the JavaScript module that applies updates in a browser.
func Client() string { return client }

// maxVersions limits how many versions a Program keeps. Pages with an older one load again
// at the next change.
const maxVersions = 100

// Program compiles packages for the browser when it is told to, and keeps the versions that
// pages can still have. It is an HTTP handler that serves the modules of each version at
// /@<version>/<path>, since all modules of a page must have the same one.
type Program struct {
	compiler *compiler.Compiler
	run      string // makes versions different each time the program starts

	mu       sync.Mutex
	count    int
	versions map[string]*compiler.Result
	order    []string
}

// New returns a Program. It sets cfg.Development, and calls cfg.Output before
// preparing each module.
func New(cfg compiler.Config) *Program {
	cfg.Development = true
	output := cfg.Output
	cfg.Output = func(f *compiler.File) error {
		if output != nil {
			if err := output(f); err != nil {
				return err
			}
		}
		return Output(f)
	}
	return &Program{
		compiler: compiler.New(cfg), versions: map[string]*compiler.Result{},
		run: strconv.FormatInt(time.Now().UnixMilli(), 36),
	}
}

// Compile compiles the packages matching patterns, and returns the name of the version. That
// is still the previous one if nothing changed. Errors are those of compiler.Compile.
func (p *Program) Compile(patterns ...string) (version string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	res, err := p.compiler.Compile(patterns...)
	if err != nil {
		return "", err
	}
	if len(p.order) > 0 {
		latest := p.order[len(p.order)-1]
		if !changed(p.versions[latest], res) {
			p.versions[latest] = res // for its source maps
			return latest, nil
		}
	}
	p.count++
	version = p.run + "-" + strconv.Itoa(p.count)
	p.versions[version] = res
	p.order = append(p.order, version)
	if len(p.order) > maxVersions {
		delete(p.versions, p.order[0])
		p.order = p.order[1:]
	}
	return version, nil
}

// changed reports whether any module is different, apart from source maps, which
// alone are no reason to update a page.
func changed(old, new *compiler.Result) bool {
	if len(old.Files) != len(new.Files) {
		return true
	}
	for i := range old.Files {
		if a, b := &old.Files[i], &new.Files[i]; a.Path != b.Path || a.Code != b.Code {
			return true
		}
	}
	return len(compiler.Diff(old, new)) > 0
}

// Version returns a version that Compile returned, or nil if the program does not have it
// anymore.
func (p *Program) Version(name string) *compiler.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.versions[name]
}

// ServeHTTP implements http.Handler.
func (p *Program) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	version, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/@"), "/")
	if res := p.Version(version); res != nil {
		source, isMap := strings.CutSuffix(path, ".map")
		for _, f := range res.Files {
			switch {
			case f.Path != source:
			case !isMap:
				send(w, "text/javascript; charset=utf-8", f.Code)
				return
			case f.SourceMap != "":
				send(w, "application/json", f.SourceMap)
				return
			}
		}
	}
	http.NotFound(w, r)
}

func send(w http.ResponseWriter, contentType, text string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Write([]byte(text))
}
