// Package presets は組み込みのプリセットを持つ。
package presets

import "embed"

//go:embed server/*.toml log/*.toml
var FS embed.FS
