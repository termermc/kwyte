package kwyte

import (
	"path/filepath"
	"strings"
)

// GoErrors returns the errors in what the go command wrote, with absolute paths. dir is where
// it ran, and err is its own error, in case it wrote nothing.
func GoErrors(dir, output string, err error) Errors {
	var errs Errors
	for line := range strings.Lines(output) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		if strings.HasPrefix(line, "\t") && len(errs) > 0 {
			errs[len(errs)-1] += "\n" + line
			continue
		}
		if i := strings.Index(line, ".go:"); i > 0 && !filepath.IsAbs(line) && !strings.Contains(line[:i], " ") {
			line = filepath.Join(dir, line[:i]) + line[i:]
		}
		errs = append(errs, line)
	}
	if errs == nil {
		return Errors{err.Error()}
	}
	return errs
}
