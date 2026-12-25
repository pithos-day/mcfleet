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
	status, err := Inspect(ctx, srv, false)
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
			if sys.Exists(server.Dir(name)) {
				return fmt.Errorf(`サーバー "%s" は既にあります`, name)
			}
			if err := moveBackups(srv.Name, name); err != nil {
				return err
			}
			return os.Rename(srv.Dir(), server.Dir(name))
		})
	})
}

// Remove はサーバーを削除する。バックアップは残す。
func Remove(ctx context.Context, srv server.Server, progress Progress) error {
	return withStopped(ctx, srv, progress, func() error {
		// 消している途中のフォルダがサーバーとして見えないよう、先に名前を変える
		doomed := sys.TempSibling(srv.Dir())
		if err := os.Rename(srv.Dir(), doomed); err != nil {
			return err
		}
		if err := os.RemoveAll(doomed); err != nil {
			return err
		}
		if err := os.Remove(socketPath(srv)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}
