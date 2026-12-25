package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestUpdateProperties(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.properties")
	if err := os.WriteFile(path, []byte("#comment\na=1\nb=x\\:y\nc=3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updateProperties(path, map[string]string{"a": "2", "d": "C:\\x\n", "e": "😀"}, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	const want = "#comment\nb=x\\:y\na=2\nd=C:\\\\x\\n\ne=\\ud83d\\ude00\n"
	if string(got) != want {
		t.Errorf("得られた内容:\n%s期待:\n%s", got, want)
	}
}

func TestWorldInUse(t *testing.T) {
	world := t.TempDir()
	check := func(want bool) {
		t.Helper()
		if got, err := WorldInUse(world); got != want || err != nil {
			t.Errorf("WorldInUse = %v, %v、期待は %v", got, err, want)
		}
	}
	check(false)
	file, err := os.Create(filepath.Join(world, sessionLock))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	check(false)
	lock := syscall.Flock_t{Type: syscall.F_WRLCK}
	if err := syscall.FcntlFlock(file.Fd(), syscall.F_SETLK, &lock); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestCopyTree(t *testing.T) {
	source, target := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	os.MkdirAll(filepath.Join(source, "sub"), 0o755)
	for _, name := range []string{"a", "skip", "sub/skip"} {
		os.WriteFile(filepath.Join(source, name), []byte(name), 0o600)
	}
	size, err := CopyTree(t.Context(), source, target, "skip")
	if err != nil || size == 0 {
		t.Fatalf("CopyTree = %d, %v", size, err)
	}
	if _, err := os.Stat(filepath.Join(target, "skip")); err == nil {
		t.Error("除くはずのファイルをコピーした")
	}
	if data, _ := os.ReadFile(filepath.Join(target, "sub/skip")); string(data) != "sub/skip" {
		t.Error("最上位以外の同じ名前のファイルまで除いた")
	}
	if _, err := CopyTree(t.Context(), source, target); err == nil {
		t.Error("既にあるフォルダへのコピーが成功した")
	}
}
