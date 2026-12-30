// Package yaegi runs programs during development so that changes to functions apply
// without building or restarting anything. An interpreter runs some packages of the
// program, and the others are compiled.
//
// Only code that package interpret generates uses it.
package yaegi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/build"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"pkg.termer.net/kwyte/yaegi/internal/vm"
)

// Plan says what to run, and how.
type Plan struct {
	Dir string
	Env []string // for the go command
	// Root is the import path of a package with these functions, which it interprets:
	//
	//	func Open() error
	//	func Handler(manifest []byte) (http.Handler, error)
	//	func Close() error
	Root string
	// Interpreted has the packages to interpret, dependencies first. No other package can
	// import them.
	Interpreted []Package
	// Compiled has the other packages of the program. All that interpreted ones use, and
	// that are not in the standard library, need a call to Register.
	Compiled []Package
	// Generic has the packages of Compiled with generic functions.
	Generic []string
	// Once has functions that only run at the start, like "example.com/app.Open". A
	// change to one of them needs a restart.
	Once []string
}

// Package is a package of a program.
type Package struct{ Path, Dir string }

// Register makes a compiled package available to interpreted ones. The values of vars are
// pointers.
func Register(path string, funcs map[string]reflect.Value, types map[string]reflect.Type, vars map[string]reflect.Value) {
	vm.RegisterNativePackage(&vm.Package{Path: path, Funcs: funcs, Types: types, Vars: vars})
}

// CodeErrors are mistakes in the program. Each starts with a position, if it has one.
type CodeErrors []string

func (e CodeErrors) Error() string { return strings.Join(e, "\n") }

// List returns the errors.
func (e CodeErrors) List() []string { return e }

// RestartError means that a change needs a new process.
type RestartError struct {
	Reason string
	// Rebuild is whether the compiled part, or the Plan, may have changed too.
	Rebuild bool
}

func (e RestartError) Error() string { return e.Reason }

// NeedsRebuild returns Rebuild.
func (e RestartError) NeedsRebuild() bool { return e.Rebuild }

// Program is a program that runs.
type Program struct {
	file  string
	plan  Plan
	vm    *vm.Plugin
	files map[string][]byte // what runs, by path
	// changed is whether Update changed anything since it last returned without an error.
	changed bool
}

// New returns a program. file has a Plan as JSON, and Load reads it.
func New(file string) *Program { return &Program{file: file} }

// Load prepares the program without running Open. The error is CodeErrors if there are
// mistakes in the code. For others, the interpreter cannot run it.
func (p *Program) Load() error {
	data, err := os.ReadFile(p.file)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &p.plan); err != nil {
		return err
	}
	plan := &vm.HostPlan{Dir: p.plan.Dir, Env: p.plan.Env, Root: p.plan.Root, Source: p.plan.Generic}
	for _, q := range p.plan.Interpreted {
		plan.Interp = append(plan.Interp, q.Path)
	}
	for _, q := range p.plan.Compiled {
		plan.Native = append(plan.Native, q.Path)
	}
	p.vm, p.files, err = vm.LoadHost(plan)
	return convert(err)
}

func convert(err error) error {
	if e, ok := errors.AsType[vm.CodeErrors](err); ok {
		return CodeErrors(e)
	}
	return err
}

// call calls a function of the root package, and returns its results as T and an error.
func call[T any](p *Program, name string, args ...any) (T, error) {
	var none T
	results, err := p.vm.Call(context.Background(), name, args...)
	if err != nil {
		return none, err
	}
	last, err := results[len(results)-1].Interface()
	if err != nil {
		return none, err
	}
	if err, ok := last.(error); ok && err != nil {
		return none, err
	}
	if len(results) == 1 {
		return none, nil
	}
	v, err := results[0].Interface()
	if err != nil {
		return none, err
	}
	t, ok := v.(T)
	if !ok {
		return none, fmt.Errorf("%s returned %T", name, v)
	}
	return t, nil
}

// Open calls Open.
func (p *Program) Open() error {
	_, err := call[any](p, "Open")
	return err
}

// Handler calls Handler.
func (p *Program) Handler(manifest []byte) (http.Handler, error) {
	return call[http.Handler](p, "Handler", manifest)
}

// Close calls Close.
func (p *Program) Close() error {
	_, err := call[any](p, "Close")
	return err
}

// Update makes the program match the files with these absolute paths, which may have
// changed. It reports whether anything did. Handler must be called again after that, for
// functions that already ran. An error is CodeErrors or a RestartError. The old code still
// runs then, but some packages may already have changed. The next call without an error
// reports that.
func (p *Program) Update(names []string) (changed bool, err error) {
	edits := map[string][]vm.Edit{}
	seen := map[string]bool{}
	for _, name := range names {
		name = filepath.Clean(name)
		if seen[name] {
			continue
		}
		seen[name] = true
		dir := filepath.Dir(name)
		path := pathOf(p.plan.Interpreted, dir)
		if filepath.Ext(name) != ".go" {
			return false, RestartError{filepath.Base(name) + " changed", true}
		}
		if path == "" {
			if pathOf(p.plan.Compiled, dir) != "" {
				return false, RestartError{"a compiled package changed", true}
			}
			continue // the program does not use it, unless an import changes too
		}
		old := p.files[name]
		data, err := os.ReadFile(name)
		if err != nil {
			if old != nil {
				return false, RestartError{filepath.Base(name) + " was removed", true}
			}
			continue
		}
		used, err := build.Default.MatchFile(dir, filepath.Base(name))
		if err != nil {
			used = old != nil // Patch finds the mistake
		}
		if !used {
			if old != nil {
				return false, RestartError{filepath.Base(name) + " has other build constraints", true}
			}
			continue // for browsers
		}
		if string(old) != string(data) || old == nil {
			if path := p.vm.NewImport(data); path != "" {
				return false, RestartError{"it does not have package " + path, true}
			}
			edits[path] = append(edits[path], vm.Edit{Name: name, Old: old, New: data})
		}
	}
	for _, q := range p.plan.Interpreted { // dependencies first
		if edits[q.Path] == nil {
			continue
		}
		for _, e := range edits[q.Path] {
			if needsRestart := p.changesOnce(q.Path, e); needsRestart != "" {
				return false, RestartError{needsRestart + " only runs at the start", false}
			}
		}
		names, err := p.vm.Patch(q.Path, edits[q.Path])
		if e, ok := errors.AsType[vm.ErrReload](err); ok {
			return false, RestartError{e.Why, false}
		}
		if e, ok := errors.AsType[vm.CodeErrors](err); ok {
			return false, CodeErrors(e)
		}
		if err != nil {
			return false, RestartError{err.Error(), false}
		}
		p.changed = p.changed || len(names) > 0
		for _, e := range edits[q.Path] {
			p.files[e.Name] = e.New
		}
	}
	changed, p.changed = p.changed, false
	return changed, nil
}

func pathOf(pkgs []Package, dir string) string {
	for _, q := range pkgs {
		if q.Dir != "" && filepath.Clean(q.Dir) == dir {
			return q.Path
		}
	}
	return ""
}

// changesOnce returns the name of a function of Plan.Once that an edit changes.
func (p *Program) changesOnce(path string, e vm.Edit) string {
	for _, once := range p.plan.Once {
		name, ok := strings.CutPrefix(once, path+".")
		if !ok {
			continue
		}
		old, _ := vm.FuncCode(e.Old, name)
		if code, ok := vm.FuncCode(e.New, name); ok && code != old {
			return name
		}
	}
	return ""
}
