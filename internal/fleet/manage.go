package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// withStopped は、サーバーが止まっていることを確かめ、その間は起動できないようにして action を行う。
func withStopped(ctx context.Context, srv server.Server, progress Progress, action func() error) error {
	held, err := lock(ctx, srv, progress)
	if err != nil {
		return err
	}
	defer held.Release()
	status, err := Inspect(ctx, srv)
	if err != nil {
		return err
	}
	if status.State.Active() {
		return fmt.Errorf("サーバーが動いています（%s）。先に mcfleet stop で止めてください", status.State)
	}
	if err := finishStaleRun(srv, status); err != nil {
		return err
	}
	return action()
}

// Rename は名前を変える。ID は変わらないので、記録とのつながりは保たれる。
func Rename(ctx context.Context, srv server.Server, name string, progress Progress) error {
	if err := server.CheckName(name); err != nil {
		return err
	}
	return withStopped(ctx, srv, progress, func() error {
		return server.WithRegistry(ctx, func() error {
			if err := server.CheckUnused(name); err != nil {
				return err
			}
			if err := moveBackups(srv.Name, name); err != nil {
				return err
			}
			return os.Rename(srv.Dir(), server.Dir(name))
		})
	})
}

// SetPort はゲームのポートを変える。RCON のポートは変えない。
func SetPort(ctx context.Context, srv server.Server, port int, progress Progress) error {
	if srv.Ports.Game == port {
		return nil
	}
	return withStopped(ctx, srv, progress, func() error { return srv.SetGamePort(ctx, port) })
}

// Remove はサーバーを、起動回の記録ごと削除する。バックアップは残す。
func Remove(ctx context.Context, srv server.Server, progress Progress) error {
	return withStopped(ctx, srv, progress, func() error { return removeFiles(srv) })
}

// RemoveKeepingRecords は、起動回の記録を残してサーバーを削除し、残した起動回の数を返す。
func RemoveKeepingRecords(ctx context.Context, srv server.Server, progress Progress) (kept int, err error) {
	err = withStopped(ctx, srv, progress, func() error {
		if kept, err = srv.ArchiveRuns(); err != nil {
			return fmt.Errorf("記録を移せないので、削除を中止しました: %w", err)
		}
		return removeFiles(srv)
	})
	return kept, err
}

func removeFiles(srv server.Server) error {
	if err := sys.RemoveDir(srv.Dir()); err != nil {
		return err
	}
	if err := os.Remove(socketPath(srv)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
