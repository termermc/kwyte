package command_test

import (
	"context"
	_ "embed"
	"log"
	"strings"
	"testing"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/browser"
	"pkg.termer.net/kwyte/command"
	"pkg.termer.net/kwyte/internal/browsertest"
	"pkg.termer.net/kwyte/process"
	"pkg.termer.net/kwyte/styles"
)

//go:embed command_test.js
var script string

func config(t *testing.T, dir string) kwyte.Config {
	return kwyte.Config{Dir: dir, Log: log.New(t.Output(), "", log.Lmicroseconds), Environments: []kwyte.Environment{
		styles.New(styles.Config{}),
		command.New(command.Config{Name: "node", Command: []string{"node", "build.js", "{out}", "{mode}"}, Dir: "node", Watch: []string{"node"}, Entries: map[string]string{"node": "main.js"}}),
		browser.New(browser.Config{Name: "client", Entries: []browser.Entry{{Name: "client", Package: "./client"}}, Refresh: "example.com/app/view.Refresh"}),
		browser.New(browser.Config{Name: "frame", Entries: []browser.Entry{{Name: "frame", Package: "./frame"}}}),
		process.New(process.Config{App: "./server"}),
	}}
}

// TestTogether changes a server, two programs for the browser, and files of another
// program, on one page.
func TestTogether(t *testing.T) {
	dir := browsertest.Module(t, "testdata/app", "example.com/app")
	s, err := kwyte.NewServer(config(t, dir))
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
}

func TestBuild(t *testing.T) {
	dir := browsertest.Module(t, "testdata/app", "example.com/app")
	m, err := kwyte.Build(t.Context(), config(t, dir), kwyte.BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	node := m.Entries["node"].File
	if !strings.HasPrefix(node, "node-") || strings.TrimSuffix(m.Files["data.txt"], "data.txt") != strings.TrimSuffix(node, "main.js") {
		t.Errorf("got %+v", m)
	}
	if a, b := m.Entries["client"].File, m.Entries["frame"].File; a == b || !strings.HasPrefix(a, "main-") || !strings.HasPrefix(b, "main-") {
		t.Errorf("got %s and %s", a, b)
	}
	if got := m.Entries["client"].Styles; len(got) != 1 || got[0] != "example.com/app/shared" {
		t.Errorf("got %q", got)
	}
}
