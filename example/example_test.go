// Package example tests the examples, in Chrome.
package example

import (
	"context"
	_ "embed"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/browser"
	"pkg.termer.net/kwyte/internal/browsertest"
	"pkg.termer.net/kwyte/interpret"
	"pkg.termer.net/kwyte/process"
	"pkg.termer.net/kwyte/static"
	"pkg.termer.net/kwyte/styles"
)

// serve runs a development server until the test ends.
func serve(t *testing.T, cfg kwyte.Config) *kwyte.Server {
	t.Helper()
	cfg.Log = log.New(t.Output(), "", log.Lmicroseconds)
	s, err := kwyte.NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Run(ctx); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

//go:embed notes_test.js
var notesJS string

// TestNotes changes a server without a framework, in each way in which one can run.
func TestNotes(t *testing.T) {
	for name, cfg := range map[string]process.Config{
		"main":      {Main: "."},
		"app":       {App: "./app"},
		"interpret": {App: "./app", Runner: interpret.New(interpret.Config{})},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := browsertest.Module(t, "notes", "pkg.termer.net/kwyte/example/notes")
			s := serve(t, kwyte.Config{Dir: dir, Environments: []kwyte.Environment{
				static.New(static.Config{Dir: "public"}), styles.New(styles.Config{}), process.New(cfg),
			}})
			browsertest.Run(t, dir, "const mode = "+strconv.Quote(name)+"\n"+notesJS, http.Handler(s))
		})
	}
}

// TestNotesBuild builds the notes with their tool, and runs the result alone.
func TestNotesBuild(t *testing.T) {
	t.Parallel()
	dir := browsertest.Module(t, "notes", "pkg.termer.net/kwyte/example/notes")
	cmd := exec.Command("go", "run", "./tool", "build", "-out", "app/dist")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"public", "app/dist/_app"} { // the program has everything
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	server := exec.Command(filepath.Join(dir, "app/dist/notes"))
	server.Env = append(os.Environ(), "PORT="+addr[strings.LastIndex(addr, ":")+1:])
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { server.Process.Kill(); server.Wait() }()
	get := func(path string) (string, http.Header) {
		t.Helper()
		for range 500 {
			if res, err := http.Get("http://" + addr + path); err == nil {
				defer res.Body.Close()
				body, _ := io.ReadAll(res.Body)
				if res.StatusCode != 200 {
					t.Errorf("%s: %s", path, res.Status)
				}
				return string(body), res.Header
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the server does not start")
		return "", nil
	}
	page, header := get("/")
	if strings.Contains(page, "kwyte") || header.Get("Server-Timing") != "" {
		t.Errorf("the page has something for development:\n%s", page)
	}
	urls := regexp.MustCompile(`(?:href|src)="([^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(urls) != 4 {
		t.Fatalf("got %q", urls)
	}
	text := ""
	for _, u := range urls {
		body, header := get(u[1])
		if !strings.Contains(header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s is not cached", u[1])
		}
		text += body
	}
	for _, want := range []string{"border-left: 3px", "fill=\"teal\"", `url("/_app/paper-`} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s", want)
		}
	}
	if _, header := get("/_app/logo.svg"); header.Get("Cache-Control") != "no-cache" || header.Get("Etag") == "" {
		t.Errorf("a file with its original name has the headers %v", header)
	}
}

//go:embed tasks_test.js
var tasksJS string

// tasks is what the tool of the example has.
func tasks(dir string) kwyte.Config {
	return kwyte.Config{Dir: dir, Environments: []kwyte.Environment{
		static.New(static.Config{Dir: "public"}),
		styles.New(styles.Config{Packages: []string{"./app"}}),
		browser.New(browser.Config{Entries: []browser.Entry{{Name: "main", Package: "."}}, Refresh: "example.com/app/ui.Refresh"}),
		static.NewPage(static.PageConfig{File: "index.html"}),
	}}
}

// TestTasks changes an app that only runs in the browser.
func TestTasks(t *testing.T) {
	t.Parallel()
	dir := browsertest.Module(t, "tasks", "pkg.termer.net/kwyte/example/tasks")
	browsertest.Run(t, dir, "const production = false\n"+tasksJS, serve(t, tasks(dir)))
}

// TestTasksBuild serves the output of a build as files.
func TestTasksBuild(t *testing.T) {
	t.Parallel()
	dir := browsertest.Module(t, "tasks", "pkg.termer.net/kwyte/example/tasks")
	for _, development := range []bool{false, true} {
		if _, err := kwyte.Build(t.Context(), tasks(dir), kwyte.BuildOptions{Development: development}); err != nil {
			t.Fatal(err)
		}
		browsertest.Run(t, dir, "const production = true\n"+tasksJS, http.FileServer(http.Dir(filepath.Join(dir, "dist"))))
	}
}
