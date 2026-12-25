// Package fleet は、CLI から見たサーバーの操作（起動、停止、バックアップなど）をまとめる。
package fleet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
)

// State は、一覧に出すサーバーの状態。
type State string

const (
	StateStopped      State = "stopped"
	StateStarting     State = "starting"
	StateRunning      State = "running"
	StateStopping     State = "stopping"
	StateRestarting   State = "restarting"
	StateCrashed      State = "crashed"      // 予期せず終了した
	StateOrphaned     State = "orphaned"     // 監視プロセスだけが落ちて、Java が残っている
	StateUnresponsive State = "unresponsive" // 監視プロセスはあるが、応答しない
)

// Active は、Java か監視プロセスが動いている（動いている可能性がある）状態かを返す。
func (s State) Active() bool { return s != StateStopped && s != StateCrashed }

type Status struct {
	State   State               `json:"state"`
	Run     *server.Run         `json:"-"` // 最後の起動回。起動したことがなければ nil
	Players *supervisor.Players `json:"players"`
}

// Inspect はサーバーの今の状態を調べる。記録は書き換えない。
func Inspect(ctx context.Context, srv server.Server) (Status, error) {
	return inspect(ctx, srv, false)
}

// InspectWithPlayers は、参加しているプレイヤーも調べる。サーバーが重いと、その分だけ待つ。
func InspectWithPlayers(ctx context.Context, srv server.Server) (Status, error) {
	return inspect(ctx, srv, true)
}

func inspect(ctx context.Context, srv server.Server, withPlayers bool) (Status, error) {
	run, err := srv.LatestRun()
	if err != nil {
		return Status{}, err
	}
	supervised, err := srv.SupervisorRunning()
	if err != nil {
		return Status{}, err
	}
	if supervised {
		return askSupervisor(ctx, srv, run, withPlayers)
	}
	status := Status{State: StateStopped, Run: run}
	switch {
	case run == nil:
	case run.ProcessAlive():
		status.State = StateOrphaned
	case run.EndedAt == nil || run.EndReason == server.EndCrashed:
		status.State = StateCrashed
	}
	return status, nil
}

func askSupervisor(ctx context.Context, srv server.Server, run *server.Run, withPlayers bool) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := connect(ctx, srv, run)
	if err != nil {
		// 終わる直前か、応答しないかのどちらか。もう一度見れば区別できる
		if running, lockErr := srv.SupervisorRunning(); lockErr == nil && !running {
			return inspect(ctx, srv, withPlayers)
		}
		return Status{State: StateUnresponsive, Run: run}, nil
	}
	defer conn.Close()
	answer, err := conn.Status(ctx, withPlayers)
	if err != nil {
		return Status{State: StateUnresponsive, Run: run}, nil
	}
	if latest, err := srv.LatestRun(); err == nil {
		run = latest
	}
	state := State(answer.State)
	if answer.State == supervisor.StateFinished {
		state = StateStopping
	}
	return Status{State: state, Run: run, Players: answer.Players}, nil
}

// connect は監視プロセスにつなぐ。起動した直後はソケットがまだないので、少し待つ。
// XDG_RUNTIME_DIR の違う環境で起動されたときのために、起動回に記録したパスも試す。
func connect(ctx context.Context, srv server.Server, run *server.Run) (*supervisor.Conn, error) {
	paths := []string{socketPath(srv)}
	if run != nil && run.EndedAt == nil && run.Socket != "" && run.Socket != paths[0] {
		paths = append(paths, run.Socket)
	}
	var lastErr error
	for range 20 {
		for _, path := range paths {
			conn, err := supervisor.Connect(path)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(lastErr, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// connectRunning は、監視プロセスのある、動いているサーバーにつなぐ。
func connectRunning(ctx context.Context, srv server.Server) (*supervisor.Conn, error) {
	status, err := Inspect(ctx, srv)
	if err != nil {
		return nil, err
	}
	switch status.State {
	case StateStopped, StateCrashed:
		return nil, fmt.Errorf("サーバーが動いていません（%s）", status.State)
	case StateOrphaned:
		return nil, errors.New("監視プロセスが落ちています（orphaned）。mcfleet stop で止めてから、起動し直してください")
	}
	return connect(ctx, srv, status.Run)
}

// Exec はコマンドを送り、返答を返す。
func Exec(ctx context.Context, srv server.Server, command string) (string, error) {
	conn, err := connectRunning(ctx, srv)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return conn.Exec(ctx, command)
}
