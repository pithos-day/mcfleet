package main

import (
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func latestRun(t *testing.T, name string) *server.Run {
	t.Helper()
	run, err := load(t, name).LatestRun()
	if err != nil || run == nil {
		t.Fatalf("%s の起動回を読めない: %v", name, err)
	}
	return run
}

func state(t *testing.T, name string) fleet.State {
	t.Helper()
	status, err := fleet.Inspect(t.Context(), load(t, name), false)
	if err != nil {
		t.Fatal(err)
	}
	return status.State
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !condition(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("時間内に満たされない: %s", what)
		}
	}
}

func wantState(t *testing.T, name string, want fleet.State) {
	t.Helper()
	if got := state(t, name); got != want {
		t.Errorf("%s の状態 = %s、期待は %s", name, got, want)
	}
}

func exec(t *testing.T, name, command string) string {
	t.Helper()
	reply, err := fleet.Exec(t.Context(), load(t, name), command)
	if err != nil {
		t.Fatalf("%s: %s: %v", name, command, err)
	}
	return reply
}

func TestStartAndStop(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "sim", "--seeds", "1,2,3")
	wantState(t, "sim-1", fleet.StateStopped)
	f.Must("start", "--all")
	for _, name := range []string{"sim-1", "sim-2", "sim-3"} {
		wantState(t, name, fleet.StateRunning) // CLI のプロセスは、もう終わっている
	}
	if out := f.Must("start", "sim-1"); !strings.Contains(out, "既に動いています") {
		t.Errorf("二重の起動: %s", out)
	}
	if reply := exec(t, "sim-2", "seed"); reply != "Seed: [2]" {
		t.Errorf("seed = %q", reply)
	}
	if reply := exec(t, "sim-2", "big 9000"); reply != strings.Repeat("あ", 9000) {
		t.Errorf("長い返答が欠けた（%d バイト）", len(reply))
	}
	f.Must("stop", "--all")
	for _, name := range []string{"sim-1", "sim-2", "sim-3"} {
		wantState(t, name, fleet.StateStopped)
		run := latestRun(t, name)
		if run.ProcessAlive() || run.Supervisor.Alive() {
			t.Errorf("%s: プロセスが残っている", name)
		}
		if run.EndReason != server.EndStopped || run.ReadyAt == nil || run.EndedAt == nil || *run.ExitCode != 0 {
			t.Errorf("%s: 起動回の記録が正しくない: %+v", name, run)
		}
	}
	if out := f.Must("stop", "sim-1"); !strings.Contains(out, "既に止まっています") {
		t.Errorf("二重の停止: %s", out)
	}

	srv := load(t, "sim-1")
	first, _, _ := strings.Cut(readFile(t, srv.ConsolePath(latestRun(t, "sim-1").ID)), "\n")
	var line server.ConsoleLine
	if err := json.Unmarshal([]byte(first), &line); err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339, line.At); err != nil || !strings.HasPrefix(line.Line, "WARNING: 起動直後") {
		t.Errorf("コンソールの記録が正しくない: %+v", line)
	}
}

func TestGameRulesAndInitCommands(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a", "--set", "gamerules.keep_inventory=true", "--set", "gamerules.pvp=true",
		"--set", "gamerules.no_such_rule=1", "--set", `init.commands=["init one", "/init two", "bad"]`)
	result := f.Run("start", "a")
	if result.Code != 0 {
		t.Fatal(result.Stderr)
	}
	for _, want := range []string{"ゲームルール no_such_rule", "初回コマンド「bad」"} {
		if !strings.Contains(result.Stderr, want) {
			t.Errorf("警告に %q がない:\n%s", want, result.Stderr)
		}
	}
	if warnings := latestRun(t, "a").Warnings; len(warnings) != 2 {
		t.Errorf("起動回に残った警告 = %q", warnings)
	}
	if reply := exec(t, "a", "gamerule keep_inventory"); !strings.HasSuffix(reply, "true") {
		t.Errorf("ゲームルールが反映されていない: %s", reply)
	}
	f.Must("restart", "a")
	if history := exec(t, "a", "history"); history != "one,two" {
		t.Errorf("初回コマンドの実行履歴 = %q、期待は1度だけ", history)
	}
}

func TestSupervisorSignal(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a")
	f.Must("start", "a")
	run := latestRun(t, "a")
	if err := run.Supervisor.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	eventually(t, "停止", func() bool { return state(t, "a") == fleet.StateStopped })
	if got := latestRun(t, "a"); got.EndReason != server.EndStopped || got.ProcessAlive() {
		t.Errorf("SIGTERM での停止が正しくない: %+v", got)
	}
}

func TestStopTimeoutDoesNotKill(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a", "--set", "stop_timeout_sec=1", "--set", `java_args=["-Dfake.ignoreStop=1"]`)
	f.Must("start", "a")
	f.Fails("1 秒以内に停止しませんでした", "stop", "a")
	if !latestRun(t, "a").ProcessAlive() {
		t.Error("時間切れのときに、勝手に強制終了した")
	}
	f.Fails("--yes", "kill", "a")
	f.Must("kill", "a", "--yes")
	if run := latestRun(t, "a"); run.EndReason != server.EndKilled || run.ProcessAlive() {
		t.Errorf("強制終了の記録が正しくない: %+v", run)
	}
	wantState(t, "a", fleet.StateStopped)
}

func TestStartFailure(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a", "--set", `java_args=["-Dfake.failStart=1"]`)
	f.Must("create", "b")
	f.Fails("Encountered an unexpected exception", "start", "--all")
	wantState(t, "a", fleet.StateCrashed)
	wantState(t, "b", fleet.StateRunning) // 1台が失敗しても、残りは起動する
	f.Must("stop", "b")

	listener, err := net.Listen("tcp", server.Address(load(t, "b").Ports.Game))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	f.Fails("ほかのプロセスが使っています", "start", "b")
}

func TestMemoryCheck(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a", "--set", "memory.max=9000G")
	f.Must("create", "b")
	f.Fails("メモリが足りません", "start", "a")
	f.Must("start", "a", "--force")
	f.Fails("メモリが足りません", "start", "b") // a が上限まで使う分も見込む
}

func TestStopWhileStarting(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a", "--set", `java_args=["-Dfake.startDelay=1000"]`)
	started := make(chan testutil.Result)
	go func() { started <- f.Run("start", "a") }()
	eventually(t, "起動の開始", func() bool { return state(t, "a") == fleet.StateStarting })
	f.Must("stop", "a")
	if result := <-started; result.Code == 0 || !strings.Contains(result.Stderr, "準備が終わる前に") {
		t.Errorf("起動の途中で止めたのに成功した: %+v", result)
	}
	wantState(t, "a", fleet.StateStopped)
}

func TestConcurrentStart(t *testing.T) {
	f := testutil.NewFleet(t, 26100)
	f.Must("create", "a")
	results := make(chan testutil.Result)
	for range 4 {
		go func() { results <- f.Run("start", "a") }()
	}
	for range 4 {
		if result := <-results; result.Code != 0 {
			t.Error(result.Stderr)
		}
	}
	if ids, _ := load(t, "a").RunIDs(); len(ids) != 1 {
		t.Errorf("%d 回起動した", len(ids))
	}
	names := entryNames(t, filepath.Join(load(t, "a").DataDir()))
	if !slices.Contains(names, "eula.txt") {
		t.Errorf("eula.txt がない: %v", names)
	}
}
