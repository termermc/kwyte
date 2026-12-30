package process

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"go/build"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"pkg.termer.net/kwyte"
)

// partsList knows which files a program is made of, so that others do not build it.
type partsList struct {
	patterns []string

	mu    sync.Mutex
	files map[string]bool // nil if they are not known
	dirs  map[string]bool // whether something in it or below is embedded, by directory
}

// list finds the files.
func (p *partsList) list(ctx context.Context, dir string) error {
	p.mu.Lock()
	p.files = nil
	p.mu.Unlock()
	cmd := exec.CommandContext(ctx, "go", append([]string{"list", "-e", "-deps", "-json=Dir,Standard,GoFiles,CgoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,EmbedFiles,EmbedPatterns"}, p.patterns...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return kwyte.GoErrors(dir, stderr.String(), err)
	}
	files, dirs := map[string]bool{}, map[string]bool{}
	for d := jsontext.NewDecoder(bytes.NewReader(out)); ; {
		var q struct {
			Dir                                                                                       string
			Standard                                                                                  bool
			GoFiles, CgoFiles, CFiles, CXXFiles, HFiles, SFiles, SysoFiles, EmbedFiles, EmbedPatterns []string
		}
		if err := json.UnmarshalDecode(d, &q); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		if q.Standard {
			continue
		}
		dirs[q.Dir] = len(q.EmbedPatterns) > 0
		for _, list := range [][]string{q.GoFiles, q.CgoFiles, q.CFiles, q.CXXFiles, q.HFiles, q.SFiles, q.SysoFiles, q.EmbedFiles} {
			for _, name := range list {
				files[filepath.Join(q.Dir, name)] = true
			}
		}
	}
	p.mu.Lock()
	p.files, p.dirs = files, dirs
	p.mu.Unlock()
	return nil
}

// mayUse is a fast version of uses for a file that may not be known yet.
func (p *partsList) mayUse(f kwyte.File) bool {
	if strings.HasSuffix(f.Path, ".go") {
		return true
	}
	return p.uses(f)
}

// uses reports whether a file is a part of the program, or may be one now.
func (p *partsList) uses(f kwyte.File) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.files == nil || p.files[f.Path] {
		return true
	}
	switch filepath.Ext(f.Path) {
	case ".mod", ".sum", ".work":
		return true
	case ".go":
		dir := filepath.Dir(f.Path)
		if _, ok := p.dirs[dir]; !ok || f.Removed {
			return false // an import must change first
		}
		ok, err := build.Default.MatchFile(dir, filepath.Base(f.Path))
		return ok || err != nil
	}
	for dir := filepath.Dir(f.Path); ; dir = filepath.Dir(dir) {
		if p.dirs[dir] {
			return true // a new file that is embedded
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}
