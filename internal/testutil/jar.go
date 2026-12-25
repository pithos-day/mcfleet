package testutil

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pithos-day/mcfleet/internal/log4mc"
)

func jarBytes(files map[string]string) []byte {
	var buffer bytes.Buffer // 書き込みは失敗しない
	archive := zip.NewWriter(&buffer)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file, _ := archive.Create(name)
		file.Write([]byte(files[name]))
	}
	archive.Close()
	return buffer.Bytes()
}

// WriteJar は、files を中身とする jar を作る。
func WriteJar(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, jarBytes(files), 0o644); err != nil {
		t.Fatal(err)
	}
}

// FakeLog4mc は、代役の配布サイトが配る log4mc の jar。いつも同じ中身になる。
func FakeLog4mc() []byte { return jarBytes(map[string]string{"plugin.yml": "name: log4mc"}) }

// useFakeLog4mc は、代役の jar を正しい中身とみなし、代役の配布サイトから取得するようにする。
func useFakeLog4mc() {
	jar := FakeLog4mc()
	sum := sha256.Sum256(jar)
	log4mc.Releases = map[string]log4mc.Release{"0.1.0": {Size: int64(len(jar)), SHA256: hex.EncodeToString(sum[:])}}
	log4mc.BaseURL = os.Getenv(envLog4mc)
}
