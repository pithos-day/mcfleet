package paper

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
	"github.com/pithos-day/mcfleet/presets"
)

func writePreset(f *testutil.Fleet, name, text string) {
	f.WriteFile(filepath.Join(preset.UserDir(preset.KindServer), name+".toml"), text)
}

func target(t *testing.T, name string) string {
	t.Helper()
	settings, err := e2e.Load(t, name).Settings()
	if err != nil {
		t.Fatal(err)
	}
	return settings.Target().ID()
}

func TestPaperLifecycle(t *testing.T) {
	f := testutil.NewFleet(t)
	if result := f.Run("create", "p", "--preset", "paper"); result.Code != 0 || !strings.Contains(result.Stderr, "BETA") {
		t.Fatalf("作成の結果が正しくない: %+v", result)
	}
	f.Must("create", "old", "--set", "loader=paper", "--set", "version=26.4.1", "--set", "build=89")
	f.Must("create", "v")
	// リリース候補ではなく、最新の正式版の、最新のビルドに固定する
	if p, old, v := target(t, "p"), target(t, "old"), target(t, "v"); p != "paper-26.4.1-90" || old != "paper-26.4.1-89" || v != "26.4.1" {
		t.Errorf("使う本体 = %q, %q, %q", p, old, v)
	}
	f.Must("start", "--all")
	for _, name := range []string{"p", "old", "v"} {
		e2e.WantState(t, name, fleet.StateRunning)
	}
	if logs := f.Must("logs", "p"); strings.Contains(logs, "\x1b") || !strings.Contains(logs, " INFO]: Done") {
		t.Errorf("色の制御文字が残っている: %q", logs)
	}
	if list := f.Must("list"); !strings.Contains(list, "26.4.1 paper-90") {
		t.Errorf("一覧にビルドがない:\n%s", list)
	}
	f.Must("backup", "create", "p")
	f.Must("clone", "p", "copy")
	f.Must("stop", "--all")
	if run := e2e.LatestRun(t, "p"); run.EndReason != server.EndStopped || run.Loader != "paper" || run.Build != 90 {
		t.Errorf("起動回の記録が正しくない: %+v", run)
	}
	f.Must("backup", "restore", "p", "--yes")
	if copied := target(t, "copy"); copied != "paper-26.4.1-90" {
		t.Errorf("複製先の本体 = %q", copied)
	}
	// ライブラリはビルドごとに分かれる
	for _, path := range []string{"jars/paper-26.4.1-90/bundler", "jars/paper-26.4.1-89/bundler", "bundler"} {
		if log := e2e.ReadFile(t, filepath.Join(sys.DataDir(), path, "extracted.log")); log != "x" {
			t.Errorf("%s に %d 回展開した", path, len(log))
		}
	}
	f.Fails("使用中", "version", "remove", "paper-26.4.1-89", "--yes")
	f.Must("remove", "old", "--yes")
	f.Must("version", "remove", "paper-26.4.1-89", "--yes")
	f.Must("start", "p")
	f.Run("exec", "p", "--", "crash")
	e2e.Eventually(t, "crashed", func() bool { return e2e.State(t, "p") == fleet.StateCrashed })
}

func TestPaperErrors(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Fails(`版 "99.9" は Paper にありません`, "create", "x", "--set", "loader=paper", "--set", "version=99.9")
	f.Fails("配布されていません", "create", "x", "--set", "loader=paper", "--set", "version=26.4.1", "--set", "build=1")
	f.Fails(`loader が "paper" のときだけ`, "create", "x", "--set", "build=90")
	f.Fails(`"vanilla" / "paper"`, "create", "x", "--set", "loader=fabric")
}

func TestPluginsAndFiles(t *testing.T) {
	f := testutil.NewFleet(t)
	first, second := filepath.Join(f.Root, "dev", "first.jar"), filepath.Join(f.Root, "dev", "second.jar")
	testutil.WriteJar(t, first, map[string]string{"plugin.yml": "name: First"})
	testutil.WriteJar(t, second, map[string]string{"paper-plugin.yml": "name: Second"})
	f.WriteFile(filepath.Join(f.Root, "conf", "a.yml"), "a: 1")
	const base = "loader = \"paper\"\n"
	files := "[files]\n\"plugins/First\" = \"" + filepath.Join(f.Root, "conf") + "\"\n"
	writePreset(f, "p", base+"plugins = [\""+first+"\", \""+second+"\"]\n"+files)
	f.Must("create", "a", "--preset", "p")
	f.Must("start", "a")
	if reply := f.Must("exec", "a", "--", "plugins"); reply != "plugins/first.jar,plugins/second.jar\n" {
		t.Errorf("プラグイン = %q", reply)
	}
	data := e2e.Load(t, "a").DataDir()
	config := filepath.Join(data, "plugins", "First", "a.yml")
	if text := e2e.ReadFile(t, config); text != "a: 1" {
		t.Errorf("設定ファイル = %q", text)
	}
	f.Must("stop", "a")

	// 開発中の jar を作り直したら、apply だけで入れ直せる。自分で置いた jar と、サーバーが作ったデータは残る
	testutil.WriteJar(t, first, map[string]string{"plugin.yml": "name: First\nversion: 2"})
	manual := filepath.Join(data, "plugins", "manual.jar")
	testutil.WriteJar(t, manual, map[string]string{"plugin.yml": "name: Manual"})
	f.WriteFile(filepath.Join(data, "plugins", "First", "data.db"), "db")
	writePreset(f, "p", base+"build = 89\nplugins = [\""+first+"\"]\n"+files)
	f.Must("preset", "apply", "a", "--yes")
	if e2e.ReadFile(t, filepath.Join(data, "plugins", "first.jar")) != e2e.ReadFile(t, first) {
		t.Error("作り直した jar が入っていない")
	}
	if names := strings.Join(e2e.EntryNames(t, filepath.Join(data, "plugins")), ","); names != "First,first.jar,manual.jar" {
		t.Errorf("plugins の中身 = %s", names)
	}
	if names := strings.Join(e2e.EntryNames(t, filepath.Join(data, "plugins", "First")), ","); names != "a.yml,data.db" {
		t.Errorf("プラグインのフォルダの中身 = %s", names)
	}
	f.Must("start", "a") // 新しく必要になったビルドは、起動のときに取得する
	if got := target(t, "a"); got != "paper-26.4.1-89" {
		t.Errorf("適用した後の本体 = %q", got)
	}

	f.Fails("ファイルがありません", "create", "x", "--preset", "p", "--set", `plugins=["/nothing.jar"]`)
	bad := filepath.Join(f.Root, "bad.jar")
	testutil.WriteJar(t, bad, map[string]string{"x": ""})
	f.Fails("プラグインではありません", "create", "x", "--preset", "p", "--set", `plugins=["`+bad+`"]`)
	f.Fails("[properties] で指定", "create", "x", "--set", "files.server.properties=/x")
	f.Fails("相対パス", "create", "x", "--set", "files.../x=/x")
}

func TestBuiltinFiles(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--preset", "paper-vanilla", "--set", "log4mc=false")
	data := e2e.Load(t, "a").DataDir()
	for _, name := range []string{"paper-global.yml", "paper-world-defaults.yml"} {
		want, builtin, err := presets.File("builtin:paper-vanilla/" + name)
		if !builtin || err != nil {
			t.Fatal(builtin, err)
		}
		path := filepath.Join(data, "config", name)
		if e2e.ReadFile(t, path) != string(want) {
			t.Errorf("%s の中身が違う", name)
		}
		f.WriteFile(path, "changed: true")
		f.Must("preset", "apply", "a", "--yes")
		if e2e.ReadFile(t, path) != string(want) {
			t.Errorf("%s が apply で元に戻らない", name)
		}
	}
	if text := e2e.ReadFile(t, filepath.Join(data, "server.properties")); !strings.Contains(text, "pause-when-empty-seconds=60") {
		t.Errorf("server.properties = %q", text)
	}
}

func TestLoaderCannotChange(t *testing.T) {
	f := testutil.NewFleet(t)
	writePreset(f, "p", "")
	f.Must("create", "a", "--preset", "p")
	writePreset(f, "p", "loader = \"paper\"")
	var changes []fleet.Change
	f.JSON(&changes, "preset", "diff", "a")
	if len(changes) != 1 || changes[0].Key != "loader" || changes[0].Blocked == "" {
		t.Errorf("差分 = %+v", changes)
	}
	f.Must("preset", "apply", "a", "--yes")
	if got := target(t, "a"); got != "26.4.1" {
		t.Errorf("作成後に種類が変わった: %s", got)
	}
}

func TestImportPaperServer(t *testing.T) {
	f := testutil.NewFleet(t)
	dir := filepath.Join(f.Root, "mine")
	f.WriteFile(filepath.Join(dir, "server.properties"), "motd=x\n")
	testutil.WriteJar(t, filepath.Join(dir, "paper.jar"), map[string]string{
		"version.json": `{"id":"26.4.1"}`, "io/papermc/paperclip/Main.class": "",
	})
	f.WriteFile(filepath.Join(dir, ".paper", "version_history.json"), `{"currentVersion":"26.4.1-89-2f41c8a (MC: 26.4.1)"}`)
	f.WriteFile(filepath.Join(dir, "config", "paper-global.yml"), "global: 1")
	testutil.WriteJar(t, filepath.Join(dir, "plugins", "one.jar"), map[string]string{"plugin.yml": ""})
	f.Must("preset", "import", dir, "mine")
	f.Must("create", "a", "--preset", "mine")
	data := e2e.Load(t, "a").DataDir()
	if got := target(t, "a"); got != "paper-26.4.1-89" {
		t.Errorf("取り込んだ本体 = %q", got)
	}
	if e2e.ReadFile(t, filepath.Join(data, "config", "paper-global.yml")) != "global: 1" || !sys.Exists(filepath.Join(data, "plugins", "one.jar")) {
		t.Error("設定ファイルかプラグインが入っていない")
	}
}
