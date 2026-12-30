package yaegi

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const libGo = `package lib

func Shout(s string) string { return s + "!" }
`

const appGo = `package app

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"example.com/app/lib"
)

type item struct{ name string }

type Namer interface{ Name() string }

func (i *item) Name() string { return "old " + i.name }

func (i item) Value() string { return "value " + i.name }

const limit = 3

var count int

var opened = 0

var fn = helper

var _ Namer = (*item)(nil)

func helper(s string) string { return strings.ToUpper(s) }

func Map[T any](v T) T { return v }

func Open() error { opened++; if opened > limit { return errors.New("no") }; return nil }

func Close() error { return errors.New("closed") }

func deferred(out *[]string) { *out = append(*out, "defer") }

func Handler(manifest []byte) (http.Handler, error) {
	prefix := string(manifest)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n Namer = &item{"a"}
		method := n.Name
		parts := []string{prefix, n.Name(), method(), item{"b"}.Value(), fn("fn"), lib.Shout("x")}
		func() { defer deferred(&parts) }()
		done := make(chan string)
		go send(done)
		parts = append(parts, <-done)
		if slices.Contains(parts, "count") { count++ }
		io.WriteString(w, strings.Join(parts, "|"))
	}), nil
}

func send(c chan string) { c <- "go" }
`

type program struct {
	*Program
	t       *testing.T
	dir     string
	handler http.Handler
}

func (p *program) write(name, text string) string {
	p.t.Helper()
	name = filepath.Join(p.dir, name)
	os.MkdirAll(filepath.Dir(name), 0o755)
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
	return name
}

func open(t *testing.T) *program {
	t.Setenv("GOWORK", "off")
	p := &program{t: t, dir: t.TempDir()}
	p.write("go.mod", "module example.com/app\n\ngo 1.27\n")
	p.write("app.go", appGo)
	p.write("lib/lib.go", libGo)
	p.write("db/db.go", "package db\n")
	cmd := exec.Command("go", "list", "-deps", "net/http", "slices", "./db")
	cmd.Dir = p.dir
	list, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var compiled []Package
	for _, path := range strings.Fields(string(list)) {
		q := Package{Path: path}
		if path == "example.com/app/db" {
			q.Dir = filepath.Join(p.dir, "db")
		}
		compiled = append(compiled, q)
	}
	plan, err := json.Marshal(Plan{
		Dir: p.dir, Root: "example.com/app", Once: []string{"example.com/app.Open"},
		Interpreted: []Package{{"example.com/app/lib", filepath.Join(p.dir, "lib")}, {"example.com/app", p.dir}},
		Compiled:    compiled,
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Program = New(p.write("plan.json", string(plan)))
	if err := p.Load(); err != nil {
		t.Fatal(err)
	}
	if err := p.Open(); err != nil {
		t.Fatal(err)
	}
	p.render("m")
	return p
}

func (p *program) render(manifest string) {
	p.t.Helper()
	h, err := p.Handler([]byte(manifest))
	if err != nil {
		p.t.Fatal(err)
	}
	p.handler = h
}

func (p *program) get() string {
	w := httptest.NewRecorder()
	p.handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	return w.Body.String()
}

func (p *program) expect(want string) {
	p.t.Helper()
	if got := p.get(); got != want {
		p.t.Errorf("got  %s\nwant %s", got, want)
	}
}

// edit replaces text in a file, and puts the old text back if the program refuses it.
func (p *program) edit(name string, pairs ...string) (bool, error) {
	p.t.Helper()
	old, err := os.ReadFile(filepath.Join(p.dir, name))
	if err != nil {
		p.t.Fatal(err)
	}
	next := string(old)
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(next, pairs[i]) {
			p.t.Fatalf("no %s", pairs[i])
		}
		next = strings.Replace(next, pairs[i], pairs[i+1], 1)
	}
	path := p.write(name, next)
	changed, err := p.Update([]string{path, path})
	if err != nil {
		p.write(name, string(old))
	}
	return changed, err
}

func (p *program) change(name string, pairs ...string) {
	p.t.Helper()
	if changed, err := p.edit(name, pairs...); err != nil || !changed {
		p.t.Fatal(changed, err)
	}
}

func TestUpdate(t *testing.T) {
	p := open(t)
	p.expect("m|old a|old a|value b|FN|x!|defer|go")
	// The handler from before the changes calls the new functions.
	p.change("app.go", `"old "`, `"new "`, `"value "`, `"v2 "`, "strings.ToUpper(s)", `"<" + s + ">"`, `"defer"`, `"later"`, `"go"`, `"went"`)
	p.expect("m|new a|new a|v2 b|<fn>|x!|later|went")
	p.change("lib/lib.go", `s + "!"`, `s + "?"`)
	p.expect("m|new a|new a|v2 b|<fn>|x?|later|went")
	// Its own code changes with the next call of Handler. Variables stay.
	p.change("app.go", `fn("fn"), `, `strings.Repeat("o", opened), `)
	p.expect("m|new a|new a|v2 b|<fn>|x?|later|went")
	p.render("n")
	p.expect("n|new a|new a|v2 b|o|x?|later|went")

	// New declarations that use each other, and later changes that use them.
	p.change("app.go", "const limit = 3", "const limit = 3\n\nconst (\n\tA = iota + 1\n\tB\n)\n\ntype extra struct {\n\titem\n\tn int\n}\n\nfunc (e extra) Twice() int { return e.n * two }\n\nvar two = B\n\nfunc (i *pair) Sum() int { return i.a + i.b }\n\ntype pair struct{ a, b int }",
		`"v2 " + i.name`, `strings.Repeat(extra{i, 2}.name, extra{i, 2}.Twice())`)
	p.expect("n|new a|new a|bbbb|o|x?|later|went")
	p.change("app.go", `extra{i, 2}.Twice()`, "(&pair{A, B}).Sum()", "n * two", "n * two * two")
	p.expect("n|new a|new a|bbb|o|x?|later|went")
	// A new file, and two packages at once.
	files := []string{p.write("lib/more.go", "package lib\n\nfunc More() string { return \"more\" }\n"), filepath.Join(p.dir, "app.go")}
	data, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	p.write("app.go", strings.Replace(string(data), `return "new " + i.name`, "return lib.More()", 1))
	if changed, err := p.Update(files); !changed || err != nil {
		t.Fatal(changed, err)
	}
	p.expect("n|more|more|bbb|o|x?|later|went")

	// One package changes, and there is a mistake in the next. Undoing it is a change.
	p.write("lib/more.go", "package lib\n\nfunc More() string { return \"most\" }\n")
	good, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	p.write("app.go", strings.Replace(string(good), "lib.More()", "lib.Most()", 1))
	if _, err := p.Update(files); err == nil {
		t.Error("no error")
	}
	p.write("app.go", string(good))
	if changed, err := p.Update(files); !changed || err != nil {
		t.Error(changed, err)
	}
	p.expect("n|most|most|bbb|o|x?|later|went")

	// Declarations with directives are not changed by others in their file.
	p.change("lib/more.go", "func More", "//go:noinline\nfunc Other() {}\n\nfunc More")
	p.change("lib/more.go", `"most"`, `"all"`)
	p.expect("n|all|all|bbb|o|x?|later|went")

	// What does not change the program.
	if changed, err := p.edit("app.go", "type item", "// A comment.\ntype item"); changed || err != nil {
		t.Error(changed, err)
	}
	for _, name := range []string{"lib/lib_js.go", "other/other.go"} {
		if changed, err := p.Update([]string{p.write(name, "package lib\n")}); changed || err != nil {
			t.Error(name, changed, err)
		}
	}
	if err := p.Close(); err == nil || err.Error() != "closed" {
		t.Error(err)
	}
}

func TestRefuse(t *testing.T) {
	p := open(t)
	const before = "m|old a|old a|value b|FN|x!|defer|go"
	for _, c := range []struct {
		file, old, new string
		rebuild        bool
	}{
		{"app.go", "name string }", "name string; n int }", false},
		{"app.go", "limit = 3", "limit = 4", false},
		{"app.go", "count int", "count = 5", false},
		{"app.go", "helper(s string)", "helper(s string, more ...int)", false},
		{"app.go", "{ return v }", "{ var zero T; return zero }", false},
		{"app.go", "func helper", "func init() {}\n\nfunc helper", false},
		{"app.go", "func helper", "//go:noinline\nfunc helper", false},
		{"app.go", "func (i *item) Name", "func (i *item) Other() {}\n\nfunc (i *item) Name", false},
		{"app.go", "opened++", "opened += 2", false},
		{"app.go", "var _ Namer = (*item)(nil)", "var _ Namer = item{}", false},
		{"lib/lib.go", "func Shout", "func Say", false}, // app uses it
		{"lib/lib.go", "package lib", "package lib\n\nimport \"expvar\"\n\nvar _ = expvar.Get", true},
		{"lib/lib.go", "package lib", "//go:build js\n\npackage lib", true},
		{"app.go", "func helper", "func fn() {}\n\nfunc helper", false},
	} {
		_, err := p.edit(c.file, c.old, c.new)
		restart, ok := errors.AsType[RestartError](err)
		if !ok || restart.Rebuild != c.rebuild {
			t.Errorf("%q: %#v", c.new, err)
		}
		p.expect(before)
	}
	for _, c := range [][3]string{
		{"strings.ToUpper(s)", "undefined(s)", "undefined: undefined"},
		{"strings.ToUpper(s)", "s + 1", "mismatched types"},
		{"return strings.ToUpper(s)", "x := 1; return s", "declared and not used"},
		{"strings.ToUpper(s)", "strings.ToUpper(s", "missing ','"},
		{"strings.ToUpper(s)", "", "not enough return values"},
		{"item{\"b\"}.Value()", "item{\"b\", 1}.Value()", "too many values"},
	} {
		_, err := p.edit("app.go", c[0], c[1])
		if e, ok := errors.AsType[CodeErrors](err); !ok || !strings.Contains(e[0], c[2]) || !strings.HasPrefix(e[0], p.dir) {
			t.Errorf("%q: %v", c[1], err)
		}
		p.expect(before)
	}
	_, err := p.edit("lib/lib.go", "package lib", "package lib\n\nimport \"strings\"")
	if e, ok := errors.AsType[CodeErrors](err); !ok || !strings.Contains(e[0], `"strings" imported and not used`) {
		t.Error(err)
	}
	for _, name := range []string{"db/db.go", "style.css"} {
		if _, err := p.Update([]string{p.write(name, "package db\n")}); err != (RestartError{err.Error(), true}) {
			t.Error(name, err)
		}
	}
	// It still works after all of that.
	p.change("app.go", "strings.ToUpper(s)", `s + s`)
	p.expect("m|old a|old a|value b|fnfn|x!|defer|go")
}

func TestLoadErrors(t *testing.T) {
	p := open(t)
	p.write("app.go", strings.Replace(appGo, "strings.ToUpper(s)", "wrong", 1))
	other := New(p.file)
	if e, ok := errors.AsType[CodeErrors](other.Load()); !ok || !strings.Contains(e[0], "app.go") || !strings.Contains(e[0], "undefined: wrong") {
		t.Error(e)
	}
}

func TestUpdateWhileRunning(t *testing.T) {
	p := open(t)
	stop := make(chan bool)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if got := p.get(); !strings.HasPrefix(got, "m|old") {
						t.Error(got)
						return
					}
				}
			}
		})
	}
	last := `"value "`
	for i := range 100 {
		next := fmt.Sprintf(`"v%d "`, i)
		p.change("app.go", last, next)
		last = next
	}
	close(stop)
	wg.Wait()
	p.expect("m|old a|old a|v99 b|FN|x!|defer|go")
}
