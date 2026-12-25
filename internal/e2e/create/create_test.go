package create

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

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
	f := testutil.NewFleet(t)
	f.ServeJar(strings.Repeat("X", len("fake net/minecraft/bundler/Main.class")))
	f.Fails("SHA-1 が違います", "version", "install", "latest")
	f.ServeJar("short")
	f.Fails("大きさが違います", "version", "install", "latest")
	if names := e2e.EntryNames(t, filepath.Join(sys.JarsDir(), "26.4.1")); len(names) != 0 {
		t.Errorf("壊れた本体が残っている: %v", names)
	}
	f.ServeJar("")
	f.Must("version", "install", "latest")
}

func TestConcurrentCreate(t *testing.T) {
	f := testutil.NewFleet(t)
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
	if log := e2e.ReadFile(t, filepath.Join(sys.BundlerDir(), "extracted.log")); log != "x" {
		t.Errorf("ライブラリを %d 回展開した", len(log))
	}
}

func TestCreateWritesSettings(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "flat", "--set", "properties.level-type=minecraft:flat", "--set", "properties.motd=日本語", "--tag", "x")
	s := e2e.Load(t, "flat")
	if !regexp.MustCompile(`^-?\d+$`).MatchString(s.Seed) {
		t.Errorf("省略したシード値を記録していない: %q", s.Seed)
	}
	properties := e2e.ReadFile(t, filepath.Join(s.DataDir(), "server.properties"))
	for _, want := range []string{
		"server-ip=127.0.0.1", "server-port=" + strconv.Itoa(s.Ports.Game), "level-type=minecraft:flat",
		`motd=\u65e5\u672c\u8a9e`, "level-seed=" + s.Seed,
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
	f := testutil.NewFleet(t)
	f.Must("create", "sim", "--seeds", "1,-2,abc")
	for name, want := range map[string]string{"sim-1": "1", "sim-2": "-2", "sim-3": "abc"} {
		if got := e2e.Load(t, name).Seed; got != want {
			t.Errorf("%s のシード値 = %q、期待は %q", name, got, want)
		}
	}
	f.Fails("成功 1 台、失敗 3 台（sim-1、sim-2、sim-3）", "create", "sim", "--count", "4")
	e2e.Load(t, "sim-4") // 失敗しても残りを続ける
	f.Fails("同時に指定できません", "create", "x", "--count", "2", "--seeds", "1")
	f.Fails("空の値", "create", "x", "--seeds", "1,,3")
	f.Misuse("--count には 1 以上の整数", "create", "x", "--count", "0")
	f.Misuse("--count は 1000 以下", "create", "x", "--count", "1001")
	f.Misuse("--seeds の値は 1000 個以下", "create", "x", "--seeds", strings.Repeat("1,", 1000)+"1")
}

func TestPortsInUse(t *testing.T) {
	f := testutil.NewFleet(t)
	listener, err := net.Listen("tcp", server.Address(f.PortMin))
	if err != nil {
		t.Skip("テストに使うポートが空いていない")
	}
	defer listener.Close()
	f.Must("create", "a")
	if ports := usedPorts(t); !slices.Equal(ports, []int{f.PortMin + 1, f.PortMin + 2}) {
		t.Errorf("使用中のポートを避けていない: %v", ports)
	}
}

func TestCreateWithPort(t *testing.T) {
	f := testutil.NewFleet(t)
	excluded, outside := f.PortMin+5, f.PortMin+20
	config := e2e.ReadFile(t, sys.ConfigFile())
	config = regexp.MustCompile(`max = \d+`).ReplaceAllString(config, fmt.Sprintf("max = %d, exclude = [%d]", f.PortMin+10, excluded))
	f.WriteFile(sys.ConfigFile(), config)

	// 自動の割り当てが最初に選ぶ番号を指定しても、RCON と重ならない。設定の範囲と除外は、指定した番号には効かない
	for i, port := range []int{f.PortMin, excluded, outside} {
		name := fmt.Sprintf("s%d", i)
		f.Must("create", name, "--port", strconv.Itoa(port))
		s := e2e.Load(t, name)
		if want := (server.Ports{Game: port, RCON: f.PortMin + 1 + i}); s.Ports != want {
			t.Errorf("%s のポート = %+v、期待は %+v", name, s.Ports, want)
		}
		if text := e2e.ReadFile(t, filepath.Join(s.DataDir(), "server.properties")); !strings.Contains(text, fmt.Sprintf("server-port=%d\n", port)) {
			t.Errorf("server.properties に指定したポートがない:\n%s", text)
		}
	}

	f.Fails(`サーバー "s0" が使っています`, "create", "x", "--port", strconv.Itoa(f.PortMin))
	f.Fails(`サーバー "s0" の RCON が使っています`, "clone", "s1", "x", "--port", strconv.Itoa(f.PortMin+1))
	busy := f.PortMin + 25
	listener, err := net.Listen("tcp", server.Address(busy))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	f.Fails("ほかのプロセスが使っています", "create", "x", "--port", strconv.Itoa(busy))
	for _, port := range []string{"1023", "65536", "0", "-1", "abc", "025565"} {
		f.Misuse("1024〜65535 の整数", "create", "x", "--port", port)
	}
	f.Misuse("複数台", "create", "x", "--port", "30000", "--count", "2")
	f.Misuse("複数台", "create", "x", "--port", "30000", "--seeds", "1,2")
	f.Misuse("複数台", "clone", "s0", "x", "--port", "30000", "--count", "2")
	if names := e2e.EntryNames(t, sys.ServersDir()); !slices.Equal(names, []string{"s0", "s1", "s2"}) {
		t.Errorf("失敗した作成の跡が残っている: %v", names)
	}

	cloned := f.PortMin + 21
	f.Must("clone", "s0", "copy", "--port", strconv.Itoa(cloned))
	if got := e2e.Load(t, "copy").Ports.Game; got != cloned {
		t.Errorf("複製先のポート = %d、期待は %d", got, cloned)
	}
	if got := e2e.Load(t, "s0").Ports.Game; got != f.PortMin {
		t.Errorf("複製元のポートが %d に変わった", got)
	}
}

func TestConcurrentCreateWithSamePort(t *testing.T) {
	f := testutil.NewFleet(t)
	var group sync.WaitGroup
	var created atomic.Int32
	for _, name := range []string{"a", "b", "c", "d"} {
		group.Go(func() {
			if f.Run("create", name, "--port", strconv.Itoa(f.PortMin+20)).Code == 0 {
				created.Add(1)
			}
		})
	}
	group.Wait()
	if names := e2e.EntryNames(t, sys.ServersDir()); created.Load() != 1 || len(names) != 1 {
		t.Errorf("同じポートで %d 台が成功した: %v", created.Load(), names)
	}
}

func TestFailedCreateLeavesNothing(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Fails("ワールドのフォルダではありません", "create", "x", "--set", "world.from="+f.Root)
	config := e2e.ReadFile(t, sys.ConfigFile())
	f.WriteFile(sys.ConfigFile(), regexp.MustCompile(`max = \d+`).ReplaceAllString(config, fmt.Sprintf("max = %d", f.PortMin)))
	f.Fails("空いているポートが足りません", "create", "x")
	f.WriteFile(sys.ConfigFile(), strings.Replace(config, "eula = true", "eula = false", 1))
	f.Fails("EULA への同意が必要", "create", "x")
	f.Fails("使えません", "create", "../x")
	if names := e2e.EntryNames(t, sys.ServersDir()); len(names) != 0 {
		t.Errorf("作りかけのフォルダが残っている: %v", names)
	}
}

func TestCreateFromWorld(t *testing.T) {
	f := testutil.NewFleet(t)
	world := filepath.Join(f.Root, "old")
	f.WriteFile(filepath.Join(world, "level.dat"), "42")
	f.WriteFile(filepath.Join(world, "region", "r.0.0.mca"), "x")
	f.WriteFile(filepath.Join(world, "session.lock"), "")
	f.Must("create", "a", "--set", "world.from="+world)
	s := e2e.Load(t, "a")
	if names := e2e.EntryNames(t, s.WorldDir()); !slices.Equal(names, []string{"level.dat", "region"}) {
		t.Errorf("ワールドの中身 = %v", names)
	}
	if s.Seed != "" {
		t.Errorf("起動するまで分からないシード値を記録した: %q", s.Seed)
	}
}

func TestVersionRemove(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("version", "install", "26.4")
	f.Fails("使用中なので削除できません（a）", "version", "remove", "26.4.1", "--yes")
	f.Fails("--yes", "version", "remove", "26.4")
	f.Must("version", "remove", "26.4", "--yes")
	if names := e2e.EntryNames(t, sys.JarsDir()); !slices.Equal(names, []string{"26.4.1"}) {
		t.Errorf("残っている版 = %v", names)
	}
}
