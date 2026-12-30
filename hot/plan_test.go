package hot

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pkg.termer.net/esgo/compiler"
)

// TestPlan checks which edits need a reload, and applies the others to a program
// that runs in Node. The program prints when it starts, and then after each
// update.
func TestPlan(t *testing.T) {
	const program = `package main

import (
	"example.com/x/lib"
	"syscall/js"
)

type point struct{ x int }

type wrapped int

func (w wrapped) Text() string { return "wrapped" }

type texter interface{ Text() string }

const limit = 3

var count = 1

func unused() {}

func area(p point) int { return p.x * limit }

func show() {
	count++
	var v texter = wrapped(2)
	println(count, area(point{2}), v.Text(), lib.Name())
}

func wait() int { return 1 }

func fail(p *point) int {
	return p.x
}

func main() {
	js.Global().Set("show", js.FuncOf(func(js.Value, []js.Value) any { show(); return nil }))
	js.Global().Set("fail", js.FuncOf(func(js.Value, []js.Value) any { return fail(nil) }))
	show()
}
`
	// Here show calls what counter returned, and check prints whether it is stale.
	const returns = `package main

import (
	"strconv"
	"syscall/js"
)

func counter(flip bool) func() string {
	total := 0
	const label = "n"
	var prefix = []string{label}
	if flip {
		return func() string { return "flipped" }
	}
	return func() string {
		total++
		return prefix[0] + strconv.Itoa(total)
	}
}

func other() int { return 1 }

var a, b = counter(false), counter(true)

func main() {
	js.Global().Set("show", js.FuncOf(func(js.Value, []js.Value) any { println(a(), b(), other()); return nil }))
	js.Global().Set("fail", js.FuncOf(func(js.Value, []js.Value) any { return a() }))
	js.Global().Set("check", js.FuncOf(func(_ js.Value, args []js.Value) any {
		println(args[0].Invoke(js.ValueOf(counter), js.ValueOf(a)).Bool())
		return nil
	}))
}
`
	const lib = "package lib\n\nfunc Name() string { return \"lib\" }\n"
	type edit struct{ file, old, new string }
	for _, test := range []struct {
		name  string   // starting with "keep" for the program returns
		edits [][]edit // for each update
		want  string   // reasons to reload, or the output
	}{
		{"nothing", [][]edit{{}}, "2 6 wrapped lib\n3 6 wrapped lib\n"},
		{"body", [][]edit{{{"main.go", "p.x * limit", "p.x + limit"}}}, "2 6 wrapped lib\n3 5 wrapped lib\n"},
		{"twice", [][]edit{{{"main.go", "p.x * limit", "p.x + limit"}}, {{"main.go", "p.x + limit", "p.x"}}}, "2 6 wrapped lib\n3 5 wrapped lib\n4 2 wrapped lib\n"},
		{"back again", [][]edit{{{"main.go", "p.x * limit", "p.x + limit"}}, {{"main.go", "p.x + limit", "p.x * limit"}}}, "2 6 wrapped lib\n3 5 wrapped lib\n4 6 wrapped lib\n"},
		{"async", [][]edit{{{"main.go", "\tcount++\n", "\tcount += <-ready()\n"}, {"main.go", "func wait", "func ready() chan int { c := make(chan int, 1); c <- 5; return c }\n\nfunc wait"}, {"main.go", "any { show(); return nil }", "any { go show(); return nil }"}, {"main.go", "\tshow()\n}", "\tgo show()\n}"}}}, "2 6 wrapped lib\n7 6 wrapped lib\n"},
		{"new constant", [][]edit{{{"main.go", "const limit = 3", "const limit = 3\n\nconst more = 10"}, {"main.go", "p.x * limit", "p.x * more"}}}, "2 6 wrapped lib\n3 20 wrapped lib\n"},
		{"constant", [][]edit{{{"main.go", "limit = 3", "limit = 4"}}}, "reload: const limit changed"},
		{"variable", [][]edit{{{"main.go", "count = 1", "count = 2"}}}, "reload: var count changed"},
		{"new variable", [][]edit{{{"main.go", "var count = 1", "var count = 1\n\nvar extra = []int{1}"}}}, "reload: var extra changed"},
		{"new variable that changes", [][]edit{{{"main.go", "var count = 1", "var count = 1\n\nvar extra int"}, {"main.go", "\tcount++\n", "\tcount++\n\textra++\n"}}}, "reload: var extra changed"},
		{"new variable that never changes", [][]edit{
			{{"main.go", "var count = 1", "var count = 1\n\nvar extra = \"a \\\"b\\\"\""}, {"main.go", "v.Text()", "v.Text()+extra"}},
			{{"lib/lib.go", "func Name", "var More = 7\n\nfunc Name"}},
			{{"main.go", "area(point{2})", "lib.More"}},
		}, "2 6 wrapped lib\n3 6 wrappeda \"b\" lib\n4 6 wrappeda \"b\" lib\n5 7 wrappeda \"b\" lib\n"},
		{"new variable, and then another value", [][]edit{
			{{"main.go", "var count = 1", "var count = 1\n\nvar extra = 1"}},
			{{"main.go", "extra = 1", "extra = 2"}},
		}, "reload: var extra changed"},
		{"field", [][]edit{{{"main.go", "x int }", "x, y int }"}, {"main.go", "point{2}", "point{x: 2}"}}}, "reload: type point changed"},
		{"new type", [][]edit{{{"main.go", "const limit", "type pair struct{ a, b int }\n\nconst limit"}, {"main.go", "return p.x * limit", "q := pair{p.x, 1}\n\treturn q.a + q.b"}}}, "2 6 wrapped lib\n3 3 wrapped lib\n"},
		{"new class", [][]edit{
			{{"main.go", "const limit", "//js:typed\ntype other struct{ a int }\n\nfunc (o *other) Text() string { return \"other\" }\n\nconst limit"}, {"main.go", "= wrapped(2)", "= &other{1}"}},
			{{"main.go", `"other"`, `"other 2"`}},
			{{"main.go", "var v texter = &other{1}", "var v texter = &other{1}\n\tif o, ok := v.(*other); ok {\n\t\tprintln(\"is other\", o.a)\n\t}"}},
		}, "2 6 wrapped lib\n3 6 other lib\n4 6 other 2 lib\nis other 1\n5 6 other 2 lib\n"},
		{"init", [][]edit{{{"main.go", "func unused() {}", "func init() { println() }"}}}, "reload: code that runs at the start changed"},
		{"main", [][]edit{{{"main.go", "\tshow()\n}", "\tshow()\n\tshow()\n}"}}}, "reload: func main changed"},
		{"removed function", [][]edit{{{"main.go", "func unused() {}\n", ""}}}, "2 6 wrapped lib\n3 6 wrapped lib\n"},
		{"polyfill in polyfills.js", [][]edit{{{"main.go", "p.x * limit", "p.x / limit"}}}, "2 6 wrapped lib\n3 0 wrapped lib\n"},
		{"polyfill in own/all.js", [][]edit{{{"main.go", "p.x * limit", "p.x / limit"}}}, "2 6 wrapped lib\n3 0 wrapped lib\n"},
		{"other package", [][]edit{
			{{"lib/lib.go", "func Name", "const Suffix = \"?\"\n\nfunc Long() string { return Name() + Suffix }\n\nfunc Name"}},
			{{"main.go", "lib.Name()", "lib.Long()"}},
			{{"lib/lib.go", "+ Suffix", "+ Suffix + Suffix"}, {"main.go", "v.Text()", "v.Text() + lib.Suffix"}},
		}, "2 6 wrapped lib\n3 6 wrapped lib\n4 6 wrapped lib?\n5 6 wrapped? lib??\n"},
		{"new import", [][]edit{{{"main.go", "\"syscall/js\"", "\"syscall/js\"\n\t\"example.com/x/more\""}, {"main.go", "p.x * limit", "more.More"}}}, "reload: package example.com/x/more is new"},
		{"keep", [][]edit{
			{{"main.go", "total++", "total += 10"}},
			{{"main.go", "return 1", "return 2"}},
			{{"main.go", `"flipped"`, `"flip"`}, {"main.go", "total += 10", "total += 5"}},
		}, "n10 flipped 1\nfalse\nn20 flipped 2\nfalse\nn25 flip 2\nfalse\n"},
		{"keep, with a new helper", [][]edit{
			{{"main.go", "func other", "func fetch(n int) int { if n > 100 { return 0 }; return n * 2 }\n\nfunc other"}, {"main.go", "Itoa(total)", "Itoa(fetch(total))"}},
			{{"main.go", "return n * 2", "return n * 3"}},
		}, "n2 flipped 1\nfalse\nn6 flipped 1\nfalse\n"},
		{"keep, with a new name that a variable has", [][]edit{
			{{"main.go", "func other() int { return 1 }", "func prefix(n int) int { if n > 100 { return 0 }; return n * 2 }\n\nfunc other() int { return prefix(4) }"}, {"main.go", "total++", "total += 3"}},
		}, "n3 flipped 8\nfalse\n"},
		{"keep, but setup changed", [][]edit{
			{{"main.go", "total := 0", "total := 7"}, {"main.go", "total++", "total += 3"}},
			{{"main.go", "total := 7", "total := 0"}},
		}, "n1 flipped 1\ntrue\nn4 flipped 1\nfalse\n"},
		{"keep, but a variable is needed in another form", [][]edit{
			{{"main.go", "total++", "p := &total\n\t\t*p++"}},
		}, "n1 flipped 1\ntrue\n"},
		{"keep, stack trace", [][]edit{
			{{"main.go", "\t\ttotal++\n", "\t\ttotal++\n\t\tif total == 2 {\n\t\t\tvar p *struct{ n int }\n\t\t\treturn strconv.Itoa(p.n + 1)\n\t\t}\n"}, {"main.go", "func other", "\n\n\nfunc other"}},
		}, "n1 flipped 1\nfalse\nmain.go LINE\n"},
		{"stack trace", [][]edit{{{"main.go", "\treturn p.x\n", "\tif false {\n\t\treturn 1\n\t}\n\treturn p.x + 1\n"}, {"main.go", "const limit", "\n\n\nconst limit"}}}, "2 6 wrapped lib\n3 6 wrapped lib\nmain.go LINE\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir, out := t.TempDir(), t.TempDir()
			write := func(path, text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{"main.go": program, "lib/lib.go": lib, "more/more.go": "package more\n\nvar More = 1\n", "go.mod": "module example.com/x\n\ngo 1.27\n"}
			if strings.HasPrefix(test.name, "keep") {
				files["main.go"] = returns
			}
			for name, text := range files {
				write(filepath.Join(dir, name), text)
			}
			cfg := compiler.Config{Dir: dir, Env: []string{"GOWORK=off"}, Development: true, SourceMaps: true, Output: Output}
			if strings.HasPrefix(test.name, "polyfill") {
				if name := strings.TrimPrefix(test.name, "polyfill in "); name != compiler.DefaultPolyfills {
					cfg.Polyfills = name
				}
			}
			c := compiler.New(cfg)
			compile := func() *compiler.Result {
				t.Helper()
				res, err := c.Compile(".")
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			loaded := compile()
			applied := loaded
			var updates []Update
			for _, edits := range test.edits {
				for _, e := range edits {
					if !strings.Contains(files[e.file], e.old) {
						t.Fatalf("no %q", e.old)
					}
					files[e.file] = strings.Replace(files[e.file], e.old, e.new, 1)
					write(filepath.Join(dir, e.file), files[e.file])
				}
				next := compile()
				u := Plan(loaded, applied, next, NeedsReload)
				if len(u.Reload) > 0 {
					if got := "reload: " + strings.Join(u.Reload, ", "); got != test.want {
						t.Errorf("got %s\nwant %s", got, test.want)
					}
					return
				}
				applied = next
				updates = append(updates, u)
			}
			for _, f := range loaded.Files {
				write(filepath.Join(out, "@1", f.Path), f.Code)
				if f.SourceMap != "" {
					write(filepath.Join(out, "@1", f.Path+".map"), f.SourceMap)
				}
			}
			write(filepath.Join(out, "client.js"), Client())
			write(filepath.Join(out, "package.json"), `{"type": "module"}`)
			data, err := json.Marshal(updates)
			if err != nil {
				t.Fatal(err)
			}
			script := `import "./@1/main.js"
import { apply, stale } from "./client.js"
for (const u of ` + string(data) + `) {
  if (!(await apply(u, new URL("./@1/", import.meta.url).href))) throw new Error("not applied")
  show()
  globalThis.check?.(stale)
}
`
			want := test.want
			if strings.HasSuffix(test.name, "stack trace") {
				script += `try { fail() } catch (e) { console.log(/\w+\.go:\d+/.exec(e.stack)?.[0].replace(":", " ")) }` + "\n"
				line := strings.Count(files["main.go"][:max(strings.Index(files["main.go"], "return p.x + 1"), strings.Index(files["main.go"], "p.n + 1"))], "\n") + 1
				want = strings.Replace(want, "LINE", string(must(json.Marshal(line))), 1)
			}
			write(filepath.Join(out, "run.js"), script)
			got, err := exec.Command("node", "--enable-source-maps", filepath.Join(out, "run.js")).CombinedOutput()
			if err != nil || string(got) != want {
				t.Errorf("%v\n%s\nwant\n%s", err, got, want)
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestPlanDynamic checks which edits around dynamic imports need a reload.
func TestPlanDynamic(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "pkg.termer.net/esgo").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSpace(string(out))
	const program = `package main

import (
	//js:dynamic
	"x/a"
	"pkg.termer.net/esgo/meta"
)

func open() { meta.MustDyn(func() { a.Show() }) }

func main() { open() }
`
	files := map[string]string{
		"go.mod":  "module x\n\ngo 1.27.5\n\nrequire pkg.termer.net/esgo v0.0.0\n\nreplace pkg.termer.net/esgo => " + repo + "\n",
		"main.go": program,
		"a/a.go":  "package a\n\nconst C = 1\n\nfunc Show() { println(1) }\n",
		"b/b.go":  "package b\n\nconst C = 1\n\nfunc Show() { println(1) }\n",
	}
	dir := t.TempDir()
	c := compiler.New(compiler.Config{Dir: dir, Env: []string{"GOWORK=off"}, Development: true, Output: Output})
	compile := func(edits ...string) *compiler.Result {
		t.Helper()
		for name, text := range files {
			for i := 0; i < len(edits); i += 3 {
				if edits[i] == name {
					text = strings.Replace(text, edits[i+1], edits[i+2], 1)
				}
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		res, err := c.Compile(".")
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	loaded := compile()
	for _, test := range []struct {
		want  string
		edits []string
	}{
		{"", []string{"a/a.go", "println(1)", "println(2)"}},
		{"", []string{"main.go", "{ a.Show() }", "{ a.Show(); a.Show() }"}},
		{"", []string{"a/a.go", "func Show", "func More() { println(3) }\n\nfunc Show"}},
		{"More is new in package x/a, which is loaded dynamically", []string{"a/a.go", "func Show", "func More() { println(3) }\n\nfunc Show", "main.go", "a.Show()", "a.More()"}},
		{"", []string{"a/a.go", "func Show", "func More() { println(3) }\n\nfunc Show", "main.go", "a.Show()", "a.Show(); a.Show()"}},
		{"package x/b is new", []string{"main.go", "\"x/a\"", "\"x/a\"\n\t//js:dynamic\n\t\"x/b\"", "main.go", "a.Show()", "a.Show(); b.Show()"}},
	} {
		u := Plan(loaded, loaded, compile(test.edits...), NeedsReload)
		if got := strings.Join(u.Reload, ", "); got != test.want && !(test.want != "" && strings.Contains(got, test.want)) {
			t.Errorf("%q: got %q, want %q", test.edits, got, test.want)
		}
	}
}
