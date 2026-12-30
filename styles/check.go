package styles

import (
	"context"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"pkg.termer.net/kwyte"
)

// Mode is what Mistakes needs of packages.
const Mode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedExportFile

// Mistakes returns the uses of package css in a package that would not work. The package
// needs its syntax and types, as from packages.Load with Mode.
func Mistakes(pkg *packages.Package) []error {
	if pkg.Imports[cssPath] == nil && !usesSheets(pkg) || pkg.PkgPath == cssPath {
		return nil
	}
	var errs []error
	check := func(n ast.Node, inFunc bool) {
		var visit func(n ast.Node, inFunc bool)
		visit = func(n ast.Node, inFunc bool) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.FuncLit:
					visit(n.Body, true)
					return false
				case *ast.CallExpr:
					fn, ok := object(pkg.TypesInfo, n.Fun).(*types.Func)
					if !ok || fn.Pkg() == nil || fn.Pkg().Path() != cssPath {
						return true
					}
					if inFunc {
						errs = append(errs, fmt.Errorf("%s: css.%s must be used for a variable of the package, outside of functions", pkg.Fset.Position(n.Pos()), fn.Name()))
						return true
					}
					for i, arg := range n.Args {
						if pkg.TypesInfo.Types[arg].Value == nil && !(fn.Name() == "Vendor" && i == 1) {
							errs = append(errs, fmt.Errorf("%s: this must be a constant, because css.%s runs before the app does; use a variable of CSS for values that change", pkg.Fset.Position(arg.Pos()), fn.Name()))
						}
					}
				}
				return true
			})
		}
		visit(n, inFunc)
	}
	for _, file := range pkg.Syntax {
		for _, d := range file.Decls {
			_, isFunc := d.(*ast.FuncDecl)
			check(d, isFunc)
		}
	}
	for _, name := range pkg.IgnoredFiles {
		data, err := os.ReadFile(name)
		if err != nil || filepath.Ext(name) != ".go" || !browserOnly(string(data)) {
			continue
		}
		s := &styleSource{file: name, text: string(data)}
		if s.parse(); len(s.rules)+len(s.sheets) > 0 {
			errs = append(errs, fmt.Errorf("%s: this file is only for the browser, so its styles would be missing; move them to a file without js in its build constraint", name))
		}
	}
	return errs
}

// usesSheets reports whether a package may use a sheet of another one.
func usesSheets(pkg *packages.Package) bool {
	for _, obj := range pkg.TypesInfo.Uses {
		if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == cssPath {
			return true
		}
	}
	return false
}

// browserOnly reports whether the build constraint of a file needs the js tag.
func browserOnly(text string) bool {
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if constraint.IsGoBuild(line) {
			x, err := constraint.Parse(line)
			return err == nil && x.Eval(func(tag string) bool { return tag == "js" || tag == "esgo" }) && !x.Eval(func(string) bool { return false })
		}
	}
	return false
}

// Check returns the mistakes in packages with styles, given their paths. All must also
// compile without the js tag, since their styles come from a native program.
func Check(ctx context.Context, dir string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	pkgs, err := packages.Load(&packages.Config{Context: ctx, Mode: Mode, Dir: dir}, paths...)
	if err != nil {
		return err
	}
	var errs kwyte.Errors
	for _, pkg := range pkgs {
		if len(pkg.Errors) == 0 {
			for _, err := range Mistakes(pkg) {
				errs = append(errs, err.Error())
			}
			continue
		}
		// Those of the go command repeat the others, without all of the path.
		found := slices.DeleteFunc(slices.Clone(pkg.Errors), func(e packages.Error) bool { return e.Pos == "" || e.Pos == "-" })
		if len(found) == 0 {
			found = pkg.Errors
		}
		for _, err := range found {
			errs = append(errs, err.Error()) // compilers for browsers find the same ones
		}
		errs = append(errs, fmt.Sprintf("package %s has styles, so it must also compile outside of browsers", pkg.PkgPath))
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

func object(info *types.Info, e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return info.Uses[e]
	case *ast.SelectorExpr:
		return info.Uses[e.Sel]
	}
	return nil
}
