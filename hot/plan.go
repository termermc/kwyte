// Package hot updates running programs when their source code changes, without
// losing their state.
//
// Output and Plan describe how to update a program that esgo compiled, and client.js
// applies that in a browser. Program keeps the versions that pages can have. Package
// browser connects these to pages.
//
// This relies on the form of esgo's output that compiler.Config.Development describes.
package hot

import (
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"hash/fnv"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"pkg.termer.net/esgo/compiler"
)

// Output prepares a module for updates. It must be the Output of the compiler
// configuration, or be called by it.
//
// The module gets a function that evaluates code in its scope. It is registered
// under the module's URL, since importing a program's main module again could run
// it twice.
//
// Function literals that a function returns are wrapped, so that they can be
// replaced while keeping the variables around them. See Keep.
func Output(f *compiler.File) error {
	if f.Package == "" || f.Code == "" {
		return nil
	}
	// This goes on the last line of the first declaration. The rest of the module
	// must not run first, since main might never return, and no line may move,
	// since the source map is already there.
	var b strings.Builder
	rest := f.Code
	for i := range f.Decls {
		d := &f.Decls[i]
		if d.Code == "" {
			continue
		}
		before, after, ok := strings.Cut(rest, d.Code)
		if !ok && i == 0 {
			return fmt.Errorf("hot: the first declaration is not in the code")
		}
		if !ok {
			continue // another Output changed it, so it cannot be kept
		}
		b.WriteString(before + wrap(d))
		if i == 0 {
			b.WriteString(setup)
		}
		rest = after
	}
	f.Code = b.String() + rest
	if !slices.ContainsFunc(f.Decls, func(d compiler.Decl) bool { return d.Kind == compiler.InitDecl && d.Name == "main" }) {
		// If this is loaded after an update, it must catch up before it is used.
		f.Code += "await globalThis.$kwyteLoaded?.(import.meta.url)\n"
	}
	return nil
}

// setup is added to each module. $kwyteKeep is a function declaration because code
// before it can run first. Neither Go names nor those
// that esgo adds start with $kwyte.
const setup = `; (globalThis.$kwyteModules ??= new Map()).set(import.meta.url, ($kwyteCode, $kwyteValue) => eval($kwyteCode)); ` +
	`function $kwyteKeep(name, i, id, f, run) { ` +
	`const kept = globalThis.$kwyteKept ??= { latest: new Map(), made: new WeakMap() }, key = import.meta.url + "#" + name; let seen; ` +
	`const live = (...args) => { const d = kept.latest.get(key); if (d !== seen) { seen = d; if (d.id === id) f = d.create(i, run) } return f(...args) }; ` +
	`kept.made.set(live, { key, id }); return live }`

// wrap returns the code of a declaration, with calls to $kwyteKeep around the literals
// that it returns.
func wrap(d *compiler.Decl) string {
	if d.Kind != compiler.FuncDecl {
		return d.Code
	}
	var b strings.Builder
	at, n := 0, 0
	for _, f := range d.Funcs {
		if f.Returned {
			fmt.Fprintf(&b, "%s$kwyteKeep(%s, %d, %s, %s, ($kwyteCode, $kwyteValue) => eval($kwyteCode))", d.Code[at:f.Start], quote(d.JS), n, quote(setupID(d)), d.Code[f.Start:f.End])
			at = f.End
			n++
		}
	}
	return b.String() + d.Code[at:]
}

// setupID identifies the code of a function, apart from the literals that it
// returns.
func setupID(d *compiler.Decl) string {
	h := fnv.New64a()
	at := 0
	for _, f := range d.Funcs {
		if f.Returned {
			io.WriteString(h, d.Code[at:f.Start]+"\x00")
			at = f.End
		}
	}
	io.WriteString(h, d.Code[at:])
	return strconv.FormatUint(h.Sum64(), 36)
}

// keep describes how to replace the literals that a function returned.
func keep(d *compiler.Decl) *Keep {
	k := &Keep{ID: setupID(d)}
	for _, f := range d.Funcs {
		if f.Returned {
			// Put it in the same place as in the declaration, for the source map.
			before := d.Code[:f.Start]
			line := strings.LastIndexByte(before, '\n') + 1
			k.Funcs = append(k.Funcs, strings.Repeat("\n", strings.Count(before, "\n"))+strings.Repeat(" ", f.Start-line-1)+"("+d.Code[f.Start:f.End]+")")
		}
	}
	return k
}

// Update describes how to change a running program.
type Update struct {
	// Reload lists reasons why it cannot be changed. If there are any, the page has
	// to load the new version.
	Reload []string `json:"reload,omitempty"`
	// Modules lists the modules to change.
	Modules []Module `json:"modules,omitempty"`
	// Polyfills is the path of esgo's polyfills, if a module needs more of them.
	Polyfills string `json:"polyfills,omitempty"`
}

// Module describes how to change a module.
type Module struct {
	Path string `json:"path"`
	// Imports lists the paths of modules that Scope uses.
	Imports []string `json:"imports,omitempty"`
	// Scope declares names that the module did not have when it was loaded.
	Scope []Binding `json:"scope,omitempty"`
	Parts []Part    `json:"parts"`
}

// Binding is code that declares a name.
type Binding struct {
	Name string `json:"name"` // or several, separated by commas
	Code string `json:"code"`
}

// Part is a new version of a declaration.
type Part struct {
	Name string `json:"name"`
	// Added is set if the loaded module does not have the name.
	Added bool `json:"added,omitzero"`
	// Kind is compiler.FuncDecl, TypeDecl for a class, or ConstDecl. Only the
	// methods of an existing class are replaced.
	Kind compiler.Kind `json:"kind"`
	Code string        `json:"code"`
	Map  string        `json:"map,omitempty"` // a data URL of the source map
	// Keep is set for functions.
	Keep *Keep `json:"keep,omitzero"`
}

// Keep describes how to replace function literals that an older version of a
// function returned, such as the render function of a component.
//
// If only those literals changed, new versions are evaluated where the old ones
// were created, so they see the same variables, with their current values.
// Otherwise the older results are stale, and the function must be called again.
type Keep struct {
	// ID identifies the code around the literals.
	ID string `json:"id"`
	// Funcs holds the code of each literal.
	Funcs []string `json:"funcs,omitempty"`
}

// NeedsReload returns why a change cannot be applied to a running program, or an
// empty string if it can.
//
// Functions can always be replaced, unless they only run when the program starts.
// Types and variables cannot, because existing values would not match. A new variable can
// be added if it is a simple value that never changes.
func NeedsReload(c compiler.Change) string {
	d := c.New
	if d == nil {
		d = c.Old
	}
	name := d.Name
	if name == "" {
		name = d.JS
	}
	if c.Package == "" {
		return "polyfill " + name + " changed"
	}
	switch d.Kind {
	case compiler.FuncDecl:
		if d.Name == "main" {
			return "func main changed" // it already ran
		}
		return ""
	case compiler.ImportDecl:
		return ""
	case compiler.ConstDecl:
		if c.Old == nil || c.New == nil {
			return ""
		}
	case compiler.TypeDecl:
		if c.Old == nil || c.New == nil || c.Old.Type == c.New.Type && c.Old.JS == c.New.JS {
			return ""
		}
	case compiler.VarDecl:
		if c.New == nil || c.Old == nil && fixed(d) {
			return "" // nothing uses it yet, or any more
		}
	case compiler.InitDecl:
		return "code that runs at the start changed"
	case compiler.ExportList:
		return "exports changed"
	}
	return fmt.Sprintf("%s %s changed", d.Kind, name)
}

// fixedValue matches a variable that is never assigned, and whose value is a string,
// number, boolean, or null.
var fixedValue = regexp.MustCompile(`^(?:export )?const [\w$]+ = (?:"(?:[^"\\\n]|\\.)*"|-?[\d.]+(?:e[+-]?\d+)?|true|false|null);?\s*$`)

// fixed reports whether a declaration can be added like a constant.
func fixed(d *compiler.Decl) bool {
	return d.Kind == compiler.ConstDecl || d.Kind == compiler.VarDecl && fixedValue.MatchString(d.Code)
}

// Plan returns how to turn a program into its next version. The program loaded one
// version, and was updated to another one since, which is applied. Those are the
// same if there were no updates. All must come from the same configuration.
//
// needsReload decides which changes can be applied, and is usually NeedsReload.
func Plan(loaded, applied, next *compiler.Result, needsReload func(compiler.Change) string) Update {
	var u Update
	changes := compiler.Diff(applied, next)
	for _, c := range changes {
		if why := needsReload(c); why != "" && !slices.Contains(u.Reload, why) {
			u.Reload = append(u.Reload, why)
		}
	}
	before, after := byPath(loaded), byPath(next)
	current := byPath(applied)

	// Modules that are not the same as when they were loaded.
	added := map[string]map[string]*compiler.Decl{} // by path and name
	for path, f := range after {
		old := before[path]
		if old == nil {
			continue
		}
		had := names(old)
		for i := range f.Decls {
			d := &f.Decls[i]
			if d.JS != "" && d.Code != "" && d.Kind != compiler.ImportDecl && (d.Kind != compiler.VarDecl || fixed(d)) && (had[d.JS] == nil || had[d.JS].Kind != d.Kind) {
				if added[path] == nil {
					added[path] = map[string]*compiler.Decl{}
				}
				added[path][d.JS] = d
			}
		}
	}

	var m *Module
	for _, c := range changes {
		d := c.New
		if d == nil || d.JS == "" || d.Code == "" || d.Kind == compiler.VarDecl && !fixed(d) {
			continue
		}
		if d.Kind == compiler.ImportDecl {
			// Functions that did not change could use the same name for something
			// else now.
			if was := names(current[c.Path])[d.JS]; c.Package != "" && was != nil && was.Name != d.Name {
				u.Reload = append(u.Reload, "import "+d.JS+" changed")
			}
			if d.Name != "" && before[pathOf(next, d.Name)] == nil {
				u.Reload = append(u.Reload, "package "+d.Name+" is new")
			}
			continue
		}
		if before[c.Path] == nil {
			continue // nothing that is loaded uses it, or there is a new import
		}
		for _, i := range after[c.Path].Imports {
			if !i.Dynamic || after[i.Path] == nil {
				continue
			}
			if before[i.Path] == nil {
				u.Reload = append(u.Reload, "package "+i.Package+" is new")
			}
			for name := range added[i.Path] {
				// import() returns what the module exported at first.
				if regexp.MustCompile(`\.` + regexp.QuoteMeta(name) + `\b`).MatchString(d.Code) {
					u.Reload = append(u.Reload, name+" is new in package "+i.Package+", which is loaded dynamically")
				}
			}
		}
		if m == nil || m.Path != c.Path {
			u.Modules = append(u.Modules, Module{Path: c.Path})
			m = &u.Modules[len(u.Modules)-1]
			m.addScope(before, after[c.Path], next, added)
			if path := polyfills(next); slices.Contains(m.Imports, path) {
				u.Polyfills = path
			}
		}
		p := Part{Name: d.JS, Added: added[c.Path][d.JS] != nil, Kind: d.Kind, Code: wrap(d)}
		if fixed(d) {
			p.Kind = compiler.ConstDecl
		}
		if d.Kind == compiler.FuncDecl {
			p.Keep = keep(d)
		}
		if text := d.SourceMap(); text != "" {
			p.Map = "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(text))
		}
		m.Parts = append(m.Parts, p)
	}
	if len(u.Reload) > 0 {
		u.Modules, u.Polyfills = nil, ""
		slices.Sort(u.Reload)
		u.Reload = slices.Compact(u.Reload)
	}
	return u
}

// addScope finds the names in f that the loaded module does not have.
func (m *Module) addScope(before map[string]*compiler.File, f *compiler.File, next *compiler.Result, added map[string]map[string]*compiler.Decl) {
	add := func(name, format string, args ...any) {
		m.Scope = append(m.Scope, Binding{name, fmt.Sprintf(format, args...)})
	}
	had := names(before[f.Path])
	for i := range f.Decls {
		d := &f.Decls[i]
		switch {
		case d.Kind == compiler.ImportDecl && d.JS == "":
			// Only for what the package does when it is loaded, which it is already.
		case d.Kind == compiler.ImportDecl && d.Name == "":
			// Polyfills, which only have to be complete.
			missing := slices.DeleteFunc(strings.Split(d.JS, ","), func(name string) bool { return had[name] != nil })
			if len(missing) > 0 {
				path := polyfills(next)
				for _, name := range missing {
					add(name, "const { %s } = $kwyteValue.module(%s)", name, quote(path))
				}
				m.Imports = append(m.Imports, path)
			}
		case d.Kind == compiler.ImportDecl:
			path := pathOf(next, d.Name)
			if path != "" && (had[d.JS] == nil || had[d.JS].Name != d.Name || len(added[path]) > 0) {
				add(d.JS, "const %s = $kwyteValue.module(%s)", d.JS, quote(path))
				m.Imports = append(m.Imports, path)
			}
		case added[f.Path][d.JS] == nil:
		case fixed(d):
			add(d.JS, "%s", d.Code)
		case d.Kind == compiler.TypeDecl:
			// There must only be one, or instanceof would not work.
			add(d.JS, "const %s = $kwyteValue.define(%s, () => %s)", d.JS, quote(d.JS), d.Code)
		default:
			add(d.JS, "const %s = $kwyteValue.added(%s)", d.JS, quote(d.JS))
		}
	}
}

// names returns the declarations of a module by each name that they declare.
func names(f *compiler.File) map[string]*compiler.Decl {
	out := map[string]*compiler.Decl{}
	if f == nil {
		return out
	}
	for i := range f.Decls {
		if d := &f.Decls[i]; d.JS != "" {
			for name := range strings.SplitSeq(d.JS, ",") {
				out[name] = d
			}
		}
	}
	return out
}

func byPath(r *compiler.Result) map[string]*compiler.File {
	out := map[string]*compiler.File{}
	for i := range r.Files {
		out[r.Files[i].Path] = &r.Files[i]
	}
	return out
}

// pathOf returns the path of a package's module, or an empty string if it is not
// part of the result.
func pathOf(r *compiler.Result, pkg string) string {
	for _, f := range r.Files {
		if f.Package == pkg {
			return f.Path
		}
	}
	return ""
}

func polyfills(r *compiler.Result) string { return pathOf(r, "") }

func quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // not possible for a string
	}
	return string(b)
}
