package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var listCommands = []command{
	{"list", "[--tag T] [--json]", "サーバーの一覧を表示する", setupList},
	{"info", "<サーバー名> [--json]", "サーバーの詳細と、最近の起動回を表示する", setupInfo},
}

// overviewJSON は list と info の --json の形。RCON のパスワードは含めない。
type overviewJSON struct {
	Name          string              `json:"name"`
	ID            string              `json:"id"`
	State         fleet.State         `json:"state"`
	Ports         server.Ports        `json:"ports"`
	PID           int                 `json:"pid,omitempty"`
	Players       *supervisor.Players `json:"players"`
	MemoryBytes   int64               `json:"memoryBytes"`
	CPUPercent    float64             `json:"cpuPercent"`
	UptimeSeconds int64               `json:"uptimeSeconds"`
	Loader        string              `json:"loader"`
	Version       string              `json:"version"`
	Build         int                 `json:"build,omitempty"`
	Preset        string              `json:"preset"`
	Tags          []string            `json:"tags"`
	Error         string              `json:"error,omitempty"`
}

func toJSON(o fleet.Overview) overviewJSON {
	result := overviewJSON{
		Name: o.Server.Name, ID: o.Server.ID, State: o.Status.State, Ports: o.Server.Ports,
		Players: o.Status.Players, MemoryBytes: o.Memory, CPUPercent: o.CPU,
		Loader: o.Settings.Server.Loader, Version: o.Settings.Server.Version, Build: o.Settings.Server.Build, Preset: o.Server.Preset, Tags: o.Server.Tags,
	}
	if o.Err != nil {
		result.Error = o.Err.Error()
	}
	if run := o.Status.Run; run.ProcessAlive() {
		result.PID = run.Process.PID
		result.UptimeSeconds = int64(time.Since(run.StartedAt).Seconds())
	}
	return result
}

// releaseLabel は、一覧に出す短い版の名前を返す。
func releaseLabel(target mcversion.Target) string {
	if target.Loader == mcversion.Paper {
		return fmt.Sprintf("%s paper-%d", target.Version, target.Build)
	}
	return target.Version
}

func versionLabel(settings server.Settings) string { return releaseLabel(settings.Target()) }

func formatDuration(d time.Duration) string {
	seconds := int64(d.Seconds())
	switch {
	case seconds < 60:
		return fmt.Sprintf("%d秒", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%d分%d秒", seconds/60, seconds%60)
	case seconds < 86400:
		return fmt.Sprintf("%d時間%d分", seconds/3600, seconds/60%60)
	}
	return fmt.Sprintf("%d日%d時間", seconds/86400, seconds/3600%24)
}

func setupList(flags *flag.FlagSet) runFunc {
	tag := flags.String("tag", "", "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) > 0 {
			return usagef("余分な引数があります: %s", strings.Join(args, " "))
		}
		servers, err := withTag(*tag)
		if err != nil {
			return err
		}
		entries := []overviewJSON{}
		var rows [][]string
		for _, overview := range fleet.Survey(ctx, servers) {
			entry := toJSON(overview)
			entries = append(entries, entry)
			rows = append(rows, listRow(entry))
			if entry.Error != "" {
				warn(entry.Name + ": " + entry.Error)
			}
		}
		if *asJSON {
			return printJSON(entries)
		}
		printTable([]string{"名前", "状態", "ポート", "人数", "メモリ", "CPU", "稼働時間", "版", "プリセット", "タグ"}, rows)
		return nil
	}
}

// overviewText は、list と info に共通の、表示用に直した値。分からない値は「-」。
type overviewText struct{ players, memory, cpu, uptime, version string }

func formatOverview(e overviewJSON) overviewText {
	text := overviewText{
		players: "-", memory: "-", cpu: "-", uptime: "-",
		version: releaseLabel(mcversion.Target{Loader: e.Loader, Version: e.Version, Build: e.Build}),
	}
	if e.Players != nil {
		text.players = fmt.Sprintf("%d/%d", e.Players.Online, e.Players.Max)
	}
	if e.PID != 0 {
		text.memory = sys.FormatBytes(e.MemoryBytes)
		text.cpu = fmt.Sprintf("%.0f%%", e.CPUPercent)
		text.uptime = formatDuration(time.Duration(e.UptimeSeconds) * time.Second)
	}
	return text
}

func listRow(e overviewJSON) []string {
	text := formatOverview(e)
	return []string{
		e.Name, string(e.State), fmt.Sprint(e.Ports.Game), text.players, text.memory, text.cpu, text.uptime,
		text.version, e.Preset, strings.Join(e.Tags, ","),
	}
}

const recentRuns = 5

// runJSON は、起動回の要約。
type runJSON struct {
	ID        string           `json:"id"`
	StartedAt time.Time        `json:"startedAt"`
	EndedAt   *time.Time       `json:"endedAt"`
	EndReason server.EndReason `json:"endReason"`
	ExitCode  *int             `json:"exitCode"`
	Signal    string           `json:"signal,omitempty"`
	Note      string           `json:"note,omitempty"`
	Warnings  []string         `json:"warnings"`
	LostLines int              `json:"lostLines"`
	LastLines []string         `json:"lastLines,omitempty"`
	// Recorder は log4mc の状態。動いていなければ null。Gaps は、記録の欠け。
	Recorder *record.Status `json:"recorder"`
	Gaps     []string       `json:"gaps"`
}

type infoJSON struct {
	overviewJSON
	Seed      string          `json:"seed"`
	CreatedAt time.Time       `json:"createdAt"`
	Directory string          `json:"directory"`
	LogPreset string          `json:"logPreset"`
	Settings  server.Settings `json:"settings"`
	Runs      []runJSON       `json:"runs"` // 新しい順
}

func setupInfo(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		name, err := one(args, "サーバー名")
		if err != nil {
			return err
		}
		srv, err := server.Load(name)
		if err != nil {
			return err
		}
		overview := fleet.Survey(ctx, []server.Server{srv})[0]
		if overview.Err != nil {
			return overview.Err
		}
		runs, err := loadRecentRuns(srv)
		if err != nil {
			return err
		}
		info := infoJSON{
			overviewJSON: toJSON(overview), Seed: srv.Seed, CreatedAt: srv.CreatedAt, Directory: srv.Dir(),
			LogPreset: overview.Settings.LogPreset, Settings: overview.Settings, Runs: runs,
		}
		if *asJSON {
			return printJSON(info)
		}
		printInfo(info)
		return nil
	}
}

func loadRecentRuns(srv server.Server) ([]runJSON, error) {
	ids, err := srv.RunIDs()
	if err != nil {
		return nil, err
	}
	slices.Reverse(ids)
	runs := []runJSON{}
	for _, id := range ids[:min(len(ids), recentRuns)] {
		run, err := srv.LoadRun(id)
		if err != nil {
			return nil, err
		}
		status, err := record.ReadStatus(srv, id)
		if err != nil {
			return nil, err
		}
		gaps := record.Run{Run: run, Status: status}.Gaps()
		runs = append(runs, runJSON{
			ID: run.ID, StartedAt: run.StartedAt, EndedAt: run.EndedAt, EndReason: run.EndReason,
			ExitCode: run.ExitCode, Signal: run.Signal, Note: run.Note, Warnings: run.Warnings,
			LostLines: run.LostLines, LastLines: run.LastLines, Recorder: status, Gaps: append([]string{}, gaps...),
		})
	}
	return runs, nil
}

const timeLayout = "2006-01-02 15:04:05"

// describeRecorder は、最後の起動回の記録の状態を1行にする。
func describeRecorder(status *record.Status) string {
	if status == nil {
		return "なし（log4mc が動いていません）"
	}
	state := map[string]string{record.StateRecording: "記録中", record.StateClosed: "完了", record.StateFailed: "失敗"}[status.State]
	text := fmt.Sprintf("log4mc %s、%s（出来事 %d、状態 %d、動き %d 行）", status.PluginVersion, cmp.Or(state, status.State),
		status.Written.Events, status.Written.Samples, status.Written.Tracks)
	if status.LastError != "" {
		text += "、最後の失敗: " + status.LastError
	}
	return text
}

func printInfo(info infoJSON) {
	text := formatOverview(info.overviewJSON)
	seed := info.Seed
	if seed == "" {
		seed = "初回起動まで不明"
	}
	players := text.players
	if info.Players != nil && len(info.Players.Names) > 0 {
		players += "（" + strings.Join(info.Players.Names, "、") + "）"
	}
	memory := info.Settings.Server.Memory
	for _, line := range [][2]string{
		{"名前", info.Name},
		{"ID", info.ID},
		{"状態", string(info.State)},
		{"接続先", server.Address(info.Ports.Game)},
		{"RCON", server.Address(info.Ports.RCON)},
		{"人数", players},
		{"メモリ", fmt.Sprintf("%s（設定 %s〜%s）", text.memory, memory.Min, memory.Max)},
		{"CPU", text.cpu},
		{"稼働時間", text.uptime},
		{"版", text.version},
		{"シード値", seed},
		{"プリセット", fmt.Sprintf("%s（ログ用: %s）", info.Preset, info.LogPreset)},
		{"タグ", strings.Join(info.Tags, "、")},
		{"作成日時", info.CreatedAt.Local().Format(timeLayout)},
		{"フォルダ", info.Directory},
	} {
		fmt.Printf("%s%s%s\n", line[0], strings.Repeat(" ", 12-displayWidth(line[0])), line[1])
	}
	if len(info.Runs) == 0 {
		fmt.Println("\nまだ起動したことがありません")
		return
	}
	fmt.Printf("%s%s%s\n", "記録", strings.Repeat(" ", 12-displayWidth("記録")), describeRecorder(info.Runs[0].Recorder))
	fmt.Println("\n最近の起動回:")
	var rows [][]string
	for _, run := range info.Runs {
		duration, result := "-", "終了の記録なし"
		if run.EndedAt != nil {
			duration = formatDuration(run.EndedAt.Sub(run.StartedAt))
			result = string(run.EndReason)
			if run.ExitCode != nil && *run.ExitCode != 0 {
				result += fmt.Sprintf("（終了コード %d）", *run.ExitCode)
			} else if run.Signal != "" {
				result += "（" + run.Signal + "）"
			}
		} else if info.PID != 0 && run.ID == info.Runs[0].ID {
			result = "継続中"
		}
		notes := slices.Clone(run.Warnings)
		if run.Note != "" {
			notes = append(notes, run.Note)
		}
		if run.Recorder != nil {
			notes = append(notes, run.Gaps...)
		}
		rows = append(rows, []string{run.ID, run.StartedAt.Local().Format(timeLayout), duration, result, strings.Join(notes, " / ")})
	}
	printTable([]string{"起動回", "開始", "長さ", "結果", "備考"}, rows)
	if last := info.Runs[0]; last.EndReason == server.EndCrashed && len(last.LastLines) > 0 {
		fmt.Printf("\n異常終了したときの最後のログ:\n  %s\n", strings.Join(last.LastLines, "\n  "))
	}
}
