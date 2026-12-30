package kwyte

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// watcher finds changes to the source code of a Go program: Go files, files that they
// embed, and go.mod files, in all modules that are not from the module cache. It also
// watches other paths.
type watcher struct {
	dir   string
	roots []string
	dirs  map[string]*watchedDir
	files map[string]*watchedFile

	mu    sync.Mutex
	extra []string
}

type watchedDir struct {
	modified time.Time
	files    []string // paths
	dirs     []string
}

type watchedFile struct {
	modified time.Time
	size     int64
	embeds   []string // patterns
}

var embedLine = regexp.MustCompile(`(?m)^[ \t]*//go:embed[ \t]+(.*)$`)

func newWatcher(dir string) *watcher {
	return &watcher{dir: dir, dirs: map[string]*watchedDir{}, files: map[string]*watchedFile{}}
}

// add adds a file or directory.
func (w *watcher) add(path string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Contains(w.extra, path) {
		w.extra = append(w.extra, path)
	}
}

// findRoots finds the directories of the modules.
func (w *watcher) findRoots() {
	cmd := exec.Command("go", "list", "-m", "-json=Main,Dir,Replace", "all")
	cmd.Dir = w.dir
	out, _ := cmd.Output() // it has what it found, even if there are errors
	w.roots = nil
	for d := jsontext.NewDecoder(strings.NewReader(string(out))); ; {
		var m struct {
			Main    bool
			Dir     string
			Replace *struct{ Version string }
		}
		if json.UnmarshalDecode(d, &m) != nil {
			break
		}
		if m.Dir != "" && (m.Main || m.Replace != nil && m.Replace.Version == "") {
			w.roots = append(w.roots, m.Dir)
		}
	}
	if len(w.roots) == 0 {
		w.roots = []string{w.dir}
	}
	cmd = exec.Command("go", "env", "GOWORK")
	cmd.Dir = w.dir
	if out, err := cmd.Output(); err == nil {
		if name := strings.TrimSpace(string(out)); filepath.IsAbs(name) {
			w.roots = append(w.roots, name)
		}
	}
}

// scan returns the files that changed since the last time, sorted by path.
func (w *watcher) scan() []File {
	if w.roots == nil {
		w.findRoots()
	}
	var changed []File
	dirs, files := map[string]*watchedDir{}, map[string]*watchedFile{}
	modules := false
	check := func(name string, info fs.FileInfo) {
		if files[name] != nil {
			return
		}
		old := w.files[name]
		if old != nil && old.size == info.Size() && old.modified.Equal(info.ModTime()) {
			files[name] = old
			return
		}
		f := &watchedFile{modified: info.ModTime(), size: info.Size()}
		out := File{Path: name}
		switch filepath.Ext(name) {
		case ".mod", ".sum", ".work":
			modules = modules || old != nil
		case ".go":
			data, err := os.ReadFile(name)
			if err != nil {
				return // it was removed
			}
			out.Text = data
			for _, m := range embedLine.FindAllSubmatch(data, -1) {
				f.embeds = append(f.embeds, strings.Fields(string(m[1]))...)
			}
		}
		files[name] = f
		changed = append(changed, out)
	}
	checkPath := func(name string) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			check(name, info)
		}
	}
	var visit func(dir string, root bool)
	visit = func(dir string, root bool) {
		info, err := os.Stat(dir)
		if err != nil || dirs[dir] != nil {
			return
		}
		if !info.IsDir() { // go.work
			check(dir, info)
			return
		}
		d := w.dirs[dir]
		// Another change could follow so soon that the time is the same.
		if d == nil || !d.modified.Equal(info.ModTime()) || time.Since(d.modified) < 2*time.Second {
			d = &watchedDir{modified: info.ModTime()}
			list, _ := os.ReadDir(dir)
			for _, e := range list {
				name := e.Name()
				path := filepath.Join(dir, name)
				switch {
				case strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_"):
				case e.IsDir():
					if name != "node_modules" && name != "testdata" && name != "vendor" {
						d.dirs = append(d.dirs, path)
					}
				case name == "go.mod" && !root:
					dirs[dir] = &watchedDir{} // another module, which is a root if it is used
					return
				case strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"), name == "go.mod", name == "go.sum":
					d.files = append(d.files, path)
				}
			}
		}
		dirs[dir] = d
		for _, name := range d.files {
			checkPath(name)
		}
		for _, name := range d.dirs {
			visit(name, slices.Contains(w.roots, name))
		}
	}
	for _, root := range w.roots {
		visit(root, true)
	}
	everything := func(path string) {
		filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				checkPath(name)
			}
			return nil
		})
	}
	for name, f := range files {
		for _, pattern := range f.embeds {
			pattern = strings.TrimPrefix(strings.Trim(pattern, "\"`"), "all:")
			names, _ := filepath.Glob(filepath.Join(filepath.Dir(name), filepath.FromSlash(pattern)))
			for _, name := range names {
				everything(name)
			}
		}
	}
	w.mu.Lock()
	extra := slices.Clone(w.extra)
	w.mu.Unlock()
	for _, path := range extra {
		everything(path)
	}
	for name := range w.files {
		if files[name] == nil {
			changed = append(changed, File{Path: name, Removed: true})
		}
	}
	w.dirs, w.files = dirs, files
	if modules {
		w.findRoots()
	}
	slices.SortFunc(changed, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return changed
}
