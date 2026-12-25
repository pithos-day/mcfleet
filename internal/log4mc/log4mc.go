// Package log4mc は、記録用プラグイン log4mc の jar を取得する。
package log4mc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/download"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Release は、配布されている jar を確かめるための値。
type Release struct {
	Size   int64
	SHA256 string
}

// Releases は、使える版の一覧。
// GitHub のリリースに添付されたファイルは後から差し替えられるので、中身のハッシュ値をここに固定する。
// 版を足すときは、公開された jar が、そのタグのソースから作ったものと同じかを確かめること。
var Releases = map[string]Release{
	"0.1.0": {107477, "a072b68b5c772f6faa252d3cdbe9b27e1d0f0298947a34c190fae826df2a96dc"},
	"0.2.0": {112062, "ca8fd0917af9f9dc25046a769bde1f58d442c134ce6b728c599201bc2d7dc78a"},
	"0.3.0": {143892, "7f28b3e80931c8cc2c91e162ea7e879a97f8c30004947c9014fdded6beaee5ef"},
}

// BaseURL は、版ごとのフォルダが並ぶ場所。自動テストでは差し替える。
var BaseURL = "https://github.com/pithos-day/log4mc/releases/download"

// FileName は、サーバーの plugins フォルダでの名前にもなる。
const FileName = "log4mc.jar"

func path(version string) string {
	return filepath.Join(sys.PluginsDir(), "log4mc", version, FileName)
}

// IsJar は、log4mc の jar とみなすファイル名かどうかを返す。
func IsJar(name string) bool {
	matched, _ := filepath.Match("log4mc*.jar", name) // 誤りになるのは、パターンの形が悪いときだけ
	return matched
}

// CheckVersion は、使える版かどうかを確かめる。
func CheckVersion(version string) error {
	if _, ok := Releases[version]; ok {
		return nil
	}
	known := strings.Join(slices.Sorted(maps.Keys(Releases)), "、")
	if version == "latest" {
		return fmt.Errorf("中身を確かめた版だけを使うため、latest は指定できません。使える版: %s", known)
	}
	return fmt.Errorf(`"%s" は、この mcfleet で中身を確かめた版ではありません。使える版: %s（自分で用意した jar は plugins で指定できます）`, version, known)
}

// Find は、取得済みの jar の場所を返す。使うたびに、中身が変わっていないことを確かめる。
func Find(version string) (string, error) {
	if err := CheckVersion(version); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path(version))
	if err != nil {
		return "", err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != Releases[version].SHA256 {
		return "", fmt.Errorf("%s: %w", path(version), errAltered)
	}
	return path(version), nil
}

var errAltered = errors.New("取得したときと中身が違います")

// Ensure は、jar を取得する。取得済みなら何もせず、中身が変わっていれば取り直す。
func Ensure(ctx context.Context, version string, progress func(format string, args ...any)) error {
	_, err := Find(version)
	if err == nil || !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errAltered) {
		return err
	}
	release := Releases[version]
	progress("log4mc %s を取得しています（%s）", version, sys.FormatBytes(release.Size))
	if err := os.MkdirAll(filepath.Dir(path(version)), 0o755); err != nil {
		return err
	}
	// 同時に取得しても、それぞれが確かめ終わってから置き換えるので、壊れたものは残らない
	return download.Fetch(ctx, download.File{
		URL: BaseURL + "/v" + version + "/" + FileName, Size: release.Size, Hash: release.SHA256, Algorithm: download.SHA256,
	}, path(version))
}
