package kwyte

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"pkg.termer.net/kwyte/assets"
)

func TestAllow(t *testing.T) {
	for in, want := range map[string]string{
		"script-src 'self'":                       "script-src 'self' 'unsafe-eval'",
		"default-src 'self'; img-src *":           "default-src 'self'; img-src *; script-src 'self' 'unsafe-eval'",
		"default-src 'none'; script-src 'none'":   "default-src 'none'; script-src 'unsafe-eval'",
		"script-src 'unsafe-eval' a.test":         "script-src a.test 'unsafe-eval'",
		"img-src 'self'":                          "img-src 'self'",
		"script-src 'self', default-src https://": "script-src 'self' 'unsafe-eval', default-src https://; script-src https:// 'unsafe-eval'",
	} {
		if got := allow(in, "script-src", "'unsafe-eval'"); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestGoErrors(t *testing.T) {
	out := "# a/b\nb/x.go:1:2: wrong\n\tmore\n# c\n/abs/y.go:3:4: bad\n"
	want := []string{"/dir/b/x.go:1:2: wrong\n\tmore", "/abs/y.go:3:4: bad"}
	if got := GoErrors("/dir", out, nil); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if got := GoErrors("/dir", "", errors.New("exit")); !slices.Equal(got, []string{"exit"}) {
		t.Errorf("got %q", got)
	}
}

// TestScript checks where the script goes, also if the page arrives in small pieces.
func TestScript(t *testing.T) {
	const script = `<script type="module" src="/_app/@kwyte/page.js"></script>`
	for _, want := range []string{
		"<!doctype html><html lang=\"a>b\">\n<head data-x>|<meta charset=utf-8></head><body>",
		"<!DOCTYPE html>|<title>x</title>",
		"<!-- <head> -->\n<html><!-- a -->|<header>x</header>",
		"|<p>Hello",
		"|Hello <b>you</b>",
		"<!doctype html><html><head>|",
		"\ufeff<html><head>|\n<link>",
	} {
		page := strings.Replace(want, "|", "", 1)
		for _, size := range []int{1, 7, len(page)} {
			s, err := NewServer(Config{})
			if err != nil {
				t.Fatal(err)
			}
			h := s.pages(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Length", "5")
				for part := range slices.Chunk([]byte(page), size) {
					w.Write(part)
					w.(http.Flusher).Flush()
				}
			}))
			get := func(dest string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("GET", "/", nil)
				r.Header.Set("Sec-Fetch-Dest", dest)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			w := get("document")
			if got := strings.Replace(w.Body.String(), script, "|", 1); got != want {
				t.Errorf("size %d: got  %s\nwant %s", size, got, want)
			}
			if w.Header().Get("Content-Length") != "" {
				t.Error("wrong length")
			}
			if got := get("empty").Body.String(); got != page {
				t.Errorf("fetch got %s", got)
			}
		}
	}
}

func TestPolicy(t *testing.T) {
	s, err := NewServer(Config{})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string][2]string{
		"default-src 'none'":                     {"default-src 'none'; script-src 'self'; connect-src 'self'", `<script type`},
		"script-src 'nonce-a1' 'strict-dynamic'": {"script-src 'nonce-a1' 'strict-dynamic'", `<script nonce="a1" type`},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.pages(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", in)
			w.Write([]byte("<!doctype html><p>x"))
		})).ServeHTTP(w, r)
		if got := w.Header().Get("Content-Security-Policy"); got != want[0] || !strings.Contains(w.Body.String(), want[1]) {
			t.Errorf("%s: got %s and %s", in, got, w.Body)
		}
	}
}

func TestWatcher(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := writeFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module test\n")
	write("a.go", "package test\nvar (\n\t//go:embed static/*.css\n\tx string\n)\n")
	write("static/a.css", "a")
	write("public/x/a.png", "a")
	w := newWatcher(dir)
	w.add(filepath.Join(dir, "public"))
	w.scan()
	step := func(name string, want ...string) {
		t.Helper()
		var got []string
		for _, f := range w.scan() {
			rel, _ := filepath.Rel(dir, f.Path)
			if f.Removed {
				rel = "-" + rel
			}
			got = append(got, rel)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	step("nothing")
	write("static/a.css", "ab")
	step("embedded file", "static/a.css")
	write("static/b.css", "b")
	step("new embedded file", "static/b.css")
	write("public/x/b.png", "b")
	step("other watched files", "public/x/b.png")
	write("static/c.txt", "c")
	write("a_test.go", "package test\n")
	write(".kwyte/x/x.go", "package x\n")
	write("node_modules/x/x.go", "package x\n")
	write("other/go.mod", "module other\n")
	write("other/x.go", "package other\n")
	step("what is not watched")
	write("sub/b.go", "package sub\n")
	step("new directory", "sub/b.go")
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	step("removed", "-sub/b.go")
}

type fake struct {
	name  string
	build func(o *Output) error
}

func (f fake) Name() string                             { return f.name }
func (f fake) Update(context.Context, Change) error     { return nil }
func (f fake) Build(_ context.Context, o *Output) error { return f.build(o) }

func TestBuild(t *testing.T) {
	dir := t.TempDir()
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, "dist", name))
		return string(data)
	}
	build := func(f func(o *Output) error) (*assets.Manifest, error) {
		return Build(t.Context(), Config{Dir: dir, Environments: []Environment{fake{"a", f}}}, BuildOptions{})
	}
	if err := writeFile(filepath.Join(dir, "dist/mine.txt"), []byte("mine")); err != nil {
		t.Fatal(err)
	}
	m, err := build(func(o *Output) error {
		return errors.Join(o.WriteFile("img/a.png", []byte("a")), o.WriteRoot("index.html", []byte("one")), o.WriteRoot("sub/x.txt", nil),
			o.WriteFile("css/a.css", o.RewriteCSS("css/a.css", []byte(`a { b: url(../img/a.png?x) url("/_app/img/a.png") url(data:x) url(b.png) url(//c/img/a.png) }`))))
	})
	if err != nil {
		t.Fatal(err)
	}
	png := "/_app/" + m.Files["img/a.png"]
	if got, want := read("_app/"+m.Files["css/a.css"]), `a { b: url(`+png+`?x) url("`+png+`") url(data:x) url(b.png) url(//c/img/a.png) }`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if _, err := build(func(*Output) error { return errors.New("no") }); err == nil || read("index.html") != "one" {
		t.Error("a build that fails changed something")
	}
	if _, err := build(func(o *Output) error { return o.WriteRoot("mine.txt", nil) }); err == nil || !strings.Contains(err.Error(), "is not from a build") {
		t.Error(err)
	}
	if _, err := build(func(o *Output) error { return o.WriteRoot("../x", nil) }); err == nil {
		t.Error("a file outside of the output")
	}
	if _, err := build(func(o *Output) error { return o.WriteRoot("index.html", []byte("two")) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist/sub")); err == nil || read("index.html") != "two" || read("mine.txt") != "mine" || read(png[1:]) != "" {
		t.Error("wrong files after another build")
	}
}

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]Config{
		"Config.Path cannot":         {Path: "/.."},
		"Config.Work cannot":         {Work: "x"},
		"cannot be the name":         {Environments: []Environment{fake{name: "a b"}}},
		"there are two environments": {Environments: []Environment{fake{name: "a"}, fake{name: "a"}}},
	} {
		if _, err := NewServer(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}
