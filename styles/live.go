package styles

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/css"
)

const cssPath = "pkg.termer.net/kwyte/css"

// styleSource is a Go file that may have styles. It is only parsed if that is needed.
type styleSource struct {
	file, text string

	once   sync.Once
	ok     bool // it has no syntax errors
	rules  []styleCall
	sheets map[string]string // names of sheets by variable
}

// styleCall is a call that adds a rule.
type styleCall struct {
	kind css.Kind
	// sheet is the variable that has the sheet, "" for the global one, or "?".
	sheet string
	name  string
	body  string
	// literal is whether body is known, because it is not made of constants. The code
	// for it is between start and end.
	literal    bool
	start, end int
	line       int
}

// key identifies a rule with a name.
func (c styleCall) key() string { return string(c.kind) + " " + c.name }

// mayHaveStyles is a fast check for whether to keep the text of a file.
func mayHaveStyles(text string) bool {
	return strings.Contains(text, cssPath) || strings.Contains(text, ".Class(") || strings.Contains(text, ".Keyframes(") || strings.Contains(text, ".FontFace(")
}

func (s *styleSource) parse() { s.once.Do(s.parseNow) }

func (s *styleSource) parseNow() {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, s.file, s.text, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	s.ok = true
	s.sheets = map[string]string{}
	pkg := ""
	imports := map[string]bool{}
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = true
		if path == cssPath {
			pkg = name
		}
	}
	isCSS := func(e ast.Expr) bool {
		x, ok := e.(*ast.Ident)
		return ok && pkg != "" && x.Name == pkg
	}
	for _, d := range file.Decls {
		vars, ok := d.(*ast.GenDecl)
		if !ok || vars.Tok != token.VAR {
			continue
		}
		for _, spec := range vars.Specs {
			spec := spec.(*ast.ValueSpec)
			for i, value := range spec.Values {
				call, ok := ast.Unparen(value).(*ast.CallExpr)
				if !ok {
					continue
				}
				if f, ok := call.Fun.(*ast.SelectorExpr); ok && isCSS(f.X) && (f.Sel.Name == "New" || f.Sel.Name == "Vendor") && len(call.Args) > 0 && i < len(spec.Names) {
					if name, ok := literal(call.Args[0]); ok {
						s.sheets[spec.Names[i].Name] = name
					}
				}
			}
			ast.Inspect(spec, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				f, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				c := styleCall{kind: css.Kind(f.Sel.Name), line: fset.Position(call.Pos()).Line}
				switch x := f.X.(type) {
				case *ast.Ident:
					if !isCSS(x) {
						c.sheet = x.Name
						if imports[x.Name] || c.kind == css.KindRaw {
							return true
						}
					}
				case *ast.SelectorExpr:
					if !isCSS(x.X) || x.Sel.Name != "Global" {
						c.sheet = "?"
					}
				default:
					return true
				}
				args := call.Args
				switch c.kind {
				case css.KindClass, css.KindKeyframes:
					if len(args) != 2 {
						return true
					}
					if c.name, ok = literal(args[0]); !ok {
						return true
					}
					args = args[1:]
				case css.KindRaw, css.KindFontFace:
					if len(args) != 1 {
						return true
					}
				default:
					return true
				}
				c.body, c.literal = literal(args[0])
				c.start, c.end = fset.Position(args[0].Pos()).Offset, fset.Position(args[0].End()).Offset
				s.rules = append(s.rules, c)
				return true
			})
		}
	}
}

// literal returns the value of a string that only consists of literals.
func literal(e ast.Expr) (string, bool) {
	switch e := ast.Unparen(e).(type) {
	case *ast.BasicLit:
		s, err := strconv.Unquote(e.Value)
		return s, err == nil && e.Kind == token.STRING
	case *ast.BinaryExpr:
		a, ok := literal(e.X)
		b, ok2 := literal(e.Y)
		return a + b, ok && ok2 && e.Op == token.ADD
	}
	return "", false
}

// liveStyles has the styles of an app during development. They come from a program that
// was built earlier, with the changes to the source code since then. So a change to CSS
// does not need another program, which could take many seconds.
type liveStyles struct {
	mu    sync.Mutex
	rules []css.Rule // of the program
	// built has the files that it was made of, and now the current ones.
	built, now map[string]*styleSource

	good  map[string]string // the last CSS without a mistake, by what it is for
	files []css.File
	state string // changes with the files
	errs  []string
}

// see gets files that changed. It returns those with changes to more than CSS, or that it
// cannot tell apart.
func (l *liveStyles) see(changed []kwyte.File) (others []kwyte.File) {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := l.now
	l.now = maps.Clone(old) // follow can still have the old one
	if l.now == nil {
		l.now = map[string]*styleSource{}
	}
	for _, f := range changed {
		if text := string(f.Text); !f.Removed && mayHaveStyles(text) {
			l.now[f.Path] = &styleSource{file: f.Path, text: text}
		} else {
			delete(l.now, f.Path)
		}
	}
	for _, f := range changed {
		if a, b := old[f.Path], l.now[f.Path]; a == nil || b == nil || !l.sameCode(a, b, old) {
			others = append(others, f)
		}
	}
	l.update()
	return others
}

// source returns the files as they are now, for follow.
func (l *liveStyles) source() map[string]*styleSource {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.now
}

// follow replaces the program, which was built from files.
func (l *liveStyles) follow(rules []css.Rule, built map[string]*styleSource) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rules, l.built = rules, built
	l.update()
}

// sheet returns the name of the sheet for a call in a file, or "" if it is not known.
func sheetIn(files map[string]*styleSource, file string, c styleCall) string {
	if c.sheet == "" {
		return css.GlobalName
	}
	if c.sheet == "?" {
		return ""
	}
	dir := filepath.Dir(file)
	for name, s := range files {
		if filepath.Dir(name) == dir {
			if s.parse(); s.sheets[c.sheet] != "" {
				return s.sheets[c.sheet]
			}
		}
	}
	return ""
}

// sameCode reports whether two versions of a file only differ in the CSS of rules.
func (l *liveStyles) sameCode(a, b *styleSource, files map[string]*styleSource) bool {
	a.parse()
	b.parse()
	if !a.ok || !b.ok || len(a.rules) != len(b.rules) {
		return false
	}
	cut := func(s *styleSource) string {
		var out strings.Builder
		at := 0
		for i, c := range s.rules {
			known := sheetIn(files, a.file, a.rules[i]) != "" || slices.ContainsFunc(l.rules, func(r css.Rule) bool { return c.name != "" && r.Kind == c.kind && r.Name == c.name })
			if c.literal && known && c.start >= at {
				out.WriteString(s.text[at:c.start] + "\x00")
				at = c.end
			}
		}
		return out.String() + s.text[at:]
	}
	return cut(a) == cut(b)
}

// update finds the current styles. It keeps those that would be a mistake.
func (l *liveStyles) update() {
	rules := slices.Clone(l.rules)
	byName := map[string]int{}
	for i, r := range rules {
		if r.Name != "" {
			byName[string(r.Kind)+" "+r.Name] = i
		}
	}
	l.errs = nil
	if l.good == nil {
		l.good = map[string]string{}
	}
	names := slices.Sorted(maps.Keys(l.now))
	for _, name := range names {
		now, built := l.now[name], l.built[name]
		if now == built {
			continue
		}
		if now.parse(); !now.ok {
			continue // compilers say why
		}
		// Rules without a name are found by what they were, if there are as many.
		var old []styleCall
		named := func(c styleCall) bool { return c.name != "" }
		if built != nil {
			built.parse()
			old = slices.DeleteFunc(slices.Clone(built.rules), named)
		}
		same := len(old) == len(slices.DeleteFunc(slices.Clone(now.rules), named))
		n := -1
		for _, c := range now.rules {
			if c.name == "" {
				n++
			}
			if !c.literal {
				continue // the next program has it
			}
			sheet := sheetIn(l.now, name, c)
			rule := css.Rule{Sheet: sheet, Kind: c.kind, Name: c.name, Body: c.body}
			at, found := byName[c.key()], false
			if c.name != "" {
				_, found = byName[c.key()]
			} else {
				before := c.body
				if same && old[n].literal && old[n].kind == c.kind {
					before = old[n].body
				}
				at = slices.IndexFunc(rules, func(r css.Rule) bool {
					return r.Kind == c.kind && r.Sheet == sheet && (r.Body == before || r.Body == c.body)
				})
				found = at >= 0
			}
			if found && rules[at].Body == c.body {
				continue
			}
			id := c.key()
			if c.name == "" {
				id = fmt.Sprint(name, " ", n)
			}
			if err := rule.Check(); err != nil {
				l.errs = append(l.errs, fmt.Sprintf("%s:%d: css: %v", name, c.line, err))
				var ok bool
				if rule.Body, ok = l.good[id]; !ok {
					continue
				}
			}
			l.good[id] = rule.Body
			if found {
				rules[at].Body = rule.Body
			} else if sheet != "" {
				if c.name != "" {
					byName[c.key()] = len(rules)
				}
				rules = append(rules, rule)
			}
		}
	}
	l.files = css.NewFiles(rules)
	var state []string
	for _, f := range l.files {
		state = append(state, f.Sheet+"."+f.Hash)
	}
	l.state = strings.Join(state, "~")
}

// status returns what identifies the current styles, and mistakes in them.
func (l *liveStyles) status() (string, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state, l.errs
}

// text returns a sheet.
func (l *liveStyles) text(sheet string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, f := range l.files {
		if f.Sheet == sheet {
			return f.Text, true
		}
	}
	return "", false
}
