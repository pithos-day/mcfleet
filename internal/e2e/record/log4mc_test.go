package record

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

// 組み込みの paper だけで、log4mc の取得から記録まで動く。
func TestPaperPresetRecords(t *testing.T) {
	f := testutil.NewFleet(t)
	if result := f.Run("create", "a", "--preset", "paper", "--count", "2"); result.Code != 0 || strings.Count(result.Stderr, "log4mc 0.3.0 を取得") != 1 {
		t.Fatalf("作成の結果が正しくない: %+v", result)
	}
	f.Must("start", "a-1")
	if info := f.Must("info", "a-1"); !strings.Contains(info, "記録中") {
		t.Errorf("記録が始まっていない:\n%s", info)
	}
	f.Must("stop", "a-1")

	// 外すと jar を消し、戻すと入れ直す。取得済みなら、配布サイトにはつながない
	jar := filepath.Join(e2e.Load(t, "a-1").DataDir(), "plugins", "log4mc.jar")
	f.WriteFile(filepath.Join(sys.ConfigDir(), "presets", "server", "off.toml"), "extends = \"paper\"\nlog4mc = false\n")
	f.Must("preset", "apply", "a-1", "off", "--yes")
	if sys.Exists(jar) {
		t.Error("外した log4mc の jar が残っている")
	}
	f.ServeLog4mc([]byte("壊れた"))
	f.Must("preset", "apply", "a-1", "paper", "--yes")
	if e2e.ReadFile(t, jar) != string(testutil.FakeLog4mc()) {
		t.Error("log4mc の jar が正しくない")
	}
}

func TestLog4mcIsVerified(t *testing.T) {
	f := testutil.NewFleet(t)
	altered := bytes.ReplaceAll(testutil.FakeLog4mc(), []byte("name: log4mc"), []byte("name: evil!!"))
	f.ServeLog4mc(altered)
	f.Fails("SHA-256 が違います", "create", "a", "--preset", "paper")
	f.ServeLog4mc(append(testutil.FakeLog4mc(), 0))
	f.Fails("大きさが違います", "create", "a", "--preset", "paper")
	if names, err := server.Names(); err != nil || len(names) != 0 {
		t.Errorf("作りかけのサーバーが残っている: %v, %v", names, err)
	}
	dir := filepath.Join(sys.PluginsDir(), "log4mc", "0.3.0")
	if names := e2e.EntryNames(t, dir); len(names) != 0 {
		t.Errorf("確かめられなかった jar が残っている: %v", names)
	}

	// 取得した後に中身が変わっていたら、使わずに取り直す
	f.ServeLog4mc(nil)
	f.Must("create", "a", "--preset", "paper")
	if err := os.WriteFile(filepath.Join(dir, "log4mc.jar"), altered, 0o644); err != nil {
		t.Fatal(err)
	}
	f.Must("create", "b", "--preset", "paper")
	if e2e.ReadFile(t, filepath.Join(e2e.Load(t, "b").DataDir(), "plugins", "log4mc.jar")) != string(testutil.FakeLog4mc()) {
		t.Error("中身の変わった jar を使った")
	}
	f.Fails("latest は指定できません", "create", "c", "--preset", "paper", "--set", "log4mc=latest")
}
