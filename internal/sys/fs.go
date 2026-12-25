package sys

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// TempPrefix は作りかけのファイルやフォルダに付ける。doctor が残骸を見つける目印にもなる。
const TempPrefix = ".tmp-"

// RandomHex は n バイトの乱数を16進数で返す。
func RandomHex(n int) string {
	buf := make([]byte, n)
	rand.Read(buf) // crypto/rand.Read は失敗しない（Go 1.24 以降）
	return hex.EncodeToString(buf)
}

// TempSibling は path と同じフォルダに置く、一時的な名前を返す。
func TempSibling(path string) string {
	return filepath.Join(filepath.Dir(path), TempPrefix+filepath.Base(path)+"-"+RandomHex(4))
}

// WriteFileAtomic は一時ファイルに書いてから置き換え、書きかけの状態を見せない。
func WriteFileAtomic(path string, data []byte, mode fs.FileMode) error {
	temp := TempSibling(path)
	if err := os.WriteFile(temp, data, mode); err != nil {
		os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return err
	}
	return nil
}

func WriteJSON(path string, value any, mode fs.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, append(data, '\n'), mode)
}

func ReadJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("%s を JSON として読めません: %w", path, err)
	}
	return nil
}

// DiskFree は、path のあるディスクに、一般の利用者が書き込める空き容量（バイト）を返す。
func DiskFree(path string) (int64, error) {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(path, &disk); err != nil {
		return 0, err
	}
	return int64(disk.Bavail) * disk.Bsize, nil
}

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// RemoveDir は、先に一時的な名前へ変えてから消す。途中で落ちても、中身の欠けたフォルダが元の名前で残らない。
func RemoveDir(path string) error {
	doomed := TempSibling(path)
	if err := os.Rename(path, doomed); err != nil {
		return err
	}
	return os.RemoveAll(doomed)
}

// ListDirs は直下のフォルダ名を名前順に返す。隠しフォルダ（一時フォルダを含む）は除く。
func ListDirs(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}
