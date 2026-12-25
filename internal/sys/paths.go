// Package sys は、保存先、ファイルの書き込み、ロック、プロセスの確認など、OS に近い処理をまとめる。
package sys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const app = "mcfleet"

// xdgBase は XDG の環境変数を読む。相対パスは無視すると仕様で決まっている。
func xdgBase(name, fallback string) string {
	if dir := os.Getenv(name); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(homeDir(), fallback)
}

func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/"
	}
	return home
}

func ConfigDir() string  { return filepath.Join(xdgBase("XDG_CONFIG_HOME", ".config"), app) }
func DataDir() string    { return filepath.Join(xdgBase("XDG_DATA_HOME", ".local/share"), app) }
func ConfigFile() string { return filepath.Join(ConfigDir(), "config.toml") }
func JarsDir() string    { return filepath.Join(DataDir(), "jars") }
func PluginsDir() string { return filepath.Join(DataDir(), "plugins") }
func BundlerDir() string { return filepath.Join(DataDir(), "bundler") }
func ServersDir() string { return filepath.Join(DataDir(), "servers") }
func BackupsDir() string { return filepath.Join(DataDir(), "backups") }

// ArchivesDir は、削除したサーバーの記録を置くフォルダを返す。
func ArchivesDir() string { return filepath.Join(DataDir(), "archives") }

func locksDir() string { return filepath.Join(DataDir(), ".locks") }

// RuntimeDir はソケットを置くフォルダを返す。
func RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
		return filepath.Join(dir, app)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", app, os.Getuid()))
}

func SocketPath(serverID string) string { return filepath.Join(RuntimeDir(), serverID+".sock") }

// ExpandHome は先頭の ~ をホームディレクトリに直す。
func ExpandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir(), path[1:])
	}
	return path
}
