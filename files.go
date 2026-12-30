package kwyte

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// writeFile only writes files that change, so that nothing that watches them reacts.
func writeFile(name string, data []byte) error {
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o644)
}

func cutPath(name string) (first, rest string, ok bool) { return strings.Cut(name, "/") }

// HashedName returns the name of a file with a hash of its content before the extension.
func HashedName(name string, data []byte) string {
	sum := sha256.Sum256(data)
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext) + "-" + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:5])) + ext
}

// ShortHash returns something short that identifies a string, for names of files.
func ShortHash(s string) string {
	h := fnv.New32a()
	h.Write([]byte(s))
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}
