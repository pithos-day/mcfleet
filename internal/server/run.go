package server

import (
	"os"
	"path/filepath"
	"time"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// EndReason は起動回が終わった理由。動いている間は空。
type EndReason string

const (
	EndStopped EndReason = "stopped" // 正常に停止した
	EndCrashed EndReason = "crashed" // 予期せず終了した
	EndKilled  EndReason = "killed"  // kill コマンドで強制終了した
)

// Run は run.json の中身。サーバーの起動から停止までの1回分。
type Run struct {
	Schema     int            `json:"schema"`
	ID         string         `json:"id"`
	ServerID   string         `json:"serverId"`
	ServerName string         `json:"serverName"`
	StartedAt  time.Time      `json:"startedAt"`
	ReadyAt    *time.Time     `json:"readyAt"`
	EndedAt    *time.Time     `json:"endedAt"`
	EndReason  EndReason      `json:"endReason"`
	ExitCode   *int           `json:"exitCode"`
	Signal     string         `json:"signal,omitempty"`
	Note       string         `json:"note,omitempty"`
	Loader     string         `json:"loader"`
	Version    string         `json:"version"`
	Build      int            `json:"build,omitempty"`
	Seed       string         `json:"seed"`
	Java       mcversion.Java `json:"java"`
	Process    *sys.ProcessID `json:"process"`
	Supervisor sys.ProcessID  `json:"supervisor"`
	Socket     string         `json:"socket"`
	Settings   Settings       `json:"settings"`
	// Warnings は、ゲームルールや初回コマンドの失敗など、起動はできたが確認が必要なこと。
	Warnings []string `json:"warnings"`
	// LostLines は、書き込みの失敗で console.jsonl に残せなかった行数。
	LostLines int `json:"lostLines"`
	// LastLines は、異常終了したときの最後のログ。
	LastLines []string `json:"lastLines,omitempty"`
}

// ConsoleLine は console.jsonl の1行。
type ConsoleLine struct {
	At   string `json:"at"`
	Line string `json:"line"`
}

// NewRunID は、名前順に並べると起動順になる ID を返す。
func NewRunID(now time.Time) string {
	return now.Format("20060102-150405.000") + "-" + sys.RandomHex(2)
}

func (s Server) RunDir(id string) string      { return filepath.Join(s.RunsDir(), id) }
func (s Server) ConsolePath(id string) string { return filepath.Join(s.RunDir(id), "console.jsonl") }

func (s Server) SaveRun(run Run) error {
	return sys.WriteJSON(filepath.Join(s.RunDir(run.ID), "run.json"), run, 0o644)
}

func (s Server) LoadRun(id string) (Run, error) {
	var run Run
	err := sys.ReadJSON(filepath.Join(s.RunDir(id), "run.json"), &run)
	return run, err
}

// RunIDs は起動回の ID を古い順に返す。
func (s Server) RunIDs() ([]string, error) { return sys.ListDirs(s.RunsDir()) }

// LatestRun は最後の起動回を返す。まだ起動したことがなければ nil。
func (s Server) LatestRun() (*Run, error) {
	ids, err := s.RunIDs()
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	run, err := s.LoadRun(ids[len(ids)-1])
	return &run, err
}

// ProcessAlive は、この起動回の Java がまだ動いているかを返す。
func (r *Run) ProcessAlive() bool { return r != nil && r.Process != nil && r.Process.Alive() }

// FinishRun は、監視プロセスが記録できなかった終了を、後から記録する。
// 既に終了が記録されていれば何もしない。
func (s Server) FinishRun(run *Run, reason EndReason, note string) error {
	if run == nil || run.EndedAt != nil {
		return nil
	}
	ended := time.Now()
	if reason == EndCrashed {
		// いつ終わったかは分からないので、最後にログを書いた時刻で代える
		if info, err := os.Stat(s.ConsolePath(run.ID)); err == nil {
			ended = info.ModTime()
		}
	}
	run.EndedAt, run.EndReason, run.Note = &ended, reason, note
	return s.SaveRun(*run)
}
