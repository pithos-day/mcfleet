package fleet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Progress は途中経過の表示先。
type Progress = mcversion.Progress

func socketPath(srv server.Server) string { return sys.SocketPath(srv.ID) }

// lock は、同じサーバーへの操作が終わるのを待ってからロックを取る。
func lock(ctx context.Context, srv server.Server, progress Progress) (*sys.Lock, error) {
	return srv.Lock(ctx, func() { progress("%s: ほかの操作が終わるのを待っています", srv.Name) })
}

// StartResult は起動の結果。
type StartResult struct {
	Already  bool     `json:"alreadyRunning"`
	RunID    string   `json:"runId"`
	Port     int      `json:"port"`
	Warnings []string `json:"warnings"`
}

// Start はサーバーを起動し、準備が終わるまで待つ。force なら、メモリの不足を無視する。
func Start(ctx context.Context, name string, cfg config.Config, force bool, progress Progress) (StartResult, error) {
	srv, err := server.Load(name)
	if err != nil {
		return StartResult{}, err
	}
	already, err := launch(ctx, srv, cfg, force, progress)
	if err != nil {
		return StartResult{}, err
	}
	// 準備を待っている間も stop できるよう、ここではロックを持たない
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Start.TimeoutSec)*time.Second)
	defer cancel()
	if err := waitReady(ctx, srv); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%d 秒以内に準備が終わりませんでした。サーバーは動いたままです（mcfleet logs %s で確認）", cfg.Start.TimeoutSec, name)
		}
		return StartResult{}, err
	}
	run, err := srv.LatestRun()
	if err != nil {
		return StartResult{}, err
	}
	result := StartResult{Already: already, RunID: run.ID, Port: srv.Ports.Game, Warnings: run.Warnings}
	if closed, err := srv.NobodyCanJoin(); err == nil && closed {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"ホワイトリストが有効で、誰も登録されていないので、参加できません。mcfleet exec %s -- whitelist add <プレイヤー名> で登録できます", name))
	}
	return result, nil
}

func waitReady(ctx context.Context, srv server.Server) error {
	conn, err := connect(ctx, srv, nil)
	if err != nil {
		// 監視プロセスが先に終わっていれば、その理由を示す
		if ended := endedEarly(srv); ended != nil {
			return ended
		}
		return err
	}
	defer conn.Close()
	return conn.WaitReady(ctx)
}

// endedEarly は、最後の起動回が既に終わっていれば、その終わり方を示すエラーを返す。
func endedEarly(srv server.Server) error {
	run, err := srv.LatestRun()
	if err != nil || run == nil || run.EndedAt == nil {
		return nil
	}
	return errors.New("準備が終わる前に終了しました。" + supervisor.DescribeEnd(*run))
}

// launch は、監視プロセスを立ち上げ、Java が起動したところまで見届ける。
func launch(ctx context.Context, srv server.Server, cfg config.Config, force bool, progress Progress) (already bool, err error) {
	held, err := lock(ctx, srv, progress)
	if err != nil {
		return false, err
	}
	defer held.Release()

	status, err := Inspect(ctx, srv, false)
	if err != nil {
		return false, err
	}
	switch status.State {
	case StateStarting, StateRunning:
		return true, nil
	case StateOrphaned:
		return false, errors.New("監視プロセスが落ちて、Java だけが残っています（orphaned）。先に mcfleet stop で止めてください")
	case StateStopped, StateCrashed:
	default:
		return false, fmt.Errorf("起動できる状態ではありません（%s）", status.State)
	}
	if err := finishStaleRun(srv, status); err != nil {
		return false, err
	}

	settings, err := srv.Settings()
	if err != nil {
		return false, err
	}
	version, err := mcversion.Ensure(ctx, settings.Server.Version, cfg, progress)
	if err != nil {
		return false, err
	}
	if _, err := mcversion.SelectJava(cfg, version.JavaMajor); err != nil {
		return false, err
	}
	for _, port := range []int{srv.Ports.Game, srv.Ports.RCON} {
		if !server.PortFree(port) {
			return false, fmt.Errorf("ポート %d は、ほかのプロセスが使っています", port)
		}
	}
	// 同時に起動しても、互いの見込みを数え落とさないよう、メモリの確認から Java の起動までを1台ずつ行う
	return false, sys.WithLock(ctx, "admission", func() error {
		if !force {
			if err := checkMemory(srv, settings, cfg); err != nil {
				return err
			}
		}
		progress("%s: 起動しています", srv.Name)
		return spawn(ctx, srv)
	})
}

// finishStaleRun は、監視プロセスと Java の両方が落ちて終了を記録できなかった起動回を、異常終了として記録する。
func finishStaleRun(srv server.Server, status Status) error {
	if status.State != StateCrashed {
		return nil
	}
	return srv.FinishRun(status.Run, server.EndCrashed, "監視プロセスも終了したため、終了時の記録がない")
}

// checkMemory は、動いているサーバーが上限まで使う分も見込んで、起動できるかを確かめる。
func checkMemory(srv server.Server, settings server.Settings, cfg config.Config) error {
	overhead, err := sys.ParseSize(cfg.Memory.Overhead)
	if err != nil {
		return err
	}
	available, err := sys.MemAvailable()
	if err != nil {
		return err
	}
	servers, err := server.LoadAll()
	if err != nil {
		return err
	}
	var growth int64
	for _, other := range servers {
		run, err := other.LatestRun()
		if err != nil || other.ID == srv.ID || !run.ProcessAlive() {
			continue
		}
		_, used := run.Process.Usage()
		growth += max(run.Settings.Server.HeapMax()+overhead-used, 0)
	}
	need := settings.Server.HeapMax() + overhead
	if need+growth <= available {
		return nil
	}
	return fmt.Errorf(`メモリが足りません
  使えるメモリ: %s
  動いているサーバーが、これから使う見込み: %s
  このサーバーの見込み: %s
  --force を付けると、この確認を省いて起動します`,
		sys.FormatBytes(available), sys.FormatBytes(growth), sys.FormatBytes(need))
}

// spawn は監視プロセスを切り離して起動する。端末を閉じても動き続ける。
func spawn(ctx context.Context, srv server.Server) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logFile, err := os.OpenFile(srv.SupervisorLog(), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	offset, err := logFile.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	began := time.Now()
	cmd := exec.Command(self, supervisor.Arg, srv.Name, srv.ID)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("監視プロセスを起動できません: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	for {
		select {
		case <-exited:
			// Java がすぐに落ちると、つなぐ前に監視プロセスも終わっている
			if run, err := srv.LatestRun(); err == nil && run != nil && run.StartedAt.After(began) {
				if ended := endedEarly(srv); ended != nil {
					return ended
				}
			}
			message, _ := io.ReadAll(io.NewSectionReader(logFile, offset, 1<<16))
			return fmt.Errorf("監視プロセスが終了しました:\n%s", strings.TrimSpace(string(message)))
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
		if conn, err := supervisor.Connect(socketPath(srv)); err == nil {
			status, err := conn.Status(ctx, false)
			conn.Close()
			if err == nil && (status.Process != nil || status.State == supervisor.StateFinished) {
				return nil
			}
		}
	}
}
