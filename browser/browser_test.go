package browser_test

import (
	"context"
	_ "embed"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pkg.termer.net/esgo/compiler"
	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/browser"
	"pkg.termer.net/kwyte/internal/browsertest"
	"pkg.termer.net/kwyte/static"
)

//go:embed browser_test.js
var script string

// start is like the default, but counts the updates.
const start = `import { followCode } from "./browser.js"
globalThis.updates = 0
export const start = async (app) => {
  let ui
  followCode(app, ({ latest, stale }) => { ui[app.refresh.name](latest, stale); updates++ })
  if (!app.version) return
  ui = await import(app.refresh.url)
  await import(app.entries[app.entry])
}
`

func config(t *testing.T, dir string, cfg browser.Config) kwyte.Config {
	cfg.Entries = []browser.Entry{{Name: "main", Package: "."}}
	return kwyte.Config{Dir: dir, Log: log.New(t.Output(), "", log.Lmicroseconds), Environments: []kwyte.Environment{
		browser.New(cfg), static.NewPage(static.PageConfig{File: "index.html"}),
	}}
}

// TestHot changes a program while it runs in a browser.
func TestHot(t *testing.T) {
	for name, cfg := range map[string]compiler.Config{"default": {}, "own compiler configuration": {Polyfills: "own/all.js", Tags: []string{"own"}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := browsertest.Module(t, "testdata/app", "example.com/app")
			if cfg.Tags != nil { // the program needs the tag
				if err := os.Rename(filepath.Join(dir, "text/text.go"), filepath.Join(dir, "text/other.go")); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(dir, "text/text.go"), "//go:build own\n\n"+read(t, filepath.Join(dir, "text/other.go")))
				write(t, filepath.Join(dir, "text/other.go"), "//go:build !own\n\npackage text\n")
			}
			s, err := kwyte.NewServer(config(t, dir, browser.Config{Refresh: "pkg.termer.net/esgo/example/ui.Refresh", Start: start, Compiler: cfg}))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error)
			go func() { done <- s.Run(ctx) }()
			browsertest.Run(t, dir, script, s)
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
}

// TestCompiler checks what the options of the compiler do to a build.
func TestCompiler(t *testing.T) {
	t.Parallel()
	dir := browsertest.Module(t, "testdata/app", "example.com/app")
	var order []string
	cfg := browser.Config{
		Compiler: compiler.Config{SourceMaps: true, Output: func(f *compiler.File) error { order = append(order, "a"); return nil }},
		Output:   func(f *compiler.File, styled []string) error { order = append(order, "b"); return nil },
	}
	m, err := kwyte.Build(t.Context(), config(t, dir, cfg), kwyte.BuildOptions{Out: "dist"})
	if err != nil {
		t.Fatal(err)
	}
	if text := read(t, filepath.Join(dir, "dist/_app", m.Entries["main"].File+".map")); !strings.Contains(text, "main.go") {
		t.Errorf("the source map is %.200s", text)
	}
	if got := strings.Join(order, ""); got == "" || strings.ReplaceAll(got, "ab", "") != "" {
		t.Errorf("called in the order %s", got)
	}
	for _, c := range []compiler.Config{{Dir: "x"}, {Development: true}, {Bundle: true}} {
		_, err := kwyte.Build(t.Context(), config(t, dir, browser.Config{Compiler: c}), kwyte.BuildOptions{Out: "dist"})
		if err == nil || !strings.Contains(err.Error(), "Config.Compiler cannot have") {
			t.Errorf("got %v", err)
		}
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
