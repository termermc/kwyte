package vm

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
)

// HostPlan says how to load a program of which the host has a part itself.
type HostPlan struct {
	Dir  string
	Env  []string // for the go command
	Root string   // the package whose functions Plugin.Call calls
	// Interp has the packages to interpret, dependencies first.
	Interp []string
	// Native has the packages that the host has. Those in the standard library can be
	// missing. Others need RegisterNativePackage if interpreted ones use them.
	Native []string
	// Source has the packages of Native with generic functions, which are interpreted.
	Source []string
}

// CodeErrors are mistakes in the code to interpret.
type CodeErrors []string

func (e CodeErrors) Error() string { return strings.Join(e, "\n") }

// LoadHost loads a program, and returns the source code of the interpreted packages by
// file name. Only packages with something to initialize are built at once.
func LoadHost(plan *HostPlan) (p *Plugin, files map[string][]byte, err error) {
	defer recoverErr(&err)
	pkgs, files, err := checkHost(plan)
	if err != nil {
		return nil, nil, err
	}
	native := map[*types.Package]bool{}
	interp := map[*types.Package]bool{}
	for _, q := range pkgs {
		orderCalls(q.types, q.files, q.info)
		if q.native {
			native[q.types] = true
		} else {
			interp[q.types] = true
		}
	}
	prog := ssa.NewProgram(pkgs[0].fset, ssa.InstantiateGenerics)
	created := map[*types.Package]bool{types.Unsafe: true}
	prog.CreatePackage(types.Unsafe, nil, nil, true)
	var imports func(tp *types.Package)
	imports = func(tp *types.Package) {
		for _, imp := range tp.Imports() {
			if !created[imp] {
				created[imp] = true
				if !interp[imp] && !native[imp] {
					prog.CreatePackage(imp, nil, nil, true)
				}
				imports(imp)
			}
		}
	}
	var src []sourcePkg
	var root *ssa.Package
	var lazy, now []*ssa.Package
	complete := map[string]*types.Package{}
	for _, q := range pkgs {
		imports(q.types)
		for _, imp := range q.types.Imports() {
			complete[imp.Path()] = imp
		}
		complete[q.types.Path()] = q.types
	}
	for _, q := range pkgs {
		sp := prog.CreatePackage(q.types, q.files, q.info, true)
		switch {
		case q.native:
			sp.Build()
			continue
		case needsInit(q.files):
			now = append(now, sp)
		default:
			lazy = append(lazy, sp)
		}
		if q.types.Path() == plan.Root {
			root = sp
		}
		src = append(src, q.sourcePkg)
	}
	if root == nil {
		return nil, nil, fmt.Errorf("package %s is not in the program", plan.Root)
	}
	for _, sp := range now {
		sp.Build()
	}
	modes := map[string]Mode{}
	for path := range stdAOTTriggers {
		modes[path] = ModeNative
	}
	for _, path := range plan.Native {
		modes[path] = ModeNative
	}
	opts := &Options{Dir: plan.Dir, Unrestricted: true, RealProcess: true, NoPreflight: true, Modes: modes}
	embeds, err := embedsOf(src, opts.loadLimits())
	if err != nil {
		return nil, nil, CodeErrors{err.Error()}
	}
	m := opts.newMachine(prog, maps.Clone(interp), func(tp *types.Package) bool { return interp[tp] })
	m.embeds, m.linknames = embeds, linknamesOf(src)
	m.GoPanic = nil // a panic ends the server, as it would in production
	p = &Plugin{Pkg: root, M: m, complete: complete}
	for _, sp := range lazy {
		m.inited(sp.Func("init"))
	}
	slices.SortFunc(now, func(a, b *ssa.Package) int {
		return slices.Index(plan.Interp, a.Pkg.Path()) - slices.Index(plan.Interp, b.Pkg.Path())
	})
	for _, sp := range now {
		f := sp.Func("init")
		m.runInits(context.Background(), []*ssa.Function{f})
		m.inited(f)
	}
	return p, files, nil
}

type hostPkg struct {
	sourcePkg
	native bool // only its generic functions are interpreted
}

// checkHost parses and checks the packages that need source code, dependencies first. The
// types of others come from the compiler. It does not use packages.LoadSyntax, which
// compiles the interpreted packages too.
func checkHost(plan *HostPlan) (out []*hostPkg, files map[string][]byte, err error) {
	config := packages.Config{Dir: plan.Dir, Env: append(os.Environ(), plan.Env...)}
	load := func(mode packages.LoadMode, paths []string) (map[string]*packages.Package, error) {
		cfg := config
		cfg.Mode = mode | packages.NeedName | packages.NeedCompiledGoFiles | packages.NeedImports | packages.NeedModule
		pkgs, err := packages.Load(&cfg, paths...)
		if err != nil {
			return nil, err
		}
		found := map[string]*packages.Package{}
		var errs CodeErrors
		for _, q := range pkgs {
			found[q.PkgPath] = q
			for _, e := range q.Errors {
				errs = append(errs, packageError(e))
			}
		}
		if errs != nil {
			return nil, errs
		}
		return found, nil
	}
	var natives map[string]*packages.Package
	var nativeErr error
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		if len(plan.Native) > 0 {
			natives, nativeErr = load(packages.NeedExportFile, plan.Native)
		}
	}()
	interp, err := load(0, plan.Interp)
	<-loaded
	if err != nil {
		return nil, nil, err
	}
	if nativeErr != nil {
		return nil, nil, fmt.Errorf("compiled packages: %w", errors.New(nativeErr.Error()))
	}

	fset := token.NewFileSet()
	known := map[string]*types.Package{"unsafe": types.Unsafe}
	fromCompiler := func(path string) (*types.Package, error) {
		if tp := known[path]; tp != nil && tp.Complete() {
			return tp, nil
		}
		q := natives[path]
		if q == nil || q.ExportFile == "" {
			return nil, fmt.Errorf("no types for package %s", path)
		}
		f, err := os.Open(q.ExportFile)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r, err := gcexportdata.NewReader(f)
		if err != nil {
			return nil, err
		}
		return gcexportdata.Read(r, fset, known, path)
	}
	check := func(q *packages.Package, importer importerFunc, keep func(name string, src []byte)) (sourcePkg, CodeErrors) {
		p := sourcePkg{fset: fset, info: &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{},
			Implicits: map[ast.Node]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Scopes: map[ast.Node]*types.Scope{},
			Instances: map[*ast.Ident]types.Instance{}, FileVersions: map[*ast.File]string{},
		}}
		var errs CodeErrors
		for _, name := range q.CompiledGoFiles {
			src, err := os.ReadFile(name)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				errs = append(errs, syntaxErrors(err)...)
				continue
			}
			p.files = append(p.files, f)
			keep(filepath.Clean(name), src)
		}
		if errs != nil {
			return p, errs
		}
		conf := types.Config{
			Importer: importer, Sizes: types.SizesFor("gc", runtime.GOARCH),
			Error: func(err error) { errs = append(errs, typeError(err)) },
		}
		if q.Module != nil && q.Module.GoVersion != "" {
			conf.GoVersion = "go" + q.Module.GoVersion
		}
		p.types = types.NewPackage(q.PkgPath, q.Name)
		types.NewChecker(&conf, fset, p.types, p.info).Files(p.files)
		return p, errs
	}

	// Packages with generic functions come first, because the types from the compiler must
	// use theirs.
	for _, path := range plan.Native { // dependencies first
		if natives[path] == nil || !embeddedStdSource(path) && !slices.Contains(plan.Source, path) {
			continue
		}
		p, errs := check(natives[path], fromCompiler, func(string, []byte) {})
		if errs != nil {
			return nil, nil, fmt.Errorf("package %s: %s", path, errs)
		}
		known[path] = p.types
		out = append(out, &hostPkg{p, true})
	}
	// After this, nothing changes known, so packages can be checked at the same time.
	for _, q := range interp {
		for path := range q.Imports {
			if path = q.Imports[path].PkgPath; interp[path] == nil && path != "unsafe" {
				if _, err := fromCompiler(path); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	files = map[string][]byte{}
	type result struct {
		sourcePkg
		errs CodeErrors
		done chan struct{}
	}
	results := map[string]*result{}
	for path := range interp {
		results[path] = &result{done: make(chan struct{})}
	}
	var mu sync.Mutex
	limit := make(chan struct{}, runtime.GOMAXPROCS(0))
	for path, q := range interp {
		go func() {
			res := results[path]
			defer close(res.done)
			for _, imp := range q.Imports {
				if dep := results[imp.PkgPath]; dep != nil {
					<-dep.done
					if dep.types == nil || dep.errs != nil {
						return // its errors are enough
					}
				}
			}
			limit <- struct{}{}
			defer func() { <-limit }()
			res.sourcePkg, res.errs = check(q, func(path string) (*types.Package, error) {
				if imp := q.Imports[path]; imp != nil {
					path = imp.PkgPath
				}
				if dep := results[path]; dep != nil {
					return dep.types, nil
				}
				return known[path], nil
			}, func(name string, src []byte) {
				mu.Lock()
				files[name] = src
				mu.Unlock()
			})
		}()
	}
	var errs CodeErrors
	for _, path := range plan.Interp {
		res := results[path]
		if res == nil {
			return nil, nil, fmt.Errorf("package %s is missing", path)
		}
		<-res.done
		errs = append(errs, res.errs...)
		out = append(out, &hostPkg{res.sourcePkg, false})
	}
	if errs != nil {
		return nil, nil, errs
	}
	return out, files, nil
}

// typeError returns the text of an error from go/types.
func typeError(err error) string {
	if e, ok := err.(types.Error); ok {
		return e.Fset.Position(e.Pos).String() + ": " + e.Msg
	}
	return err.Error()
}

// syntaxErrors returns the texts of an error from go/parser.
func syntaxErrors(err error) CodeErrors {
	list, ok := err.(scanner.ErrorList)
	if !ok {
		return CodeErrors{err.Error()}
	}
	var errs CodeErrors
	for _, e := range list {
		errs = append(errs, e.Error())
	}
	return errs
}

// inited makes later calls of an init function do nothing.
func (m *Machine) inited(f *ssa.Function) {
	done := &Func{m: m, ssa: f, code: []Instr{{Op: OpRet, A: -1}}}
	done.once.Do(func() {})
	m.funcOf(f).next.Store(done)
}

// needsInit reports whether a package has variables or init functions.
func needsInit(files []*ast.File) bool {
	for _, f := range files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				if d.Tok == token.VAR {
					return true
				}
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == "init" {
					return true
				}
			}
		}
	}
	return false
}

func packageError(e packages.Error) string {
	if e.Pos == "" || e.Pos == "-" {
		return e.Msg
	}
	return e.Pos + ": " + e.Msg
}
