package preset

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/schema"
)

func setup(t *testing.T) func(kind Kind, name, text string) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return func(kind Kind, name, text string) {
		t.Helper()
		if err := os.MkdirAll(UserDir(kind), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(UserDir(kind), name+".toml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustLoad(t *testing.T, name string, overrides ...string) (Server, string) {
	t.Helper()
	layer, err := ParseOverrides(overrides)
	if err != nil {
		t.Fatal(err)
	}
	settings, logPreset, err := LoadServer(name, layer)
	if err != nil {
		t.Fatal(err)
	}
	return settings, logPreset
}

func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("エラーにならなかった（期待: %q）", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("エラー %q に %q が含まれない", err, part)
		}
	}
}

func equal(t *testing.T, label string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v、期待は %v", label, got, want)
	}
}

func TestBuiltinPresets(t *testing.T) {
	setup(t)
	settings, logPreset := mustLoad(t, DefaultServer)
	equal(t, "version", settings.Version, "latest")
	equal(t, "Minecraft の既定に任せる項目", settings.Properties, map[string]Scalar{})
	equal(t, "logPreset", logPreset, DefaultLog)
	log, err := LoadLog(DefaultLog)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "log", log.Events, defaultLog().Events)
}

func TestPrecedence(t *testing.T) {
	preset := setup(t)
	preset(KindServer, "base", `description = "継承元"
stop_timeout_sec = 90
java_args = ["-Da=1", "-Db=2"]
memory = { min = "512M", max = "2G" }
[properties]
difficulty = "hard"
view-distance = 6`)
	preset(KindServer, "child", `extends = "base"
java_args = ["-Dc=3"]
memory = { max = "4G" }
[properties]
view-distance = 8`)
	settings, _ := mustLoad(t, "child", "properties.view-distance=4")
	equal(t, "継承元の値", settings.StopTimeoutSec, 90)
	equal(t, "配列は丸ごと置き換える", settings.JavaArgs, []string{"-Dc=3"})
	equal(t, "表は項目ごとに合成する", settings.Memory, Memory{"512M", "4G"})
	equal(t, "difficulty", settings.Properties["difficulty"], Scalar{"hard"})
	equal(t, "上書き", settings.Properties["view-distance"], Scalar{int64(4)})
	equal(t, "既定値", settings.Loader, "vanilla")
	equal(t, "説明は継承しない", settings.Description, "")
}

func TestExtendsErrors(t *testing.T) {
	preset := setup(t)
	preset(KindServer, "a", `extends = "b"`)
	preset(KindServer, "b", `extends = "a"`)
	preset(KindServer, "c", `extends = "nothing"`)
	_, _, err := LoadServer("a", nil)
	wantError(t, err, "b.toml: extends: ", "循環", "a → b → a")
	_, _, err = LoadServer("c", nil)
	wantError(t, err, "c.toml: extends: ", `"nothing" がありません`)
}

func TestValidation(t *testing.T) {
	preset := setup(t)
	cases := []struct {
		text string
		want []string
	}{
		{"typo = 1", []string{"x.toml: typo: 未知の項目"}},
		{"[memory]\nmux = \"1G\"", []string{"x.toml: memory.mux: 未知の項目"}},
		{`stop_timeout_sec = "60"`, []string{"x.toml: stop_timeout_sec: 整数"}},
		{"java_args = [1]", []string{"x.toml: java_args.1: 文字列"}},
		{`java_args = ["-Xmx1G"]`, []string{"java_args.1: メモリは memory"}},
		{`loader = "fabric"`, []string{"x.toml: loader: ", "vanilla", "paper"}},
		{`memory = { min = "4G", max = "1G" }`, []string{"x.toml: memory: ", "以下"}},
		{`memory = "4G"`, []string{"x.toml: memory: 表"}},
		{`restart = { policy = "on-failure" }`, []string{"x.toml: restart.max_retries: ", "必須"}},
		{"[world]\nseed = \"1\"\nfrom = \"/w\"", []string{"x.toml: world: ", "同時に指定できません"}},
		{"[properties]\nserver-port = 1", []string{"x.toml: properties.server-port: ", "管理する項目"}},
		{"[properties]\n\"rcon.password\" = \"x\"", []string{"properties.rcon.password: ", "管理"}},
		{"[properties]\nmanagement-server-secret = \"x\"", []string{"management-server-secret: パスワード類"}},
		{"[gamerules]\nkeepInventory = true", []string{"x.toml: gamerules.keepInventory: ", "小文字"}},
		{"version = ", []string{"x.toml: TOML として読めません（1行目）"}},
	}
	for _, c := range cases {
		preset(KindServer, "x", c.text)
		_, _, err := LoadServer("x", nil)
		wantError(t, err, c.want...)
	}
}

func TestSeed(t *testing.T) {
	preset := setup(t)
	preset(KindServer, "base", "[world]\nseed = -9007199254740993123")
	settings, _ := mustLoad(t, "base")
	equal(t, "64ビットの整数でも桁が落ちない", settings.World.Seed, "-9007199254740993123")

	preset(KindServer, "x", "extends = \"base\"\n[world]\nfrom = \"/w\"")
	settings, _ = mustLoad(t, "x")
	equal(t, "from は継承元の seed を消す", settings.World, World{From: "/w"})
	settings, _ = mustLoad(t, "x", "world.seed=5")
	equal(t, "seed は from を消す", settings.World, World{Seed: "5"})

	settings, _ = mustLoad(t, "base", "world.seed=")
	equal(t, "空のシード値は継承元を打ち消す", settings.World, World{})

	_, err := ParseOverrides([]string{"world.seed=5", "world.from=/w"})
	wantError(t, err, "同時に指定できません")
}

func TestParseOverrides(t *testing.T) {
	got, err := ParseOverrides([]string{
		"version=26.4",
		"properties.level-type=minecraft:flat",
		"properties.online-mode=false",
		"properties.query.port=25565",
		"properties.motd=1979-05-27",
		"gamerules.random_tick_speed=0",
		`init.commands=["time set day"]`,
		"memory.max=1G",
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "上書き", got, schema.Table{
		"version": "26.4",
		"properties": schema.Table{
			"level-type": "minecraft:flat", "online-mode": false, "query.port": int64(25565), "motd": "1979-05-27",
		},
		"gamerules": schema.Table{"random_tick_speed": int64(0)},
		"init":      schema.Table{"commands": []any{"time set day"}},
		"memory":    schema.Table{"max": "1G"},
	})
	_, err = ParseOverrides([]string{"memry.max=1G"})
	wantError(t, err, "memry: 未知の項目")
	_, err = ParseOverrides([]string{"version"})
	wantError(t, err, "キー=値")
}

func TestRecordingWarnings(t *testing.T) {
	preset := setup(t)
	preset(KindServer, "x", "[gamerules]\nshow_death_messages = false\nshow_advancement_messages = false")
	settings, _ := mustLoad(t, "x")
	equal(t, "警告の数", len(RecordingWarnings(settings, defaultLog())), 2)
	equal(t, "記録しないなら警告しない", len(RecordingWarnings(settings, Log{})), 0)
	equal(t, "ルールを指定しなければ警告しない", len(RecordingWarnings(defaultServer(), defaultLog())), 0)
}

func TestMetrics(t *testing.T) {
	preset := setup(t)
	const metric = "[[metrics]]\nname = \"stone\"\nsource = \"stats\"\nkeys = [\"a\"]\n"
	preset(KindLog, "x", "extends = \"standard\"\n"+metric+"agg = \"sum\"")
	log, err := LoadLog("x")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "metrics", log.Metrics, []Metric{{Name: "stone", Source: "stats", Keys: []string{"a"}, Agg: "sum"}})
	preset(KindLog, "x", metric)
	_, err = LoadLog("x")
	wantError(t, err, "metrics.1.agg: 必須")
}

func TestUserPresetOverridesBuiltin(t *testing.T) {
	preset := setup(t)
	preset(KindServer, DefaultServer, `version = "26.4"`)
	settings, _ := mustLoad(t, DefaultServer)
	equal(t, "version", settings.Version, "26.4")
	entries, err := List(KindServer)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "一覧", len(entries), 1)
	equal(t, "builtin", entries[0].Builtin, false)
}

// 書き出した TOML を読み直すと、同じ設定になる（preset save の前提）。
func TestTOMLRoundTrip(t *testing.T) {
	preset := setup(t)
	want, _ := mustLoad(t, DefaultServer, "world.seed=-5", "properties.motd=\"引用符\\\"あり\"",
		"properties.x=1.5", "gamerules.pvp=false", `init.commands=["say \"a\""]`, "memory.max=2G")
	text, err := ToTOML(want)
	if err != nil {
		t.Fatal(err)
	}
	preset(KindServer, "saved", text)
	got, _ := mustLoad(t, "saved")
	equal(t, "読み直した設定", got, want)
}
