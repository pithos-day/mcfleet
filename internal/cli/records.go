package cli

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
)

// 記録（log4mc が書いたもの）を使うコマンドに共通の処理。

// parseTime は、日付、日時、「2h」のような今からの長さを読む。空ならゼロを返す。
func parseTime(name, text string, now time.Time) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(text, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if length, err := time.ParseDuration(text); err == nil && length >= 0 {
		return now.Add(-length), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if at, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return at, nil
		}
	}
	return time.Time{}, usagef("--%s %s: 2026-12-26、2026-12-26T01:30、2h、7d のような形で指定してください", name, text)
}

// period は --since と --until の指定。
type period struct{ since, until string }

func periodFlags(flags *flag.FlagSet) *period {
	var p period
	flags.StringVar(&p.since, "since", "", "")
	flags.StringVar(&p.until, "until", "", "")
	return &p
}

func (p *period) parse() (parsed record.Period, err error) {
	now := time.Now()
	if parsed.Since, err = parseTime("since", p.since, now); err == nil {
		parsed.Until, err = parseTime("until", p.until, now)
	}
	return parsed, err
}

// 記録を使うコマンドは、記録を残して削除したサーバーも対象にする。同じ名前のサーバーが複数あれば、すべて選ぶ。

// namedIDs は、名前の一致するサーバーの ID を返す。
func namedIDs(names []string) ([]string, error) {
	servers, err := server.LoadRecorded()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, name := range names {
		found := false
		for _, srv := range servers {
			if srv.Name == name {
				ids, found = append(ids, srv.ID), true
			}
		}
		if !found {
			return nil, fmt.Errorf(`サーバー "%s" はありません`, name)
		}
	}
	return ids, nil
}

// taggedIDs は、タグの付いたサーバーの ID を返す。tag が空なら全部。
func taggedIDs(tag string) ([]string, error) {
	servers, err := server.LoadRecorded()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, srv := range filterTag(servers, tag) {
		ids = append(ids, srv.ID)
	}
	if len(ids) == 0 {
		return nil, noServers(tag)
	}
	return ids, nil
}

// targetIDs は、対象のサーバーの ID を返す。
func targetIDs(selected *target, args []string) ([]string, error) {
	if err := selected.check(args); err != nil {
		return nil, err
	}
	if len(args) > 0 {
		return namedIDs(args)
	}
	return taggedIDs(selected.tag)
}

// optionalTargetIDs は、対象の指定がなければ nil（全部）を返す。
func optionalTargetIDs(selected *target, args []string) ([]string, error) {
	if len(args) == 0 && selected.tag == "" && !selected.all {
		return nil, nil
	}
	return targetIDs(selected, args)
}

// openRuns は、記録を取り込んでから、条件に合う起動回を返す。エラーがなければ、使い終わったら index を Close すること。
func openRuns(ctx context.Context, filter record.Filter) (*record.Index, []record.Run, error) {
	index, err := record.Open(ctx, progress)
	if err != nil {
		return nil, nil, err
	}
	runs, err := index.Runs(ctx, filter)
	if err != nil {
		index.Close()
		return nil, nil, err
	}
	return index, runs, nil
}

// noteGaps は、欠けのある起動回を知らせる。
func noteGaps(runs []record.Run) {
	for _, run := range runs {
		if gaps := run.Gaps(); len(gaps) > 0 {
			warn(fmt.Sprintf("%s の起動回 %s には欠けがあります: %s", run.Server, run.ID, strings.Join(gaps, "、")))
		}
	}
}

func optional(value float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	return &value
}

// formatValue は、集計値を読みやすい単位で表す。
func formatValue(value *float64, unit string) string {
	if value == nil {
		return "記録なし"
	}
	switch unit {
	case preset.UnitTicks:
		return formatDuration(time.Duration(*value / 20 * float64(time.Second)))
	case preset.UnitCentimeters:
		if meters := *value / 100; meters < 1000 {
			return fmt.Sprintf("%.0fm", meters)
		}
		return fmt.Sprintf("%.2fkm", *value/100_000)
	}
	return formatNumber(*value)
}

func formatNumber(value float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(value, 'f', 1, 64), ".0")
}

func csvNumber(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}
