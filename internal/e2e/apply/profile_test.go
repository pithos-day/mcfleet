package apply

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

const (
	kai  = "11111111-1111-3111-8111-111111111111"
	sora = "22222222-2222-3222-8222-222222222222"
	gou  = "33333333-3333-3333-8333-333333333333"
)

func writeExternalServer(t *testing.T, f *testutil.Fleet) string {
	t.Helper()
	dir := filepath.Join(f.Root, "my server")
	f.WriteFile(filepath.Join(dir, "server.properties"), `#Minecraft server properties
level-type=minecraft\:flat
generator-settings={"layers"\:[]}
motd=\u65e5\u672c\u8a9e \\o/
max-players=50
online-mode=false
white-list=true
resource-pack=
level-seed=1234
server-port=25565
query.port=25565
rcon.password=hunter2
management-server-secret=hunter2
management-server-port=0
`)
	f.WriteFile(filepath.Join(dir, "whitelist.json"), `[{"uuid":"`+kai+`","name":"Kai"}]`)
	f.WriteFile(filepath.Join(dir, "ops.json"), `[{"uuid":"`+sora+`","name":"Sora","level":2,"bypassesPlayerLimit":true}]`)
	f.WriteFile(filepath.Join(dir, "start.sh"), "#!/bin/sh\njava -Xms512M -Xmx2G -jar server.jar nogui\n")
	jar, err := os.Create(filepath.Join(dir, "server.jar"))
	if err != nil {
		t.Fatal(err)
	}
	defer jar.Close()
	archive := zip.NewWriter(jar)
	file, err := archive.Create("version.json")
	if err != nil {
		t.Fatal(err)
	}
	file.Write([]byte(`{"id": "26.4"}`))
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestImportProfile(t *testing.T) {
	f := testutil.NewFleet(t)
	dir := writeExternalServer(t, f)
	f.Fails("server.properties がありません", "preset", "import", f.Root, "mine")
	if result := f.Run("preset", "import", dir, "mine", "--set", "properties.max-players=8"); result.Code != 0 || !strings.Contains(result.Stderr, "シード値 1234") {
		t.Fatalf("取り込みの結果が正しくない: %+v", result)
	}
	text := e2e.ReadFile(t, filepath.Join(preset.UserDir(preset.KindServer), "mine.toml"))
	for _, unwanted := range []string{"hunter2", "server-port", "query.port", "management-server", "resource-pack"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("プリセットに %q が入っている:\n%s", unwanted, text)
		}
	}

	f.Must("create", "a", "--preset", "mine")
	srv := e2e.Load(t, "a")
	settings, err := srv.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Server; got.Version != "26.4" || got.Memory != (preset.Memory{Min: "512M", Max: "2G"}) ||
		got.Properties["motd"].String() != `日本語 \o/` || got.Properties["max-players"].String() != "8" ||
		got.Properties["generator-settings"].String() != `{"layers":[]}` {
		t.Errorf("取り込んだ設定が正しくない: %+v", got)
	}
	if srv.Seed != "1234" {
		t.Errorf("取り込んだシード値 = %q", srv.Seed)
	}
	f.Must("create", "random", "--preset", "mine", "--set", "world.seed=")
	f.Must("create", "chosen", "--preset", "mine", "--set", "world.seed=5")
	if random, chosen := e2e.Load(t, "random").Seed, e2e.Load(t, "chosen").Seed; random == "" || random == "1234" || chosen != "5" {
		t.Errorf("シード値を変えられない: %q, %q", random, chosen)
	}
	f.Must("start", "a")
	f.Must("stop", "a")
	ops := e2e.ReadFile(t, filepath.Join(srv.DataDir(), "ops.json"))
	for _, want := range []string{sora, `"level": 2`, `"bypassesPlayerLimit": true`} {
		if !strings.Contains(ops, want) {
			t.Errorf("ops.json に %q がない:\n%s", want, ops)
		}
	}

	// ゲーム内で外した人は、次の起動でも戻らない。登録した人は preset save に入る
	whitelist := filepath.Join(srv.DataDir(), "whitelist.json")
	if text := e2e.ReadFile(t, whitelist); !strings.Contains(text, kai) {
		t.Errorf("whitelist.json に登録されていない:\n%s", text)
	}
	f.WriteFile(whitelist, `[{"uuid":"`+gou+`","name":"Gou"}]`)
	f.Must("start", "a")
	f.Must("stop", "a")
	if text := e2e.ReadFile(t, whitelist); strings.Contains(text, kai) {
		t.Errorf("外した人が、起動で戻った:\n%s", text)
	}
	f.Must("preset", "save", "a", "saved")
	settingsAfter, _, err := preset.LoadServer("saved", nil)
	if err != nil {
		t.Fatal(err)
	}
	if list := settingsAfter.Players.Whitelist; len(list) != 1 || list[0].Name != "Gou" {
		t.Errorf("保存したホワイトリスト = %+v", list)
	}
	// 再適用では、今いる人を残したまま、プリセットの人を足す
	f.Must("preset", "apply", "a", "--yes")
	f.Must("start", "a")
	if text := e2e.ReadFile(t, whitelist); !strings.Contains(text, kai) || !strings.Contains(text, gou) {
		t.Errorf("再適用した後のホワイトリストが正しくない:\n%s", text)
	}
}

func TestDefaultPreset(t *testing.T) {
	f := testutil.NewFleet(t)
	if name := f.Must("preset", "default"); name != "default\n" {
		t.Errorf("最初の既定 = %q", name)
	}
	f.Must("preset", "import", writeExternalServer(t, f), "mine", "--default")
	f.Must("create", "a")
	f.Must("create", "b", "--preset", "default")
	if a, b := e2e.Load(t, "a").Preset, e2e.Load(t, "b").Preset; a != "mine" || b != "default" {
		t.Errorf("使ったプリセット = %q, %q", a, b)
	}
	if list := f.Must("preset", "list"); !strings.Contains(list, "既定") {
		t.Errorf("一覧に既定の印がない:\n%s", list)
	}
	if config := e2e.ReadFile(t, sys.ConfigFile()); !strings.Contains(config, "eula = true") {
		t.Errorf("ほかの設定が消えた:\n%s", config)
	}
	writePreset(f, "broken", "typo = 1")
	f.Fails("未知の項目", "preset", "default", "broken")
	f.Fails("がありません", "preset", "default", "nothing")
	f.Must("preset", "default", "default")
	f.Must("create", "c")
	if got := e2e.Load(t, "c").Preset; got != "default" {
		t.Errorf("既定を戻した後のプリセット = %q", got)
	}
}

func TestEmptyWhitelistWarning(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--set", "properties.white-list=true")
	if result := f.Run("start", "a"); result.Code != 0 || !strings.Contains(result.Stderr, "whitelist add") {
		t.Errorf("誰も参加できないことを警告しない: %+v", result)
	}
}
