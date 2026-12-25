package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/pithos-day/mcfleet/internal/rcon"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// StopResult は停止の結果。
type StopResult struct {
	Already  bool `json:"alreadyStopped"`
	Orphaned bool `json:"wasOrphaned"`
}

// Stop はサーバーを安全に止め、プロセスが終わるまで待つ。
func Stop(ctx context.Context, name string, progress Progress) (StopResult, error) {
	var result StopResult
	srv, err := server.Load(name)
	if err != nil {
		return result, err
	}
	held, err := lock(ctx, srv, progress) // バックアップの途中で止めない
	if err != nil {
		return result, err
	}
	defer held.Release()
	status, err := Inspect(ctx, srv, false)
	if err != nil {
		return result, err
	}
	switch status.State {
	case StateStopped, StateCrashed:
		result.Already = true
		return result, finishStaleRun(srv, status)
	case StateOrphaned:
		result.Orphaned = true
		progress("%s: 監視プロセスが落ちているので、RCON で直接止めます", name)
		return result, stopOrphan(ctx, srv, status.Run)
	case StateUnresponsive:
		return result, errors.New("監視プロセスが応答しません。mcfleet kill で強制終了できます")
	}
	progress("%s: 停止しています", name)
	conn, err := connect(ctx, srv, status.Run)
	if err != nil {
		return result, err
	}
	defer conn.Close()
	if err := conn.Stop(ctx); err != nil {
		return result, err
	}
	return result, waitSupervisorExit(ctx, srv)
}

// waitSupervisorExit は、監視プロセスが後片付けを終えるまで待つ。
func waitSupervisorExit(ctx context.Context, srv server.Server) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	held, err := srv.LockSupervisor(ctx)
	if err != nil {
		return errors.New("監視プロセスが終わりません")
	}
	held.Release()
	return nil
}

func waitProcessExit(ctx context.Context, process *sys.ProcessID, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for process.Alive() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
}

func stopOrphan(ctx context.Context, srv server.Server, run *server.Run) error {
	timeout := time.Duration(run.Settings.Server.StopTimeoutSec) * time.Second
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := rcon.Dial(dialCtx, server.Address(srv.Ports.RCON), srv.RCONPassword)
	if err != nil {
		return fmt.Errorf("%w。mcfleet kill で強制終了できます", err)
	}
	defer client.Close()
	client.Exec(dialCtx, "stop") // 返答の前に切断されることもあるので、終了したかどうかで判断する
	if !waitProcessExit(ctx, run.Process, timeout) {
		return fmt.Errorf("%v 以内に停止しませんでした。mcfleet kill で強制終了できます", timeout)
	}
	return srv.FinishRun(run, server.EndStopped, "監視プロセスが落ちていたので、mcfleet stop が直接止めた")
}

// Kill は、応答しないサーバーを強制終了する。保存していない変更は失われる。
// ほかの操作が終わらないときにも使えるよう、サーバーのロックは取らない。
func Kill(ctx context.Context, srv server.Server) error {
	status, err := Inspect(ctx, srv, false)
	if err != nil {
		return err
	}
	switch status.State {
	case StateStopped, StateCrashed:
		return fmt.Errorf("サーバーは動いていません（%s）", status.State)
	case StateOrphaned:
		return killDirectly(ctx, srv, status.Run)
	case StateUnresponsive:
		if status.Run == nil {
			return supervisor.ErrUnreachable
		}
		// 監視プロセスも止まっているので、両方を終わらせる
		if err := status.Run.Supervisor.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		if err := waitSupervisorExit(ctx, srv); err != nil {
			return err
		}
		return killDirectly(ctx, srv, status.Run)
	}
	conn, err := connect(ctx, srv, status.Run)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Kill(ctx); err != nil {
		return err
	}
	return waitSupervisorExit(ctx, srv)
}

func killDirectly(ctx context.Context, srv server.Server, run *server.Run) error {
	if run == nil || run.Process == nil {
		return supervisor.ErrUnreachable
	}
	if err := run.Process.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	if !waitProcessExit(ctx, run.Process, 10*time.Second) {
		return fmt.Errorf("PID %d が終了しません", run.Process.PID)
	}
	return srv.FinishRun(run, server.EndKilled, "監視プロセスを通さずに強制終了した")
}
