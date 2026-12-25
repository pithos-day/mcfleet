package manage

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

type listEntry struct {
	Name          string
	State         fleet.State
	Ports         server.Ports
	PID           int
	Players       *struct{ Online, Max int }
	MemoryBytes   int64
	UptimeSeconds int64
	Version       string
	Tags          []string
}

func TestExtraArguments(t *testing.T) {
	f := testutil.NewFleet(t)
	for _, command := range []string{"list", "version list", "preset list", "doctor", "log rebuild"} {
		f.Misuse("余分な引数があります: extra", append(strings.Fields(command), "extra")...)
	}
}

func TestVersionOption(t *testing.T) {
	f := testutil.NewFleet(t)
	if output := f.Must("--version"); !strings.HasPrefix(output, "mcfleet ") || strings.Count(output, "\n") != 1 {
		t.Errorf("版の表示 = %q", output)
	}
	if !strings.Contains(f.Must("help"), "--version") {
		t.Error("ヘルプに --version がない")
	}
}

func TestListAndExec(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "sim", "--count", "3", "--tag", "x")
	f.Must("start", "sim-1", "sim-2")
	var list []listEntry
	f.JSON(&list, "list")
	if len(list) != 3 {
		t.Fatalf("一覧が %d 件", len(list))
	}
	for i, want := range []fleet.State{fleet.StateRunning, fleet.StateRunning, fleet.StateStopped} {
		got := list[i]
		if got.State != want || got.Version != "26.4.1" || got.Ports != e2e.Load(t, got.Name).Ports {
			t.Errorf("一覧の内容が正しくない: %+v", got)
		}
		if running := want == fleet.StateRunning; running != (got.PID > 0 && got.MemoryBytes > 0 && got.Players != nil) {
			t.Errorf("使用量と人数が正しくない: %+v", got)
		}
	}
	if text := f.Must("list"); !strings.Contains(text, "2/20") {
		t.Errorf("人数が表示されていない:\n%s", text)
	}

	var replies []struct {
		Name, Reply, Error string
		OK                 bool
	}
	f.JSON(&replies, "exec", "sim-1", "sim-2", "--", "/setblock", "stone")
	if len(replies) != 2 || replies[1].Reply != "Changed the block" {
		t.Errorf("返答 = %+v", replies)
	}
	f.Fails("成功 2 台、失敗 1 台（sim-3）", "exec", "--all", "--", "seed")
	f.Fails("<--[HERE]", "exec", "sim-1", "--", "nonsense")
	f.Fails("-- の後に", "exec", "sim-1", "seed")
	f.Fails("対象は", "exec", "sim-1", "--all", "--", "seed")
	f.Must("exec", "sim-1", "--", "stop")
	e2e.WantState(t, "sim-1", fleet.StateStopped)
	if run := e2e.LatestRun(t, "sim-1"); run.EndReason != server.EndStopped {
		t.Errorf("exec での停止を %s と記録した", run.EndReason)
	}
}

func TestInfoAndLogs(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--seeds", "5")
	f.Fails("まだ起動したことがありません", "logs", "a-1")
	f.Must("info", "a-1")
	f.Must("start", "a-1")
	f.Must("stop", "a-1")
	text := f.Must("info", "a-1")
	for _, want := range []string{"stopped", server.Address(f.PortMin), e2e.LatestRun(t, "a-1").ID} {
		if !strings.Contains(text, want) {
			t.Errorf("info に %q がない:\n%s", want, text)
		}
	}
	if secret := e2e.Load(t, "a-1").RCONPassword; strings.Contains(f.Must("info", "a-1", "--json"), secret) {
		t.Error("info が RCON のパスワードを表示した")
	}
	if logs := f.Must("logs", "a-1", "-n", "1"); strings.Count(logs, "\n") != 1 || !strings.Contains(logs, "Stopping the server") {
		t.Errorf("logs -n 1 = %q", logs)
	}
	if logs := f.Must("logs", "a-1"); !strings.Contains(logs, "WARNING: 起動直後に混ざる") {
		t.Errorf("logs = %q", logs)
	}
}

func TestPort(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("create", "b")
	before := e2e.Load(t, "a").Ports
	port := f.PortMin + 20
	text := strconv.Itoa(port)

	f.Must("start", "a")
	f.Fails("動いています", "port", "a", text)
	f.Must("port", "a", strconv.Itoa(before.Game)) // 今と同じなら何もしない
	f.Must("stop", "a")
	f.Fails(`サーバー "b" が使っています`, "port", "a", strconv.Itoa(e2e.Load(t, "b").Ports.Game))
	f.Fails(`サーバー "a" の RCON が使っています`, "port", "a", strconv.Itoa(before.RCON))
	f.Misuse("1024〜65535 の整数", "port", "a", "80")
	f.Misuse("番号を指定してください", "port", "a")
	if got := e2e.Load(t, "a").Ports; got != before {
		t.Errorf("失敗したのにポートが変わった: %+v", got)
	}

	f.Must("port", "a", text)
	if got, want := e2e.Load(t, "a").Ports, (server.Ports{Game: port, RCON: before.RCON}); got != want {
		t.Errorf("ポート = %+v、期待は %+v", got, want)
	}
	f.Must("start", "a")
	if server.PortFree(port) || !server.PortFree(before.Game) {
		t.Error("新しいポートで待ち受けていない")
	}
	e2e.Exec(t, "a", "seed") // RCON も使える
}

func TestRenameTagRemove(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--tag", "old")
	f.Must("create", "b")
	id := e2e.Load(t, "a").ID
	f.Fails("既にあります", "rename", "a", "b")
	f.Must("start", "a")
	f.Fails("動いています", "rename", "a", "c")
	f.Fails("動いています", "remove", "a", "--yes")
	f.Must("stop", "a")
	f.Must("rename", "a", "c")
	if e2e.Load(t, "c").ID != id {
		t.Error("名前を変えたら ID も変わった")
	}
	f.Must("start", "c") // 名前を変えた後も起動できる
	f.Must("stop", "c")

	f.Must("tag", "add", "new", "--all")
	f.Must("tag", "remove", "old", "c")
	if tags := e2e.Load(t, "c").Tags; !slices.Equal(tags, []string{"new"}) {
		t.Errorf("タグ = %v", tags)
	}
	f.Fails("--yes", "remove", "--tag", "new")
	f.Must("remove", "--tag", "new", "--yes")
	if names := e2e.EntryNames(t, sys.ServersDir()); len(names) != 0 {
		t.Errorf("削除した後に残っている: %v", names)
	}
}
