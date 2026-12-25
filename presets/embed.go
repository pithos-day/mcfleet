// Package presets は組み込みのプリセットと、そこから入れるファイルを持つ。
package presets

import (
	"embed"
	"fmt"
	"strings"
)

//go:embed server/*.toml log/*.toml files
var FS embed.FS

// filePrefix は、[files] で組み込みのファイルを指すときの、パスの先頭。
const filePrefix = "builtin:"

// File は、"builtin:" で始まるパスが指す組み込みのファイルを読む。builtin は、そのようなパスかどうかを表す。
func File(path string) (data []byte, builtin bool, err error) {
	name, builtin := strings.CutPrefix(path, filePrefix)
	if !builtin {
		return nil, false, nil
	}
	if data, err = FS.ReadFile("files/" + name); err != nil {
		return nil, true, fmt.Errorf("%s という組み込みのファイルはありません", path)
	}
	return data, true, nil
}
