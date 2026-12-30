package kwyte

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"pkg.termer.net/kwyte/assets"
)

// BuildOptions says what Build writes.
type BuildOptions struct {
	// Out is the directory for the output, relative to Config.Dir. The default is dist.
	// Files in it that are not from an earlier build stay.
	Out string
	// Manifest is the name of the manifest, relative to Out. It has the names of Go packages,
	// so a server for static files should not have it. The default is manifest.json, and "-"
	// is for none.
	Manifest string
	// Development is for output that is easy to read, and that checks more.
	Development bool
}

// Build writes the files of all environments, and returns what they are. If there is an
// error, the files of an earlier build stay.
func Build(ctx context.Context, cfg Config, o BuildOptions) (*assets.Manifest, error) {
	cfg.Environments = slices.Clone(cfg.Environments)
	if err := cfg.check(); err != nil {
		return nil, err
	}
	out := &Output{cfg: &cfg, options: o, files: map[string][]byte{}, manifest: &assets.Manifest{Path: cfg.Path, Development: o.Development}}
	if o.Out == "" {
		o.Out = "dist"
	}
	if out.dir = o.Out; !filepath.IsAbs(o.Out) {
		out.dir = filepath.Join(cfg.Dir, o.Out)
	}
	// Each output has its own directory, so that builds can run at the same time.
	cfg.Work += "/build-" + ShortHash(out.dir)
	for _, e := range cfg.Environments {
		if s, ok := e.(Starter); ok {
			if err := s.Start(ctx, &Host{cfg: &cfg, name: e.Name()}); err != nil {
				return nil, fmt.Errorf("%s: %w", e.Name(), err)
			}
		}
	}
	for _, e := range cfg.Environments {
		if b, ok := e.(Builder); ok {
			if err := b.Build(ctx, out); err != nil {
				return nil, fmt.Errorf("%s: %w", e.Name(), err)
			}
		}
	}
	if err := out.Flush(); err != nil {
		return nil, err
	}
	// It is only kept if there are errors, since they can refer to it.
	return out.manifest, os.RemoveAll(filepath.Join(cfg.Dir, filepath.FromSlash(cfg.Work)))
}

// Output is what a build writes. Files are only on the disk after Flush.
type Output struct {
	cfg      *Config
	options  BuildOptions
	dir      string
	manifest *assets.Manifest
	files    map[string][]byte // relative to dir
}

// Dir returns the absolute path of the directory for the output.
func (o *Output) Dir() string { return o.dir }

// Development reports whether BuildOptions.Development is set.
func (o *Output) Development() bool { return o.options.Development }

// Manifest returns the manifest, to which an environment adds its files.
func (o *Output) Manifest() *assets.Manifest { return o.manifest }

// WriteRoot adds a file with a path relative to the root of the site, such as index.html.
func (o *Output) WriteRoot(name string, data []byte) error {
	name = path.Clean(filepath.ToSlash(name))
	if !filepath.IsLocal(name) {
		return fmt.Errorf("kwyte: %s is not in the output", name)
	}
	if _, ok := o.files[name]; ok {
		return fmt.Errorf("kwyte: there are two files with the name %s", name)
	}
	o.files[name] = data
	return nil
}

// Write adds a file with a path relative to Config.Path. Browsers keep it forever, so its
// name must have a hash of what it depends on. See HashedName.
func (o *Output) Write(name string, data []byte) error {
	if old, ok := o.files[o.path(name)]; ok && string(old) == string(data) {
		return nil // for example, of two programs
	}
	return o.WriteRoot(o.path(name), data)
}

func (o *Output) path(name string) string {
	return path.Join(strings.Trim(o.cfg.Path, "/"), name)
}

// WriteFile adds a static file with a hash in its name, and adds it to the manifest.
func (o *Output) WriteFile(name string, data []byte) error {
	hashed := HashedName(name, data)
	if o.manifest.Files == nil {
		o.manifest.Files = map[string]string{}
	}
	if _, ok := o.manifest.Files[name]; ok {
		return fmt.Errorf("kwyte: there are two static files with the name %s", name)
	}
	o.manifest.Files[name] = hashed
	return o.Write(hashed, data)
}

var cssURL = regexp.MustCompile(`(?i)(url\(\s*["']?|@import\s+["'])([^"')\s]+)`)

// resolve returns the name of the static file that a URL in a style sheet is for, and what
// follows it, or "" if it is for something else. root is Config.Path.
func resolve(name, ref, root string) (file, end string) {
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		ref, end = ref[:i], ref[i:]
	}
	if ref == "" || strings.Contains(ref, ":") || strings.HasPrefix(ref, "//") {
		return "", ""
	}
	full := path.Join(path.Dir(root+name), ref)
	if strings.HasPrefix(ref, "/") {
		full = path.Clean(ref)
	}
	file, ok := strings.CutPrefix(full, root)
	if !ok {
		return "", ""
	}
	return file, end
}

// CSSURLs returns the names of the static files that a style sheet with a name mentions,
// whether or not they exist. root is Config.Path.
func CSSURLs(name string, text []byte, root string) []string {
	var out []string
	for _, m := range cssURL.FindAllSubmatch(text, -1) {
		if file, _ := resolve(name, string(m[2]), root); file != "" {
			out = append(out, file)
		}
	}
	return out
}

// RewriteCSS makes the URLs in a style sheet those of static files that were already added.
// name is the original name of the sheet, to which URLs are relative. Others stay.
func (o *Output) RewriteCSS(name string, text []byte) []byte {
	return cssURL.ReplaceAllFunc(text, func(b []byte) []byte {
		m := cssURL.FindSubmatch(b)
		file, end := resolve(name, string(m[2]), o.cfg.Path)
		if file = o.manifest.Files[file]; file == "" {
			return b
		}
		return []byte(string(m[1]) + o.cfg.Path + file + end)
	})
}

// Path returns Config.Path.
func (o *Output) Path() string { return o.cfg.Path }

// ownedFile lists the files of a build, so that the next one can remove them.
const ownedFile = ".build"

// Flush writes everything to the disk, and removes the files of an earlier build. An
// environment only calls it if it needs the files, such as for a program that embeds them.
func (o *Output) Flush() error {
	files := map[string][]byte{}
	for name, data := range o.files {
		files[name] = data
	}
	if o.options.Manifest != "-" {
		name := o.options.Manifest
		if name == "" {
			name = assets.ManifestFile
		}
		data, err := json.Marshal(o.manifest, json.Deterministic(true), jsontext.WithIndent("\t"))
		if err != nil {
			return err
		}
		files[name] = append(data, '\n')
	}
	old := map[string]bool{}
	list, err := os.ReadFile(filepath.Join(o.dir, ownedFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for name := range strings.Lines(string(list)) {
		if name = strings.TrimSpace(name); filepath.IsLocal(name) {
			old[name] = true
		}
	}
	var names []string
	for name := range files {
		names = append(names, name)
		if _, err := os.Stat(filepath.Join(o.dir, name)); err == nil && !old[name] {
			return fmt.Errorf("kwyte: %s is not from a build; use another directory, or remove it", filepath.Join(o.dir, name))
		}
	}
	slices.Sort(names)
	// Both the old and the new ones, in case this does not finish.
	all := slices.Clone(names)
	for name := range old {
		if _, ok := files[name]; !ok {
			all = append(all, name)
		}
	}
	if err := writeFile(filepath.Join(o.dir, ownedFile), []byte(strings.Join(all, "\n")+"\n")); err != nil {
		return err
	}
	for _, name := range names {
		if err := writeFile(filepath.Join(o.dir, filepath.FromSlash(name)), files[name]); err != nil {
			return err
		}
	}
	for name := range old {
		if _, ok := files[name]; ok {
			continue
		}
		path := filepath.Join(o.dir, filepath.FromSlash(name))
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for dir := filepath.Dir(path); dir != o.dir && os.Remove(dir) == nil; { // only if it is empty
			dir = filepath.Dir(dir)
		}
	}
	return writeFile(filepath.Join(o.dir, ownedFile), []byte(strings.Join(names, "\n")+"\n"))
}
