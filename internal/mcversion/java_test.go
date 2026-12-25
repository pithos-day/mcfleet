package mcversion

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/config"
)

func TestSelectJava(t *testing.T) {
	root := t.TempDir()
	t.Setenv("JAVA_HOME", "")
	t.Setenv("PATH", "")
	for _, version := range []string{"26.0.1", "21.0.8", "25.0.1", "25.0.10", "1.8.0_402"} {
		home := filepath.Join(root, "jdk-"+version)
		os.MkdirAll(filepath.Join(home, "bin"), 0o755)
		os.WriteFile(filepath.Join(home, "bin", "java"), nil, 0o755)
		os.WriteFile(filepath.Join(home, "release"), []byte("JAVA_VERSION=\""+version+"\"\n"), 0o644)
	}
	cfg := config.Config{Java: config.Java{Search: []string{root}}}
	for major, want := range map[int]string{8: "1.8.0_402", 22: "25.0.10", 26: "26.0.1"} {
		if java, err := SelectJava(cfg, major); err != nil || java.Version != want {
			t.Errorf("Java %d 以上 = %q, %v、期待は %q", major, java.Version, err, want)
		}
	}
	_, err := SelectJava(cfg, 99)
	if err == nil || !strings.Contains(err.Error(), "Java 99 以上") || !strings.Contains(err.Error(), root) {
		t.Errorf("必要な版と探した場所を示していない: %v", err)
	}
}

func TestVersionNumbers(t *testing.T) {
	if got := versionNumbers("1.8.0_402"); !slices.Equal(got, []int{8, 0, 402}) {
		t.Errorf("versionNumbers = %v", got)
	}
}
