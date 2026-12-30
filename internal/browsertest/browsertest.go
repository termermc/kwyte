// Package browsertest runs scripts on an app in Chrome.
package browsertest

import (
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

//go:embed driver.js
var driver string

// Module copies a directory of this repository to a module of its own, so that a test can
// change it. path is the import path of the directory, which becomes example.com/app.
func Module(t testing.TB, src, path string) string {
	t.Helper()
	repo, err := filepath.Abs(src)
	for err == nil {
		if data, e := os.ReadFile(filepath.Join(repo, "go.mod")); e == nil && strings.HasPrefix(string(data), "module pkg.termer.net/kwyte\n") {
			break
		}
		if repo == filepath.Dir(repo) {
			t.Fatal("no module")
		}
		repo = filepath.Dir(repo)
	}
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	err = filepath.WalkDir(src, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".kwyte") {
			return filepath.SkipDir
		}
		if d.IsDir() && filepath.Base(filepath.Dir(name)) == "dist" {
			return filepath.SkipDir
		}
		if d.IsDir() || strings.HasSuffix(name, "_test.go") || filepath.Base(filepath.Dir(name)) == "dist" && d.Name() != ".gitignore" {
			return nil
		}
		rel, err := filepath.Rel(src, name)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		write(t, filepath.Join(dir, rel), strings.ReplaceAll(string(data), path, "example.com/app"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(mod), "module pkg.termer.net/kwyte\n", "module example.com/app\n", 1)
	text = strings.ReplaceAll(text, "=> ../", "=> "+filepath.Dir(repo)+"/")
	write(t, filepath.Join(dir, "go.mod"), text+"\nrequire pkg.termer.net/kwyte v0.0.0\nreplace pkg.termer.net/kwyte => "+repo+"\n")
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.sum"), string(sum))
	return dir
}

func write(t testing.TB, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Run runs a script that checks a site, whose code is in dir. The script can use what
// driver.js has.
func Run(t *testing.T, dir, script string, site http.Handler) {
	t.Helper()
	chrome := ""
	for _, name := range []string{"google-chrome-stable", "google-chrome", "chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome is not installed")
	}
	reports := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/@test":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<!doctype html><body><script type=module>%s\nrun(async () => {\n%s\n})</script>", driver, script)
		case "/@report":
			text, _ := io.ReadAll(r.Body)
			reports <- string(text)
		case "/@edit":
			if err := edit(dir, r.Body); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		default:
			site.ServeHTTP(w, r)
		}
	}))
	defer server.CloseClientConnections()
	cmd := exec.Command(chrome, "--headless=new", "--enable-logging=stderr", "--disable-gpu", "--no-first-run", "--disable-popup-blocking", "--disable-background-timer-throttling", "--user-data-dir="+t.TempDir(), server.URL+"/@test")
	var console strings.Builder
	cmd.Stderr = &console
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		time.Sleep(200 * time.Millisecond) // its other processes still write to the directory
		if t.Failed() {                    // the script does not see errors from before a page finished loading
			for line := range strings.Lines(console.String()) {
				if strings.Contains(line, "CONSOLE") && strings.Contains(line, "Uncaught") {
					t.Log(strings.TrimSpace(line))
				}
			}
		}
	}()
	select {
	case text := <-reports:
		count := strings.Count("\n"+text, "\nok ")
		if i := strings.Index(text, "FAIL"); i >= 0 {
			t.Errorf("after %d checks: %s", count, text[i:])
		} else {
			t.Logf("%d checks passed", count)
		}
	case <-time.After(60 * time.Second):
		t.Error("Chrome did not report anything")
	}
}

func edit(dir string, body io.Reader) error {
	var edits [][3]string // name, old text, and new text
	if err := json.UnmarshalRead(body, &edits); err != nil {
		return err
	}
	texts := map[string]string{}
	for _, e := range edits {
		if _, ok := texts[e[0]]; !ok {
			data, err := os.ReadFile(filepath.Join(dir, e[0]))
			if err != nil && e[1] != "" {
				return err
			}
			texts[e[0]] = string(data)
		}
		if !strings.Contains(texts[e[0]], e[1]) {
			return fmt.Errorf("no %s in %s", e[1], e[0])
		}
		texts[e[0]] = strings.Replace(texts[e[0]], e[1], e[2], 1)
	}
	for name, text := range texts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}
