package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/pithos-day/mcfleet/internal/sys"
)

// sessionLock は Minecraft がワールドを開いている間ロックするファイル。コピーしても意味がない。
const sessionLock = "session.lock"

// WorldInUse は、どれかのプロセスがワールドを開いているかを返す。
func WorldInUse(world string) (bool, error) {
	info, err := os.Stat(filepath.Join(world, sessionLock))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	locks, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false, err
	}
	inode := strconv.FormatUint(info.Sys().(*syscall.Stat_t).Ino, 10)
	for line := range strings.Lines(string(locks)) {
		// 1: POSIX ADVISORY WRITE <pid> <主>:<副>:<inode> <開始> <終了>
		for _, field := range strings.Fields(line) {
			if parts := strings.Split(field, ":"); len(parts) == 3 && parts[2] == inode {
				return true, nil
			}
		}
	}
	return false, nil
}

// DirSize はフォルダの中のファイルの合計（バイト）を返す。
func DirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			var info fs.FileInfo
			if info, err = entry.Info(); err == nil {
				total += info.Size()
			}
		}
		// 動いているサーバーの一時ファイルは、一覧を取った後に消えることがある
		if errors.Is(err, fs.ErrNotExist) && path != dir {
			return nil
		}
		return err
	})
	return total, err
}

// diskReserve は、コピーの後にも残しておく空き容量。
// ディスクを使い切ると、動いているサーバーの保存も失敗する。
const diskReserve = 1 << 30

// CopyTree はフォルダを複製し、コピーした量（バイト）を返す。target はまだ存在しないこと。
// skip には、除くものを source からの相対パスで挙げる。
func CopyTree(ctx context.Context, source, target string, skip ...string) (int64, error) {
	size, err := DirSize(source)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(target), &disk); err != nil {
		return 0, err
	}
	free := int64(disk.Bavail) * disk.Bsize
	if size+diskReserve > free {
		return 0, fmt.Errorf("空き容量が足りません（コピーする量 %s、空き %s、残しておく量 %s）",
			sys.FormatBytes(size), sys.FormatBytes(free), sys.FormatBytes(diskReserve))
	}
	return size, filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if vanished(path, source, err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if slices.Contains(skip, relative) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		err = copyEntry(path, filepath.Join(target, relative), entry)
		if vanished(path, source, err) {
			return nil
		}
		return err
	})
}

// vanished は、コピーの途中で元のファイルが消えたかどうかを返す。
// 動いているサーバーは、一時ファイルを作ってから正規の名前に置き換えることがある。
func vanished(path, source string, err error) bool {
	if path == source || !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	_, statErr := os.Lstat(path)
	return errors.Is(statErr, fs.ErrNotExist)
}

func copyEntry(source, target string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	switch {
	case entry.IsDir():
		return os.Mkdir(target, info.Mode().Perm()|0o700)
	case entry.Type() == fs.ModeSymlink:
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		return os.Symlink(link, target)
	case !entry.Type().IsRegular():
		return fmt.Errorf("%s は通常のファイルではないので、コピーできません", source)
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}

// CopyWorld はワールドを複製する。
func CopyWorld(ctx context.Context, source, target string) (int64, error) {
	return CopyTree(ctx, source, target, sessionLock)
}

// importWorld は既存のワールドを取り込む。使用中なら、壊れたコピーになるので断る。
func importWorld(ctx context.Context, source, target string) error {
	if !sys.Exists(filepath.Join(source, "level.dat")) {
		return fmt.Errorf("%s はワールドのフォルダではありません（level.dat がありません）", source)
	}
	inUse, err := WorldInUse(source)
	if err != nil {
		return err
	}
	if inUse {
		return fmt.Errorf("%s は使用中です。使っているサーバーを止めてから実行してください", source)
	}
	_, err = CopyWorld(ctx, source, target)
	return err
}
