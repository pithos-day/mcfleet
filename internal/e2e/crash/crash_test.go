package crash

import (
	"strings"
	"syscall"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func TestJavaKilled(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	e2e.LatestRun(t, "a").Process.Signal(syscall.SIGKILL)
	e2e.Eventually(t, "crashed", func() bool { return e2e.State(t, "a") == fleet.StateCrashed })
	run := e2e.LatestRun(t, "a")
	if run.EndReason != server.EndCrashed || run.Signal != "killed" || len(run.LastLines) == 0 {
		t.Errorf("異常終了の記録が正しくない: %+v", run)
	}
	if out := f.Must("doctor"); !strings.Contains(out, "異常終了しました") {
		t.Errorf("doctor が異常終了を示さない:\n%s", out)
	}
	f.Must("start", "a") // 異常終了の後も、起動し直せる
	e2e.Eventually(t, "running", func() bool { return e2e.State(t, "a") == fleet.StateRunning })
}

func TestCrashExitCode(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	f.Run("exec", "a", "--", "crash")
	e2e.Eventually(t, "crashed", func() bool { return e2e.State(t, "a") == fleet.StateCrashed })
	run := e2e.LatestRun(t, "a")
	if run.ExitCode == nil || *run.ExitCode != 3 || !strings.Contains(strings.Join(run.LastLines, "\n"), "unexpected exception") {
		t.Errorf("終了コードと最後のログが残っていない: %+v", run)
	}
}

func TestOrphan(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "o", "--count", "2")
	f.Must("start", "--all")
	for _, name := range []string{"o-1", "o-2"} {
		e2e.LatestRun(t, name).Supervisor.Signal(syscall.SIGKILL)
		e2e.Eventually(t, "orphaned", func() bool { return e2e.State(t, name) == fleet.StateOrphaned })
	}
	if out := f.Run("doctor"); out.Code == 0 || !strings.Contains(out.Stdout, "Java だけが残っています") {
		t.Errorf("doctor が孤立を示さない:\n%s", out.Stdout)
	}
	f.Fails("orphaned", "start", "o-1")
	f.Fails("orphaned", "exec", "o-1", "--", "seed")
	f.Fails("動いています", "remove", "o-1", "--yes")

	f.Must("stop", "o-1")
	e2e.WantState(t, "o-1", fleet.StateStopped)
	if run := e2e.LatestRun(t, "o-1"); run.ProcessAlive() || run.EndReason != server.EndStopped || run.Note == "" {
		t.Errorf("孤立したサーバーの停止が正しくない: %+v", run)
	}
	f.Must("kill", "o-2", "--yes")
	if run := e2e.LatestRun(t, "o-2"); run.ProcessAlive() || run.EndReason != server.EndKilled {
		t.Errorf("孤立したサーバーの強制終了が正しくない: %+v", run)
	}
	f.Must("start", "o-1")
}

// マシンの電源が落ちたときのように、両方が同時に終わった場合。
func TestBothKilled(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	first := e2e.LatestRun(t, "a")
	first.Supervisor.Signal(syscall.SIGKILL)
	first.Process.Signal(syscall.SIGKILL)
	e2e.Eventually(t, "crashed", func() bool { return e2e.State(t, "a") == fleet.StateCrashed })
	f.Must("start", "a")
	run, err := e2e.Load(t, "a").LoadRun(first.ID)
	if err != nil || run.EndReason != server.EndCrashed || run.EndedAt == nil {
		t.Errorf("終了を記録できなかった起動回が、そのまま残っている: %+v, %v", run, err)
	}
}

func TestPIDReuse(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	f.Must("stop", "a")
	srv, run := e2e.Load(t, "a"), e2e.LatestRun(t, "a")
	// 終わった Java の PID を、別のプロセス（ここではテスト自身）が使っている状態を作る
	run.EndedAt, run.EndReason = nil, ""
	run.Process.PID = syscall.Getpid()
	if err := srv.SaveRun(*run); err != nil {
		t.Fatal(err)
	}
	e2e.WantState(t, "a", fleet.StateCrashed)
	f.Fails("動いていません", "kill", "a", "--yes")
}

func TestUnresponsiveSupervisor(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	run := e2e.LatestRun(t, "a")
	run.Supervisor.Signal(syscall.SIGSTOP)
	f.Fails("応答しません", "stop", "a")
	f.Must("kill", "a", "--yes")
	if run.ProcessAlive() || run.Supervisor.Alive() {
		t.Error("強制終了した後もプロセスが残っている")
	}
	e2e.WantState(t, "a", fleet.StateStopped)
}

func TestAutoRestart(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--set", "restart.policy=on-failure", "--set", "restart.max_retries=1",
		"--set", `java_args=["-Dfake.crashAfter=1"]`)
	f.Run("start", "a")
	e2e.Eventually(t, "crashed", func() bool { return e2e.State(t, "a") == fleet.StateCrashed })
	if ids, _ := e2e.Load(t, "a").RunIDs(); len(ids) != 2 {
		t.Errorf("%d 回起動した。期待は、最初の1回と再起動の1回", len(ids))
	}
}
