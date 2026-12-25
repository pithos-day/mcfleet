package apply

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func writePreset(f *testutil.Fleet, name, text string) {
	f.WriteFile(filepath.Join(preset.UserDir(preset.KindServer), name+".toml"), text)
}

func diff(f *testutil.Fleet, args ...string) map[string]fleet.Change {
	var changes []fleet.Change
	f.JSON(&changes, append([]string{"preset", "diff"}, args...)...)
	byKey := map[string]fleet.Change{}
	for _, change := range changes {
		byKey[change.Key] = change
	}
	return byKey
}

func TestDiffAndApply(t *testing.T) {
	f := testutil.NewFleet(t)
	writePreset(f, "p", "[properties]\ndifficulty = \"easy\"\nview-distance = 10\nmotd = \"a\"\n[init]\ncommands = [\"init one\"]")
	f.Must("create", "a", "--preset", "p", "--set", "properties.view-distance=4")
	f.Must("start", "a")
	f.Must("stop", "a")
	if changes := diff(f, "a"); len(changes) != 0 {
		t.Errorf("作った直後なのに差分がある: %+v", changes)
	}

	writePreset(f, "p", `version = "26.4"
memory = { max = "2G" }
[world]
seed = "9"
[properties]
difficulty = "hard"
view-distance = 12
[gamerules]
keep_inventory = true
[init]
commands = ["init two"]`)
	settings, err := e2e.Load(t, "a").Settings()
	if err != nil || settings.Server.Properties["difficulty"].String() != "easy" {
		t.Errorf("プリセットを変えたら、既存のサーバーも変わった: %+v, %v", settings.Server.Properties, err)
	}
	changes := diff(f, "a")
	for key, blocked := range map[string]bool{
		"version": true, "world.seed": true, "init.commands": true,
		"memory.max": false, "properties.difficulty": false, "properties.motd": false, "gamerules.keep_inventory": false,
	} {
		change, ok := changes[key]
		if !ok || (change.Blocked != "") != blocked {
			t.Errorf("%s の差分が正しくない: %+v", key, change)
		}
	}
	if _, ok := changes["properties.view-distance"]; ok {
		t.Error("作成時の --set がプリセットに負けた")
	}

	f.Fails("--yes", "preset", "apply", "a")
	f.Must("preset", "apply", "a", "--yes")
	srv := e2e.Load(t, "a")
	settings, err = srv.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.Server.Version != "26.4.1" || settings.Server.World.Seed != "" || settings.Server.Memory.Max != "2G" {
		t.Errorf("適用した後の設定が正しくない: %+v", settings.Server)
	}
	properties := e2e.ReadFile(t, filepath.Join(srv.DataDir(), "server.properties"))
	if !strings.Contains(properties, "difficulty=hard\n") || !strings.Contains(properties, "view-distance=4\n") || strings.Contains(properties, "motd=") {
		t.Errorf("server.properties に反映されていない:\n%s", properties)
	}
	f.Must("start", "a")
	if reply := e2e.Exec(t, "a", "gamerule keep_inventory"); !strings.HasSuffix(reply, "true") {
		t.Errorf("ゲームルールに反映されていない: %s", reply)
	}
}

func TestSave(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--set", "properties.motd=\"日本語 \\\"x\\\"\"", "--set", "memory.max=1G")
	f.Must("preset", "save", "a", "saved")
	path := filepath.Join(preset.UserDir(preset.KindServer), "saved.toml")
	if text := e2e.ReadFile(t, path); strings.Contains(text, e2e.Load(t, "a").RCONPassword) || strings.Contains(text, "rcon") {
		t.Errorf("プリセットにパスワードが入っている:\n%s", text)
	}
	f.Must("preset", "validate", "saved")
	if changes := diff(f, "a", "saved"); len(changes) != 0 {
		t.Errorf("保存したプリセットと差分がある: %+v", changes)
	}
	f.Must("create", "b", "--preset", "saved")
	f.Fails("--yes", "preset", "save", "a", "saved")
	f.Must("preset", "save", "a", "saved", "--yes")
}
