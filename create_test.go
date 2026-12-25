package main

import (
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func load(t *testing.T, name string) server.Server {
	t.Helper()
	s, err := server.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func usedPorts(t *testing.T) []int {
	t.Helper()
	servers, err := server.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	var ports []int
	for _, s := range servers {
		ports = append(ports, s.Ports.Game, s.Ports.RCON)
	}
	slices.Sort(ports)
	return ports
}

func TestBrokenDownload(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.ServeJar(strings.Repeat("X", len("fake net/minecraft/bundler/Main.class")))
	f.Fails("SHA-1 が違います", "version", "install", "latest")
	f.ServeJar("short")
	f.Fails("大きさが違います", "version", "install", "latest")
	if names := entryNames(t, filepath.Join(sys.JarsDir(), "26.4.1")); len(names) != 0 {
		t.Errorf("壊れた本体が残っている: %v", names)
	}
	f.ServeJar("")
	f.Must("version", "install", "latest")
}

func TestConcurrentCreate(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	var group sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		group.Go(func() {
			if result := f.Run("create", name); result.Code != 0 {
				t.Errorf("%s: %s", name, result.Stderr)
			}
		})
	}
	group.Wait()
	if ports := usedPorts(t); len(slices.Compact(ports)) != 10 {
		t.Errorf("ポートが重なっている: %v", usedPorts(t))
	}
	if log := readFile(t, filepath.Join(sys.BundlerDir(), "extracted.log")); log != "x" {
		t.Errorf("ライブラリを %d 回展開した", len(log))
	}
}

func TestCreateWritesSettings(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "flat", "--set", "properties.level-type=minecraft:flat", "--set", "properties.motd=日本語", "--tag", "x")
	s := load(t, "flat")
	if !regexp.MustCompile(`^-?\d+$`).MatchString(s.Seed) {
		t.Errorf("省略したシード値を記録していない: %q", s.Seed)
	}
	properties := readFile(t, filepath.Join(s.DataDir(), "server.properties"))
	for _, want := range []string{
		"server-ip=127.0.0.1", "server-port=" + strconv.Itoa(s.Ports.Game), "level-type=minecraft:flat",
		"white-list=false", `motd=\u65e5\u672c\u8a9e`, "level-seed=" + s.Seed,
	} {
		if !strings.Contains(properties, want+"\n") {
			t.Errorf("server.properties に %q がない:\n%s", want, properties)
		}
	}
	info, err := os.Stat(filepath.Join(s.Dir(), "server.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("server.json の権限が 600 ではない: %v, %v", info.Mode(), err)
	}
	settings, err := s.Settings()
	if err != nil || settings.Server.Version != "26.4.1" {
		t.Errorf("latest が実際の版に固定されていない: %q, %v", settings.Server.Version, err)
	}
	if !slices.Equal(s.Tags, []string{"x"}) {
		t.Errorf("タグ = %v", s.Tags)
	}
}

func TestCreateMany(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "sim", "--seeds", "1,-2,abc")
	for name, want := range map[string]string{"sim-1": "1", "sim-2": "-2", "sim-3": "abc"} {
		if got := load(t, name).Seed; got != want {
			t.Errorf("%s のシード値 = %q、期待は %q", name, got, want)
		}
	}
	f.Fails("成功 1 台、失敗 3 台（sim-1、sim-2、sim-3）", "create", "sim", "--count", "4")
	load(t, "sim-4") // 失敗しても残りを続ける
	f.Fails("同時に指定できません", "create", "x", "--count", "2", "--seeds", "1")
	f.Fails("1 以上の整数", "create", "x", "--count", "0")
}

func TestPortsInUse(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	listener, err := net.Listen("tcp", server.Address(26100))
	if err != nil {
		t.Skip("テストに使うポートが空いていない")
	}
	defer listener.Close()
	f.Must("create", "a")
	if ports := usedPorts(t); !slices.Equal(ports, []int{26101, 26102}) {
		t.Errorf("使用中のポートを避けていない: %v", ports)
	}
}

func TestFailedCreateLeavesNothing(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Fails("ワールドのフォルダではありません", "create", "x", "--set", "world.from="+f.Root)
	config := readFile(t, sys.ConfigFile())
	f.WriteFile(sys.ConfigFile(), strings.Replace(config, "max = 26139", "max = 26100", 1))
	f.Fails("空いているポートが足りません", "create", "x")
	f.WriteFile(sys.ConfigFile(), strings.Replace(config, "eula = true", "eula = false", 1))
	f.Fails("EULA への同意が必要", "create", "x")
	f.Fails("使えません", "create", "../x")
	if names := entryNames(t, sys.ServersDir()); len(names) != 0 {
		t.Errorf("作りかけのフォルダが残っている: %v", names)
	}
}

func TestCreateFromWorld(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	world := filepath.Join(f.Root, "old")
	f.WriteFile(filepath.Join(world, "level.dat"), "42")
	f.WriteFile(filepath.Join(world, "region", "r.0.0.mca"), "x")
	f.WriteFile(filepath.Join(world, "session.lock"), "")
	f.Must("create", "a", "--set", "world.from="+world)
	s := load(t, "a")
	if names := entryNames(t, s.WorldDir()); !slices.Equal(names, []string{"level.dat", "region"}) {
		t.Errorf("ワールドの中身 = %v", names)
	}
	if s.Seed != "" {
		t.Errorf("起動するまで分からないシード値を記録した: %q", s.Seed)
	}
}

func TestVersionRemove(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a")
	f.Must("version", "install", "26.4")
	f.Fails("使用中なので削除できません（a）", "version", "remove", "26.4.1", "--yes")
	f.Fails("--yes", "version", "remove", "26.4")
	f.Must("version", "remove", "26.4", "--yes")
	if names := entryNames(t, sys.JarsDir()); !slices.Equal(names, []string{"26.4.1"}) {
		t.Errorf("残っている版 = %v", names)
	}
}
