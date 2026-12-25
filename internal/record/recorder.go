// Package record は、記録用プラグイン log4mc とのファイルの受け渡しと、その記録の取り込み、集計を行う。
// 受け渡しの取り決めは docs/recorder-plugin.md にある。
package record

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Property は、設定ファイルの場所を log4mc に伝えるシステムプロパティ。
const Property = "log4mc.config"

const contractSchema = 1

// recorderConfig は recorder-config.json の中身。
type recorderConfig struct {
	Schema     int             `json:"schema"`
	ServerID   string          `json:"serverId"`
	RunID      string          `json:"runId"`
	OutputDir  string          `json:"outputDir"`
	Spectators bool            `json:"spectators"`
	Events     map[string]bool `json:"events"`
	Samples    struct {
		IntervalSec int      `json:"intervalSec"`
		Fields      []string `json:"fields"`
	} `json:"samples"`
	Tracks struct {
		IntervalTicks int `json:"intervalTicks"`
	} `json:"tracks"`
	Totals struct {
		IntervalSec int `json:"intervalSec"`
	} `json:"totals"`
	Load struct {
		IntervalSec int `json:"intervalSec"`
	} `json:"load"`
	Privacy struct {
		IP bool `json:"ip"`
	} `json:"privacy"`
}

// WriteConfig は、起動回のフォルダに log4mc の設定を書き、Java に付ける引数を返す。
func WriteConfig(srv server.Server, run server.Run) (string, error) {
	log := run.Settings.Log
	cfg := recorderConfig{
		Schema: contractSchema, ServerID: run.ServerID, RunID: run.ID, OutputDir: srv.RunDir(run.ID),
		Spectators: log.Spectators,
		Events:     map[string]bool{"session": true},
	}
	for name, enabled := range log.Events {
		cfg.Events[name] = enabled
	}
	cfg.Samples.IntervalSec, cfg.Samples.Fields = log.Samples.IntervalSec, log.Samples.Fields
	cfg.Tracks.IntervalTicks = log.Tracks.IntervalTicks
	cfg.Totals.IntervalSec = log.Totals.IntervalSec
	cfg.Load.IntervalSec = log.Load.IntervalSec
	cfg.Privacy.IP = log.Privacy.IP
	path := filepath.Join(srv.RunDir(run.ID), "recorder-config.json")
	return fmt.Sprintf("-D%s=%s", Property, path), sys.WriteJSON(path, cfg, 0o644)
}

// Counts は、ファイルごとの行数。
type Counts struct {
	Events  int64 `json:"events"`
	Samples int64 `json:"samples"`
	Tracks  int64 `json:"tracks"`
}

// Status は、log4mc が書く recorder.json の中身。
type Status struct {
	Schema         int       `json:"schema"`
	PluginVersion  string    `json:"pluginVersion"`
	State          string    `json:"state"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Written        Counts    `json:"written"`
	Dropped        Counts    `json:"dropped"`
	SkippedSamples int64     `json:"skippedSamples"`
	SkippedTracks  int64     `json:"skippedTracks"`
	LastError      string    `json:"lastError"`
}

// Status の State の値。
const (
	StateRecording = "recording"
	StateClosed    = "closed" // 最後まで書いて正常に終わった
	StateFailed    = "failed" // 記録を続けられない
)

// ReadStatus は recorder.json を読む。log4mc が動いていない起動回では nil を返す。
func ReadStatus(srv server.Server, runID string) (*Status, error) {
	var status Status
	err := sys.ReadJSON(filepath.Join(srv.RunDir(runID), "recorder.json"), &status)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &status, nil
}

// PluginInstalled は、サーバーに log4mc の jar が入っているかを返す。
func PluginInstalled(srv server.Server) bool {
	jars, _ := filepath.Glob(filepath.Join(srv.DataDir(), "plugins", "log4mc*.jar")) // 誤りになるのは、パターンの形が悪いときだけ
	return len(jars) > 0
}

// OverridesConfig は、プリセットの java_args が log4mc の設定の場所を決めているかを返す。
func OverridesConfig(settings preset.Server) bool {
	for _, arg := range settings.JavaArgs {
		if strings.HasPrefix(arg, "-D"+Property+"=") {
			return true
		}
	}
	return false
}
