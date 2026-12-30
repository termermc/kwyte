package vm

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/tools/go/ssa"
)

// lockProg locks m.progMu for a change to the program. Code that only reads it has a read
// lock, and can ask for another one meanwhile, so nothing must wait in Lock.
func (m *Machine) lockProg() {
	for !m.progMu.TryLock() {
		time.Sleep(50 * time.Microsecond)
	}
}

func (m *Machine) methodValue(sel *types.Selection) *ssa.Function {
	m.progMu.RLock()
	defer m.progMu.RUnlock()
	return m.prog.MethodValue(sel)
}

func (m *Machine) funcValue(f *types.Func) *ssa.Function {
	m.progMu.RLock()
	defer m.progMu.RUnlock()
	return m.prog.FuncValue(f)
}

func (m *Machine) allPackages() []*ssa.Package {
	m.progMu.RLock()
	defer m.progMu.RUnlock()
	return m.prog.AllPackages()
}

// Edit is a new version of a source file of an interpreted package.
type Edit struct {
	Name     string
	Old, New []byte // Old is nil for a new file
}

// ErrReload means that a change needs a new load.
type ErrReload struct {
	Why string
}

func (e ErrReload) Error() string { return e.Why }

var patchSeq atomic.Int64

type patchDecl struct {
	decl ast.Decl
	head string // code before the body
	code string
	kind string // func, method, generic, const, type, var
}

// declsOf returns the declarations of a file by name.
func declsOf(fset *token.FileSet, f *ast.File, src []byte, out map[string]patchDecl) error {
	base := fset.File(f.FileStart).Base()
	text := func(from, to token.Pos) string { return string(src[int(from)-base : int(to)-base]) }
	twice := ""
	add := func(name string, d patchDecl, docs ...*ast.CommentGroup) {
		for _, doc := range docs {
			if doc != nil {
				for _, c := range doc.List {
					if strings.HasPrefix(c.Text, "//go:") {
						d.head, d.code = c.Text+"\n"+d.head, c.Text+"\n"+d.code
					}
				}
			}
		}
		if name == "_" {
			name += " " + d.code
		} else if _, ok := out[name]; ok {
			twice = name
		}
		out[name] = d
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			p := patchDecl{decl: d, code: text(d.Pos(), d.End()), kind: "func"}
			if d.Body != nil {
				p.head = text(d.Type.Pos(), d.Body.Pos())
			}
			name := d.Name.Name
			if d.Recv != nil {
				p.kind = "method"
				if d.Body != nil {
					p.head = text(d.Pos(), d.Body.Pos())
				}
				t := d.Recv.List[0].Type
				if s, ok := t.(*ast.StarExpr); ok {
					t = s.X
				}
				if id, ok := t.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			if isGenericDecl(d) {
				p.kind = "generic"
				name = text(d.Pos(), d.Type.Params.Pos())
			}
			if d.Body == nil {
				p.kind = "bodyless"
			}
			if d.Recv == nil && (name == "init" || name == "_") {
				p.kind, name = "init", name+" "+p.code
			}
			add(name, p, d.Doc)
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			for _, s := range d.Specs {
				one := &ast.GenDecl{TokPos: d.TokPos, Tok: d.Tok, Specs: []ast.Spec{s}}
				switch s := s.(type) {
				case *ast.TypeSpec:
					add(s.Name.Name, patchDecl{decl: one, code: text(s.Pos(), s.End()), kind: "type"})
				case *ast.ValueSpec:
					for _, n := range s.Names {
						p := patchDecl{decl: one, code: text(s.Pos(), s.End()), kind: d.Tok.String()}
						if d.Tok == token.CONST && usesIota(d) || len(s.Names) > 1 {
							p.kind = "group" // depends on its neighbors
							p.code = text(d.Pos(), d.End())
							p.decl = d
						}
						add(n.Name, p, d.Doc, s.Doc)
					}
				}
			}
		}
	}
	if twice != "" {
		return ErrReload{Why: twice + " is declared twice"}
	}
	return nil
}

// Patch replaces functions of a package while the program runs, and adds declarations.
// Calls that already run finish with the old code. Everything that has a function, such as
// a variable, gets the new one. It returns the names of what changed.
//
// It only checks what changed, so it refuses everything that could make other code wrong.
// The error is CodeErrors for mistakes in the new code, and ErrReload if a new load has to
// find them, or make the change.
func (p *Plugin) Patch(pkgPath string, edits []Edit) (changed []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicErr("vm", r)
		}
	}()
	prog := p.M.prog
	base := p.complete[pkgPath]
	if base == nil || !p.M.interp[base] {
		return nil, ErrReload{Why: "package " + pkgPath + " is not interpreted"}
	}
	fset := prog.Fset
	olds, news := map[string]patchDecl{}, map[string]patchDecl{}
	fileOf := map[ast.Decl]*ast.File{}
	var parsed []*ast.File
	for _, e := range edits {
		if e.Old != nil {
			tmp := token.NewFileSet()
			f, err := parser.ParseFile(tmp, e.Name, e.Old, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			if err := declsOf(tmp, f, e.Old, olds); err != nil {
				return nil, err
			}
		}
		if e.New != nil {
			f, err := parser.ParseFile(fset, e.Name, e.New, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, syntaxErrors(err)
			}
			mine := map[string]patchDecl{}
			if err := declsOf(fset, f, e.New, mine); err != nil {
				return nil, err
			}
			if f.Name.Name != base.Name() {
				return nil, ErrReload{Why: "another package name in " + e.Name}
			}
			if err := unusedImports(fset, f, p.complete); err != nil {
				return nil, err
			}
			for name, d := range mine {
				if _, ok := news[name]; ok {
					return nil, ErrReload{Why: name + " is declared twice"}
				}
				news[name] = d
				fileOf[d.decl] = f
			}
			parsed = append(parsed, f)
		}
	}
	take := map[*ast.File][]ast.Decl{}
	type replaced struct {
		obj *types.Func
		as  string
	}
	var funcs []replaced
	vars := false
	for name, d := range news {
		old, had := olds[name]
		if had && old.code == d.code && old.kind == d.kind {
			continue
		}
		f := fileOf[d.decl]
		changed = append(changed, name)
		if !had {
			if base.Scope().Lookup(name) != nil {
				return nil, ErrReload{Why: name + " is declared twice"}
			}
			switch d.kind {
			case "func", "const", "type", "var":
				vars = vars || d.kind == "var"
				take[f] = append(take[f], d.decl)
				continue
			}
			if d.kind == "group" {
				if !slices.Contains(take[f], d.decl) {
					take[f] = append(take[f], d.decl)
				}
				vars = vars || d.decl.(*ast.GenDecl).Tok == token.VAR
				continue
			}
			if d.kind == "method" { // of a new type
				typ, _, _ := strings.Cut(name, ".")
				if _, had := olds[typ]; !had && news[typ].kind == "type" {
					take[f] = append(take[f], d.decl)
					continue
				}
			}
			return nil, ErrReload{Why: "new " + d.kind + " " + name}
		}
		if d.kind != old.kind || d.kind != "func" && d.kind != "method" || d.head != old.head {
			return nil, ErrReload{Why: d.kind + " " + name + " changed"}
		}
		fd := *d.decl.(*ast.FuncDecl)
		var obj *types.Func
		if d.kind == "func" {
			obj, _ = base.Scope().Lookup(name).(*types.Func)
		} else {
			recv := fd.Recv.List[0]
			t := recv.Type
			if s, ok := t.(*ast.StarExpr); ok {
				t = s.X
			}
			tn, _ := base.Scope().Lookup(t.(*ast.Ident).Name).(*types.TypeName)
			if tn == nil {
				return nil, ErrReload{Why: "no type for " + name}
			}
			o, _, _ := types.LookupFieldOrMethod(types.NewPointer(tn.Type()), true, base, fd.Name.Name)
			obj, _ = o.(*types.Func)
			// The method becomes a function with the receiver as its first parameter.
			ft := *fd.Type
			named := func(f *ast.Field) *ast.Field {
				if len(f.Names) > 0 {
					return f
				}
				c := *f
				c.Names = []*ast.Ident{{NamePos: f.Pos(), Name: "_"}}
				return &c
			}
			list := []*ast.Field{named(recv)}
			for _, f := range ft.Params.List {
				list = append(list, named(f))
			}
			params := *ft.Params
			params.List = list
			ft.Params = &params
			fd.Type, fd.Recv = &ft, nil
		}
		if obj == nil {
			return nil, ErrReload{Why: "no function for " + name}
		}
		as := fmt.Sprint(name, "·", patchSeq.Add(1))
		fd.Name = &ast.Ident{NamePos: fd.Name.NamePos, Name: as}
		take[f] = append(take[f], &fd)
		funcs = append(funcs, replaced{obj, as})
	}
	for name, d := range olds {
		if _, ok := news[name]; !ok {
			return nil, ErrReload{Why: d.kind + " " + name + " was removed"}
		}
	}
	slices.Sort(changed)
	if len(changed) == 0 {
		return nil, nil
	}
	var files []*ast.File
	for _, f := range parsed {
		if take[f] == nil {
			continue
		}
		var decls []ast.Decl
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
				decls = append(decls, d)
			}
		}
		f.Decls = append(decls, take[f]...)
		files = append(files, f)
	}
	var tp *types.Package
	var info *types.Info
	var errs []error
	missing, implicit := "", false
	check := func() {
		tp = types.NewPackage(pkgPath, base.Name())
		for _, name := range base.Scope().Names() {
			tp.Scope().Insert(base.Scope().Lookup(name))
		}
		info = &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{},
			Implicits: map[ast.Node]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Scopes: map[ast.Node]*types.Scope{},
			Instances: map[*ast.Ident]types.Instance{}, FileVersions: map[*ast.File]string{},
		}
		errs, implicit = nil, false
		conf := types.Config{
			Importer: importerFunc(func(path string) (*types.Package, error) {
				if tp, ok := p.complete[path]; ok {
					return tp, nil
				}
				missing = path
				return nil, errors.New("not loaded")
			}),
			Error: func(err error) {
				// It only sees a part of the file, so unusedImports checks this.
				e, ok := err.(types.Error)
				if ok && e.Soft && strings.Contains(e.Msg, "imported") {
					return
				}
				if ok && strings.HasPrefix(e.Msg, "implicit assignment to unexported field") {
					implicit = true // keyLiterals removes this, unless there are other mistakes
					return
				}
				errs = append(errs, err)
			},
		}
		types.NewChecker(&conf, fset, tp, info).Files(files)
	}
	check()
	if implicit && errs == nil && keyLiterals(files, info) {
		check()
	}
	if missing != "" {
		return nil, ErrReload{Why: "package " + missing + " is new"}
	}
	if implicit && errs == nil {
		return nil, ErrReload{Why: "a literal sets unexported fields"}
	}
	if errs != nil {
		var code CodeErrors
		for _, err := range errs {
			code = append(code, typeError(err))
		}
		return nil, code
	}
	p.M.patches.Store(tp, true)
	orderCalls(tp, files, info)
	p.M.lockProg()
	sp := prog.CreatePackage(tp, files, info, false)
	p.M.progMu.Unlock()
	sp.Build()
	p.M.lockProg()
	for _, f := range files {
		for _, d := range f.Decls {
			var ids []*ast.Ident
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					ids = []*ast.Ident{d.Name}
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						ids = append(ids, s.Name)
					case *ast.ValueSpec:
						ids = append(ids, s.Names...)
					}
				}
			}
			for _, id := range ids {
				if id.Name != "_" && !strings.Contains(id.Name, "·") {
					base.Scope().Insert(info.Defs[id])
				}
			}
		}
	}
	p.M.progMu.Unlock()
	dropSyntax([]sourcePkg{{fset: fset, types: tp, files: files, info: info}})
	if vars {
		p.M.runInits(context.Background(), []*ssa.Function{sp.Func("init")})
	}
	// Nothing can fail from here on, so either all functions change or none.
	for _, r := range funcs {
		fn := prog.FuncValue(r.obj)
		if fn == nil || sp.Func(r.as) == nil {
			return nil, ErrReload{Why: "no code for " + r.obj.FullName()}
		}
		p.M.funcOf(fn).next.Store(p.M.funcOf(sp.Func(r.as)))
	}
	return changed, nil
}

// usesIota reports whether the constants of d depend on their neighbors.
func usesIota(d *ast.GenDecl) bool {
	found := false
	for _, s := range d.Specs {
		found = found || len(s.(*ast.ValueSpec).Values) == 0
		ast.Inspect(s, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			found = found || ok && id.Name == "iota"
			return true
		})
	}
	return found
}

// keyLiterals adds the names of the fields to composite literals without them: go/types
// only lets the package of an unexported field leave out its name, and it compares the
// packages themselves.
func keyLiterals(files []*ast.File, info *types.Info) (changed bool) {
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || len(lit.Elts) == 0 {
				return true
			}
			if _, ok := lit.Elts[0].(*ast.KeyValueExpr); ok {
				return true
			}
			t := info.Types[lit].Type
			if t == nil {
				return true
			}
			if ptr, ok := t.Underlying().(*types.Pointer); ok {
				t = ptr.Elem()
			}
			st, ok := t.Underlying().(*types.Struct)
			if !ok || st.NumFields() != len(lit.Elts) {
				return true // go/types reports the wrong number
			}
			for i, e := range lit.Elts {
				if st.Field(i).Name() == "_" {
					return true
				}
				lit.Elts[i] = &ast.KeyValueExpr{Key: &ast.Ident{NamePos: e.Pos(), Name: st.Field(i).Name()}, Colon: e.Pos(), Value: e}
			}
			changed = true
			return true
		})
	}
	return changed
}

// NewImport returns an import path in the source code of a file that the program does not
// have, or "".
func (p *Plugin) NewImport(src []byte) string {
	f, _ := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly)
	if f != nil {
		for _, s := range f.Imports {
			if path, err := strconv.Unquote(s.Path.Value); err == nil && path != "unsafe" && p.complete[path] == nil {
				return path
			}
		}
	}
	return ""
}

// unusedImports returns an error if a file does not use one of its imports.
func unusedImports(fset *token.FileSet, f *ast.File, known map[string]*types.Package) error {
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	var errs CodeErrors
	for _, s := range f.Imports {
		path, _ := strconv.Unquote(s.Path.Value)
		name := ""
		if s.Name != nil {
			name = s.Name.Name
		} else if tp := known[path]; tp != nil {
			name = tp.Name()
		}
		if name != "" && name != "_" && name != "." && !used[name] {
			errs = append(errs, fmt.Sprintf("%s: %q imported and not used", fset.Position(s.Pos()), path))
		}
	}
	if errs != nil {
		return errs
	}
	return nil
}

// FuncCode returns the code of a function in a file, or "" if it is not there. ok is
// false if the file has syntax errors.
func FuncCode(src []byte, name string) (code string, ok bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return "", false
	}
	for _, d := range f.Decls {
		if d, ok := d.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == name {
			return string(src[fset.Position(d.Pos()).Offset:fset.Position(d.End()).Offset]), true
		}
	}
	return "", true
}
