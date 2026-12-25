package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
)

var runsCommands = []command{
	{"runs", "[" + targetUsage + "] [--since 時刻] [--until 時刻] [--json]", "起動回の一覧を表示する。対象を省くと全部", setupRuns},
	{"players", "[" + targetUsage + "] [--json]", "プレイヤーの一覧を表示する。最終参加、プレイ時間、死亡数", setupPlayers},
}

func runResult(run record.Run) string {
	if run.EndedAt != nil {
		return string(run.EndReason)
	}
	if run.ProcessAlive() {
		return "継続中"
	}
	return "終了の記録なし"
}

func setupRuns(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	when := periodFlags(flags)
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		ids, err := optionalTargetIDs(selected, args)
		if err != nil {
			return err
		}
		within, err := when.parse()
		if err != nil {
			return err
		}
		index, runs, err := openRuns(ctx, record.Filter{ServerIDs: ids, Period: within})
		if err != nil {
			return err
		}
		defer index.Close()
		type entry struct {
			Server    string           `json:"server"`
			ID        string           `json:"id"`
			StartedAt time.Time        `json:"startedAt"`
			EndedAt   *time.Time       `json:"endedAt"`
			EndReason server.EndReason `json:"endReason"`
			Loader    string           `json:"loader"`
			Version   string           `json:"version"`
			Build     int              `json:"build,omitempty"`
			Seed      string           `json:"seed"`
			Players   int              `json:"players"`
			Recorder  *record.Status   `json:"recorder"`
			Gaps      []string         `json:"gaps"`
		}
		entries := []entry{}
		var rows [][]string
		for _, run := range runs {
			sessions, err := index.Sessions(ctx, run.Key)
			if err != nil {
				return err
			}
			players := map[string]bool{}
			for _, session := range sessions {
				players[session.Player] = true
			}
			gaps := run.Gaps()
			entries = append(entries, entry{
				Server: run.Server, ID: run.ID, StartedAt: run.StartedAt, EndedAt: run.EndedAt, EndReason: run.EndReason,
				Loader: run.Loader, Version: run.Version, Build: run.Build, Seed: run.Seed,
				Players: len(players), Recorder: run.Status, Gaps: append([]string{}, gaps...),
			})
			ended := time.Now()
			if run.EndedAt != nil {
				ended = *run.EndedAt
			}
			joined := "-"
			if run.Status != nil {
				joined = fmt.Sprint(len(players))
			}
			rows = append(rows, []string{
				run.Server, run.ID, run.StartedAt.Local().Format(timeLayout), formatDuration(ended.Sub(run.StartedAt)),
				runResult(run), joined, run.Seed, strings.Join(gaps, "、"),
			})
		}
		if *asJSON {
			return printJSON(entries)
		}
		printTable([]string{"サーバー", "起動回", "開始", "長さ", "結果", "参加者", "シード値", "記録の欠け"}, rows)
		return nil
	}
}

func setupPlayers(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		ids, err := optionalTargetIDs(selected, args)
		if err != nil {
			return err
		}
		index, runs, err := openRuns(ctx, record.Filter{ServerIDs: ids})
		if err != nil {
			return err
		}
		defer index.Close()
		players, err := index.Players(ctx)
		if err != nil {
			return err
		}
		lastJoin := map[string]time.Time{}
		joins := map[string]int{}
		for _, run := range runs {
			sessions, err := index.Sessions(ctx, run.Key)
			if err != nil {
				return err
			}
			for _, session := range sessions {
				joins[session.Player]++
				if session.StartedAt.After(lastJoin[session.Player]) {
					lastJoin[session.Player] = session.StartedAt
				}
			}
		}
		reported, err := index.Report(ctx, runs, record.CollectMetrics(nil, nil).Only(preset.MetricDeaths), record.ByPlayer)
		if err != nil {
			return err
		}
		type entry struct {
			UUID      string    `json:"uuid"`
			Name      string    `json:"name"`
			LastJoin  time.Time `json:"lastJoin"`
			Joins     int       `json:"joins"`
			Runs      int       `json:"runs"`
			PlayTicks *float64  `json:"playTicks"` // 記録がなければ null
			Deaths    *float64  `json:"deaths"`
		}
		entries := []entry{}
		var rows [][]string
		for _, row := range reported {
			e := entry{
				UUID: row.Key, Name: players[row.Key].Name, LastJoin: lastJoin[row.Key], Joins: joins[row.Key], Runs: row.Runs,
				PlayTicks: optional(row.Cells[preset.MetricPlayTime].Value(preset.AggSum)),
				Deaths:    optional(row.Cells[preset.MetricDeaths].Value(preset.AggCount)),
			}
			entries = append(entries, e)
			rows = append(rows, []string{
				e.Name, e.LastJoin.Format(timeLayout), fmt.Sprint(e.Joins),
				formatValue(e.PlayTicks, preset.UnitTicks), formatValue(e.Deaths, ""), e.UUID,
			})
		}
		if *asJSON {
			return printJSON(entries)
		}
		printTable([]string{"名前", "最終参加", "参加回数", "プレイ時間", "死亡", "UUID"}, rows)
		return nil
	}
}
