// Package config は config.toml を読み書きする。
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/pithos-day/mcfleet/internal/schema"
	"github.com/pithos-day/mcfleet/internal/sys"
)

type Config struct {
	EULA bool `json:"eula"`
	// DefaultPreset は、create で --preset を省いたときに使うサーバー用プリセット。空なら組み込みの既定。
	DefaultPreset string `json:"default_preset"`

	Ports  Ports  `json:"ports"`
	Java   Java   `json:"java"`
	Start  Start  `json:"start"`
	Memory Memory `json:"memory"`
	Backup Backup `json:"backup"`
}

type Ports struct {
	Min     int   `json:"min"`
	Max     int   `json:"max"`
	Exclude []int `json:"exclude"`
}

type Java struct {
	Search []string `json:"search"`
}

type Start struct {
	Concurrency int `json:"concurrency"`
	TimeoutSec  int `json:"timeout_sec"`
}

type Memory struct {
	Overhead string `json:"overhead"`
}

type Backup struct {
	Keep int `json:"keep"`
}

// MinPort と MaxPort は、サーバーに使えるポートの範囲。
const (
	MinPort = 1024
	MaxPort = 65535
)

// ReservedPorts は Minecraft の既定のポートと、作者のほかのツールが使うポート。
// 設定にかかわらず、自動では割り当てない。利用者が番号を指定したときは使える。
var ReservedPorts = []int{25565, 25602, 25603, 25604, 4960}

func defaults() Config {
	return Config{
		Ports:  Ports{Min: 25700, Max: 25999},
		Java:   Java{Search: []string{"~/.jdks", "/usr/lib/jvm"}},
		Start:  Start{Concurrency: 2, TimeoutSec: 300},
		Memory: Memory{Overhead: "512M"},
		Backup: Backup{Keep: 5},
	}
}

func size(value any) (any, error) {
	text, _ := value.(string)
	if _, err := sys.ParseSize(text); err != nil {
		return nil, err
	}
	return text, nil
}

var shape = schema.Shape{
	"eula":           schema.Bool,
	"default_preset": schema.String,
	"ports": schema.Sub(schema.Shape{
		"min":     schema.Int(MinPort, MaxPort),
		"max":     schema.Int(MinPort, MaxPort),
		"exclude": schema.List(schema.Int(1, 65535)),
	}),
	"java": schema.Sub(schema.Shape{"search": schema.List(schema.String)}),
	"start": schema.Sub(schema.Shape{
		"concurrency": schema.Int(1, 64),
		"timeout_sec": schema.Int(1, 86400),
	}),
	"memory": schema.Sub(schema.Shape{"overhead": size}),
	"backup": schema.Sub(schema.Shape{"keep": schema.Int(1, 10000)}),
}

// Load は設定を読む。ファイルがなければ既定値を返す。
func Load() (Config, error) {
	config := defaults()
	path := sys.ConfigFile()
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	table, err := schema.Parse(string(text), path)
	if err != nil {
		return config, err
	}
	table, err = schema.Validate(table, shape, path)
	if err != nil {
		return config, err
	}
	if err := schema.Decode(table, &config); err != nil {
		return config, fmt.Errorf("%s: %w", path, err)
	}
	if config.Ports.Min > config.Ports.Max {
		return config, fmt.Errorf("%s: ports: min は max 以下で指定してください", path)
	}
	return config, nil
}

const template = `# mcfleet の設定。書いていない項目には既定値が使われる。

# default_preset = "default"   # create で --preset を省いたときに使う（mcfleet preset default で変更）

# [ports]
# min = 25700
# max = 25999
# exclude = []

# [java]
# search = ["~/.jdks", "/usr/lib/jvm"]

# [start]
# concurrency = 2      # まとめて起動するときの同時起動数
# timeout_sec = 300    # 準備完了を待つ時間

# [memory]
# overhead = "512M"    # 1台分の見込み = -Xmx + この値

# [backup]
# keep = 5             # サーバーごとに残す世代数
`

// RecordEULA は EULA への同意を記録する。
func RecordEULA(now time.Time) error {
	return setTopLevel("eula", fmt.Sprintf("true  # %s に https://aka.ms/MinecraftEULA へ同意", now.Format(time.RFC3339)))
}

// SetDefaultPreset は、--preset を省いたときに使うプリセットを変える。
func SetDefaultPreset(name string) error {
	return setTopLevel("default_preset", strconv.Quote(name))
}

// setTopLevel は、最上位の項目を1つ書き換える。ほかの内容とコメントは残す。
func setTopLevel(key, value string) error {
	path := sys.ConfigFile()
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		text = []byte(template)
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(sys.ConfigDir(), 0o755); err != nil {
		return err
	}
	old := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(key) + `[ \t]*=.*\n?`)
	// 先頭に置けば、どの表にも入らない
	line := key + " = " + value + "\n"
	return sys.WriteFileAtomic(path, append([]byte(line), old.ReplaceAll(text, nil)...), 0o644)
}
