package sys

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lock は flock によるロック。持ち主が異常終了してもカーネルが解放するので、古いロックは残らない。
type Lock struct{ file *os.File }

func (l *Lock) Release() { l.file.Close() }

// TryLock は、ほかで使われていれば nil を返す。
func TryLock(name string) (*Lock, error) { return tryLock(name, syscall.LOCK_EX) }

// IsLocked は、誰かがロックを持っているかを返す。
// 共有ロックで確かめるので、同時に確かめているほかのプロセスを、持ち主と取り違えない。
func IsLocked(name string) (bool, error) {
	lock, err := tryLock(name, syscall.LOCK_SH)
	if lock != nil {
		lock.Release()
	}
	return lock == nil, err
}

func tryLock(name string, kind int) (*Lock, error) {
	if err := os.MkdirAll(locksDir(), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(locksDir(), name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(file.Fd()), kind|syscall.LOCK_NB)
	if err == nil {
		return &Lock{file}, nil
	}
	file.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	}
	return nil, fmt.Errorf("ロック %s を取得できません: %w", name, err)
}

// WaitLock はロックが取れるまで待つ。onWait は、すぐに取れなかったときに1度だけ呼ぶ（nil でもよい）。
func WaitLock(ctx context.Context, name string, onWait func()) (*Lock, error) {
	for waiting := false; ; {
		lock, err := TryLock(name)
		if lock != nil || err != nil {
			return lock, err
		}
		if !waiting && onWait != nil {
			onWait()
		}
		waiting = true
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("ほかの mcfleet の処理が終わるのを待っていましたが、中断しました: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// WithLock はロックを持っている間だけ action を実行する。
func WithLock(ctx context.Context, name string, action func() error) error {
	lock, err := WaitLock(ctx, name, nil)
	if err != nil {
		return err
	}
	defer lock.Release()
	return action()
}
