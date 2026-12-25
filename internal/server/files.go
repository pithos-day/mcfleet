package server

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/pithos-day/mcfleet/internal/log4mc"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/presets"
)

func pluginsDir(data string) string { return filepath.Join(data, "plugins") }

// CheckFiles は、プラグインとファイルの元がそろっているかを確かめる。
func CheckFiles(settings preset.Server) error {
	for _, path := range settings.Plugins {
		if err := CheckPlugin(sys.ExpandHome(path)); err != nil {
			return fmt.Errorf("plugins: %s: %w", path, err)
		}
	}
	for target, path := range settings.Files {
		if _, builtin, err := presets.File(path); builtin {
			if err != nil {
				return fmt.Errorf("files.%s: %w", target, err)
			}
			continue
		}
		if _, err := os.Stat(sys.ExpandHome(path)); err != nil {
			return fmt.Errorf("files.%s: %w", target, err)
		}
	}
	return nil
}

// CheckPlugin は、Paper のプラグインの jar かどうかを確かめる。
func CheckPlugin(path string) error {
	archive, err := zip.OpenReader(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("ファイルがありません")
	}
	if err != nil {
		return fmt.Errorf("jar として読めません: %w", err)
	}
	defer archive.Close()
	if !slices.ContainsFunc(archive.File, func(file *zip.File) bool {
		return file.Name == "plugin.yml" || file.Name == "paper-plugin.yml"
	}) {
		return errors.New("プラグインではありません（plugin.yml も paper-plugin.yml もありません）")
	}
	return nil
}

// InstallFiles は、プラグインとファイルを作業フォルダに入れる。既にあるものは置き換える。
// log4mc は、先に log4mc.Ensure で取得しておくこと。
func InstallFiles(ctx context.Context, data string, settings preset.Server) error {
	if err := CheckFiles(settings); err != nil {
		return err
	}
	for target, path := range settings.Files {
		if err := installFile(ctx, path, filepath.Join(data, target)); err != nil {
			return fmt.Errorf("files.%s: %w", target, err)
		}
	}
	sources := slices.Clone(settings.Plugins)
	if settings.Log4mc != "" {
		jar, err := log4mc.Find(settings.Log4mc)
		if err != nil {
			return fmt.Errorf("log4mc: %w", err)
		}
		sources = append(sources, jar)
	}
	for _, path := range sources {
		source := sys.ExpandHome(path)
		if err := overlay(ctx, source, filepath.Join(pluginsDir(data), filepath.Base(source))); err != nil {
			return fmt.Errorf("plugins: %w", err)
		}
	}
	return nil
}

func installFile(ctx context.Context, source, target string) error {
	data, builtin, err := presets.File(source)
	if err != nil {
		return err
	}
	if builtin {
		return writeFile(bytes.NewReader(data), target, 0o644)
	}
	return overlay(ctx, sys.ExpandHome(source), target)
}

// pluginNames は、mcfleet が plugins フォルダに入れる jar の名前を返す。
func pluginNames(settings preset.Server) []string {
	var names []string
	for _, path := range settings.Plugins {
		names = append(names, filepath.Base(path))
	}
	if settings.Log4mc != "" {
		names = append(names, log4mc.FileName)
	}
	return names
}

// RemoveStalePlugins は、プリセットから外れたプラグインの jar を消す。設定やデータのフォルダは残す。
// mcfleet が入れたものだけを消し、利用者が自分で置いた jar には触れない。
func RemoveStalePlugins(data string, before, after preset.Server) error {
	kept := pluginNames(after)
	for _, name := range pluginNames(before) {
		if slices.Contains(kept, name) {
			continue
		}
		if err := os.Remove(filepath.Join(pluginsDir(data), name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// overlay は、ファイルかフォルダを target に重ねる。target だけにあるファイルは残す。
func overlay(ctx context.Context, source, target string) error {
	source, err := filepath.EvalSymlinks(source) // WalkDir は、リンクの先のフォルダには入らない
	if err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		info, err := os.Stat(path) // 元がシンボリックリンクなら、指している先の中身を入れる
		if err != nil {
			return err
		}
		if info.IsDir() {
			if !entry.IsDir() && path != source {
				return fmt.Errorf("%s: フォルダへのシンボリックリンクは入れられません", path)
			}
			return os.MkdirAll(destination, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s は通常のファイルではありません", path)
		}
		return replaceFile(path, destination, info.Mode().Perm())
	})
}

func replaceFile(source, target string, mode fs.FileMode) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFile(in, target, mode)
}

// writeFile は、書き終わってから置き換える。動いているサーバーが開いている jar を壊さないため。
func writeFile(in io.Reader, target string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	temp := sys.TempSibling(target)
	defer os.Remove(temp) // 置き換えに成功した後は、もう存在しない
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	return os.Rename(temp, target)
}
