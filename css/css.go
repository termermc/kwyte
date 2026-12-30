//go:build !js

// Package css has the styles of an app. Styles are variables of the packages that use
// them:
//
//	var card = css.Class("card", `
//		padding: 1rem;
//		&:hover { color: var(--accent) }
//	`)
//
// The value is the name, for the attribute class. The program collects the CSS when it starts, so
// nothing has to be generated or built. A browser gets it in files, and the code for the
// browser only has the names.
//
// All of this only works in variables of a package, outside of files that are only for
// the browser. CSS must be constant, apart from that of Vendor. For values that change,
// use attributes, or variables of CSS.
package css

import (
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Sheet is a CSS file. Global is on every page. Others are only on pages that use a class
// of theirs, from when they do until the page is closed. They come after Global, in an
// order that is not defined, so an element should not have classes from two of them that
// set the same property.
type Sheet struct {
	name string
}

// Global is the sheet for all pages. Its file is called styles.
var Global = New(GlobalName)

// New returns a sheet for a large part of a site that not every page needs. The name is
// for its file, and must be unique.
func New(name string) *Sheet {
	if err := checkName(name); err != nil {
		panic("css: " + err.Error())
	}
	add(Rule{Sheet: name, Kind: KindSheet, Name: name})
	return &Sheet{name}
}

// Vendor returns a sheet that starts with CSS from elsewhere, such as the file of a
// library in a string with go:embed. Its rules can affect everything on a page, also
// after the user goes to another one. The sheet needs a class for the element around the
// library's, so that pages with that have it.
func Vendor(name, text string) *Sheet {
	s := New(name)
	add(Rule{Sheet: name, Kind: KindRaw, Body: text})
	return s
}

// Class adds a class to Global. See Sheet.Class.
func Class(name, body string) string {
	return Global.Class(name, body)
}

// Keyframes adds an animation to Global. See Sheet.Keyframes.
func Keyframes(name, body string) string {
	return Global.Keyframes(name, body)
}

// FontFace adds a font to Global. See Sheet.FontFace.
func FontFace(body string) struct{} {
	return Global.FontFace(body)
}

// Raw adds rules to Global that are not for a class, such as for :root and body:
//
//	var _ = css.Raw(`:root { --accent: teal }`)
//
// Other sheets do not have this, because their rules must not affect other pages. A class
// can have a rule such as body:has(&) instead, which applies while an element has it.
func Raw(text string) struct{} {
	add(Rule{Sheet: Global.name, Kind: KindRaw, Body: text})
	return struct{}{}
}

// Class adds a class, and returns its name, which must be unique in the app. body is what
// is between the braces. It can have nested rules.
func (s *Sheet) Class(name, body string) string {
	add(Rule{Sheet: s.name, Kind: KindClass, Name: name, Body: body})
	return name
}

// Keyframes adds an animation, and returns its name, which must be unique in the app.
func (s *Sheet) Keyframes(name, body string) string {
	add(Rule{Sheet: s.name, Kind: KindKeyframes, Name: name, Body: body})
	return name
}

// FontFace adds a font. body is what is between the braces of @font-face.
func (s *Sheet) FontFace(body string) struct{} {
	add(Rule{Sheet: s.name, Kind: KindFontFace, Body: body})
	return struct{}{}
}

// The rest of this file is for package styles and frameworks.

// Kind is what a Rule is. It is the name of the function that adds it.
type Kind string

// GlobalName is the name of Global.
const GlobalName = "style"

const (
	KindSheet     Kind = "New"
	KindClass     Kind = "Class"
	KindKeyframes Kind = "Keyframes"
	KindFontFace  Kind = "FontFace"
	KindRaw       Kind = "Raw"
)

// Rule is a part of a sheet, or a sheet itself, which comes before its parts.
type Rule struct {
	Sheet   string
	Kind    Kind
	Name    string `json:",omitempty"`
	Body    string `json:",omitempty"`
	Package string `json:",omitempty"` // import path, or empty if it is not known
	Pos     string `json:",omitempty"`
}

var (
	mu      sync.Mutex
	rules   []Rule
	named   = map[string]string{} // where each name is, by kind and name
	classes = map[string]string{} // the sheet of each
	// packages has the names of the sheets with rules from each package, apart from the
	// global one.
	packages = map[string][]string{}
	// current is nil if it is outdated. Pages use it, so they never wait for each other.
	current atomic.Pointer[state]
)

// state is what the rules result in. It never changes.
type state struct {
	files    []File
	packages map[string][]string
	classes  map[string]string
}

func load() *state {
	if s := current.Load(); s != nil {
		return s
	}
	mu.Lock()
	defer mu.Unlock()
	s := &state{NewFiles(rules), packages, maps.Clone(classes)}
	current.Store(s)
	return s
}

func add(r Rule) {
	where := caller(&r)
	fail := func(format string, args ...any) {
		panic(strings.TrimPrefix(where+": css: ", ": ") + fmt.Sprintf(format, args...))
	}
	if err := r.Check(); err != nil {
		fail("%v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if r.Name != "" {
		key := string(r.Kind) + " " + r.Name
		if old, ok := named[key]; ok {
			if old != "" {
				old = ", also at " + old
			}
			fail("there are two uses of %s with the name %q%s", r.Kind, r.Name, old)
		}
		named[key] = r.Pos
	}
	rules = append(rules, r)
	current.Store(nil)
	if r.Kind == KindClass {
		classes[r.Name] = r.Sheet
	}
	if list, ok := packages[r.Package]; !ok || r.Kind != KindSheet && r.Sheet != GlobalName && !slices.Contains(list, r.Sheet) {
		// This never changes a map or slice that Packages returned.
		packages = maps.Clone(packages)
		if r.Kind != KindSheet && r.Sheet != GlobalName {
			list = append(slices.Clip(list), r.Sheet)
		}
		packages[r.Package] = list
	}
}

// interpreter runs apps during development. There, new variables can also be created
// later, and it is not known where.
const interpreter = "pkg.termer.net/kwyte/yaegi"

var initFunc = regexp.MustCompile(`^((?:.*/)?[^/.]+)\.init(?:\.|$)`)

// caller sets which package a rule is from and where, and panics if it is not for a
// variable of that package.
func caller(r *Rule) string {
	pcs := make([]uintptr, 100)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	interpreted := false
	for {
		f, more := frames.Next()
		if r.Pos == "" && !(strings.HasPrefix(f.Function, "pkg.termer.net/kwyte/css.") && strings.HasSuffix(f.File, "css/css.go")) {
			r.Pos = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		if strings.HasPrefix(f.Function, interpreter) {
			interpreted = true
		}
		if m := initFunc.FindStringSubmatch(f.Function); m != nil {
			r.Package = m[1]
			if s, err := url.PathUnescape(m[1]); err == nil {
				r.Package = s // dots in the last part of a package path are escaped
			}
			return r.Pos
		}
		if !more {
			break
		}
	}
	if !interpreted {
		panic(r.Pos + ": css: styles must be variables of a package, and cannot be created later")
	}
	r.Pos = ""
	return ""
}

var (
	validName  = regexp.MustCompile(`^-?[A-Za-z_][A-Za-z0-9_-]*$`)
	validSheet = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)
)

func checkName(sheet string) error {
	if !validSheet.MatchString(sheet) {
		return fmt.Errorf("%q cannot be the name of a sheet, which is part of a file name", sheet)
	}
	return nil
}

// Check returns what is wrong with a rule by itself. It does not know the properties of
// CSS, and only finds mistakes that would affect other rules.
func (r Rule) Check() error {
	switch r.Kind {
	case KindSheet:
		return checkName(r.Name)
	case KindClass, KindKeyframes:
		if !validName.MatchString(r.Name) {
			return fmt.Errorf("%q cannot be a name for %s; states such as :hover go into its CSS, as &:hover { … }", r.Name, r.Kind)
		}
	}
	if err := checkBody(r.Body); err != nil {
		if r.Name != "" {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
		return err
	}
	return nil
}

// checkBody finds brackets, strings, and comments that do not end.
func checkBody(s string) error {
	var open []byte
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			i++
		case '/':
			if strings.HasPrefix(s[i:], "/*") {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 {
					return errors.New("a comment has no end")
				}
				i += end + 3
			}
		case '"', '\'':
			for i++; i < len(s) && s[i] != c && s[i] != '\n'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
			if i >= len(s) || s[i] != c {
				return errors.New("a string has no end")
			}
		case '(', '[', '{':
			open = append(open, c)
			if c == '(' && i >= 3 && strings.EqualFold(s[i-3:i], "url") {
				// Without quotes, a URL can have almost anything, such as //.
				rest := strings.TrimLeft(s[i+1:], " \t\r\n")
				if rest != "" && rest[0] != '"' && rest[0] != '\'' {
					end := strings.IndexByte(s[i:], ')')
					if end < 0 {
						return errors.New("a ( is not closed")
					}
					i += end - 1
				}
			}
		case ')', ']', '}':
			want := map[byte]byte{')': '(', ']': '[', '}': '{'}[c]
			if len(open) == 0 || open[len(open)-1] != want {
				return fmt.Errorf("there is a %c without a %c", c, want)
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("a %c is not closed", open[len(open)-1])
	}
	return nil
}

func (r Rule) css() string {
	head := ""
	switch r.Kind {
	case KindSheet:
		return ""
	case KindRaw:
		return strings.Trim(r.Body, "\r\n") + "\n"
	case KindClass:
		head = "." + r.Name
	case KindKeyframes:
		head = "@keyframes " + r.Name
	case KindFontFace:
		head = "@font-face"
	}
	if strings.TrimSpace(r.Body) == "" {
		return head + " {}\n"
	}
	if !strings.Contains(r.Body, "\n") {
		return head + " { " + strings.TrimSpace(r.Body) + " }\n"
	}
	return head + " {\n" + strings.TrimRight(strings.TrimLeft(r.Body, "\r\n"), " \t\r\n") + "\n}\n"
}

// File is a sheet as a file.
type File struct {
	Sheet string
	Hash  string // of Text
	Text  string
}

// Name returns the name of the file, which has a hash.
func (f File) Name() string {
	return f.Sheet + "-" + f.Hash + ".css"
}

// NewFiles returns the files for rules, without those that would be empty.
func NewFiles(rules []Rule) []File {
	text := map[string]*strings.Builder{}
	var names []string
	for _, r := range rules {
		b := text[r.Sheet]
		if b == nil {
			b = &strings.Builder{}
			text[r.Sheet] = b
			names = append(names, r.Sheet)
		}
		b.WriteString(r.css())
	}
	out := []File{}
	for _, name := range names {
		if s := text[name].String(); s != "" {
			sum := sha256.Sum256([]byte(s))
			hash := strings.ToLower(base32.StdEncoding.EncodeToString(sum[:5]))
			out = append(out, File{Sheet: name, Hash: hash, Text: s})
		}
	}
	return out
}

// Rules returns everything that the program has added.
func Rules() []Rule {
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(rules)
}

// Files returns the files of the program, with Global first unless it is empty. The
// result must not be changed.
func Files() []File { return load().files }

// Packages returns all packages with styles, and the names of the sheets that each uses,
// apart from Global. A package is empty if it is not known. The result must not be changed.
func Packages() map[string][]string {
	return load().packages
}

// SheetOf returns the name of the sheet that has a class, or an empty string.
func SheetOf(class string) string {
	return load().classes[class]
}
