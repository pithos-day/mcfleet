package cli

import (
	"cmp"
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
)

const reportUsage = " [--metric 項目,...|all] [--per-hour] [--log-preset L] [--since 時刻] [--until 時刻] [--csv|--json]"

var reportCommands = []command{
	{"report", targetUsage + " [--by player|server|run]" + reportUsage, "集計表を表示する", setupReport},
}

// tableMetrics は、--metric を省いたときに、独自の項目と一緒に表へ出す組み込みの項目。
var tableMetrics = []string{
	preset.MetricPlayTime, preset.MetricDeaths, "blocks_broken", "blocks_placed", "crafted", "mob_kills", "distance", "damage_taken", "advancements",
}

// metricOptions は、report と compare に共通のオプション。
type metricOptions struct {
	metric, logPreset string
	perHour           bool
	csv, json         bool
	when              *period
}

func metricFlags(flags *flag.FlagSet) *metricOptions {
	o := metricOptions{when: periodFlags(flags)}
	flags.StringVar(&o.metric, "metric", "", "")
	flags.StringVar(&o.logPreset, "log-preset", "", "")
	flags.BoolVar(&o.perHour, "per-hour", false, "")
	flags.BoolVar(&o.csv, "csv", false, "")
	flags.BoolVar(&o.json, "json", false, "")
	return &o
}

// collect は、集計項目の定義と、表に出す項目を決める。
func (o *metricOptions) collect(runs []record.Run) (record.MetricSet, []preset.Metric, error) {
	if o.csv && o.json {
		return record.MetricSet{}, nil, usagef("--csv と --json は同時に指定できません")
	}
	var override *preset.Log
	if o.logPreset != "" {
		log, err := preset.LoadLog(o.logPreset)
		if err != nil {
			return record.MetricSet{}, nil, err
		}
		override = &log
	}
	set := record.CollectMetrics(runs, override)
	for _, warning := range set.Warnings {
		warn(warning)
	}
	if o.metric == "all" || o.json && o.metric == "" {
		return set, set.List, nil
	}
	wanted := strings.Split(o.metric, ",")
	if o.metric == "" {
		wanted = slices.Clone(tableMetrics)
		for _, metric := range set.List[len(preset.BuiltinMetrics):] {
			wanted = append(wanted, metric.Name)
		}
	}
	var columns []preset.Metric
	var needed []string
	for _, name := range wanted {
		i := slices.IndexFunc(set.List, func(metric preset.Metric) bool { return metric.Name == name })
		if i < 0 {
			var names []string
			for _, metric := range set.List {
				names = append(names, metric.Name)
			}
			return set, nil, usagef("集計項目 %s はありません。使える項目: %s", name, strings.Join(names, "、"))
		}
		columns, needed = append(columns, set.List[i]), append(needed, name)
	}
	return set.Only(needed...), columns, nil
}

func metricLabel(metric preset.Metric) string { return cmp.Or(metric.Label, metric.Name) }

func setupReport(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	options := metricFlags(flags)
	by := flags.String("by", record.ByPlayer, "")
	return func(ctx context.Context, args []string) error {
		if !slices.Contains([]string{record.ByPlayer, record.ByServer, record.ByRun}, *by) {
			return usagef("--by には player、server、run のどれかを指定してください")
		}
		ids, err := targetIDs(selected, args)
		if err != nil {
			return err
		}
		within, err := options.when.parse()
		if err != nil {
			return err
		}
		index, runs, err := openRuns(ctx, record.Filter{ServerIDs: ids, Period: within})
		if err != nil {
			return err
		}
		defer index.Close()
		set, columns, err := options.collect(runs)
		if err != nil {
			return err
		}
		rows, err := index.Report(ctx, runs, set, *by)
		if err != nil {
			return err
		}
		noteGaps(runs)
		return printReport(rows, columns, *by, options)
	}
}

// metricValue は、集計表の1つの欄の値を返す。記録がなければ nil。
type metricValue func(row record.Row, metric preset.Metric) *float64

func printReport(rows []record.Row, columns []preset.Metric, by string, options *metricOptions) error {
	value := func(row record.Row, metric preset.Metric) *float64 {
		if options.perHour {
			return optional(record.PerHour(row.Cells, metric))
		}
		return optional(row.Cells[metric.Name].Value(metric.Agg))
	}
	switch {
	case options.json:
		return printReportJSON(rows, columns, value)
	case options.csv:
		return printReportCSV(rows, columns, by, value)
	}
	printReportTable(rows, columns, by, options.perHour, value)
	return nil
}

func printReportJSON(rows []record.Row, columns []preset.Metric, value metricValue) error {
	type entry struct {
		Key         string              `json:"key"`
		Label       string              `json:"label"`
		Runs        int                 `json:"runs"`
		Values      map[string]*float64 `json:"values"`  // 記録がなければ null
		Partial     []string            `json:"partial"` // 一部の起動回に記録がない項目
		DeathCauses map[string]int      `json:"deathCauses"`
	}
	entries := []entry{}
	for _, row := range rows {
		e := entry{Key: row.Key, Label: row.Label, Runs: row.Runs, Values: map[string]*float64{}, Partial: []string{}, DeathCauses: row.Causes}
		for _, metric := range columns {
			e.Values[metric.Name] = value(row, metric)
			if row.Cells[metric.Name].Partial {
				e.Partial = append(e.Partial, metric.Name)
			}
		}
		entries = append(entries, e)
	}
	return printJSON(entries)
}

func printReportCSV(rows []record.Row, columns []preset.Metric, by string, value metricValue) error {
	header := []string{by, "key", "runs"}
	for _, metric := range columns {
		header = append(header, metric.Name)
	}
	lines := [][]string{header}
	for _, row := range rows {
		line := []string{row.Label, row.Key, fmt.Sprint(row.Runs)}
		for _, metric := range columns {
			line = append(line, csvNumber(value(row, metric)))
		}
		lines = append(lines, line)
	}
	return csv.NewWriter(os.Stdout).WriteAll(lines)
}

func printReportTable(rows []record.Row, columns []preset.Metric, by string, perHour bool, value metricValue) {
	if len(rows) == 0 {
		progress("集計できる記録がありません")
		return
	}
	rowLabel := map[string]string{record.ByPlayer: "プレイヤー", record.ByServer: "サーバー", record.ByRun: "起動回"}[by]
	header := []string{rowLabel, "起動回数"}
	for _, metric := range columns {
		header = append(header, metricLabel(metric))
	}
	var lines [][]string
	partial := false
	for _, row := range rows {
		line := []string{row.Label, fmt.Sprint(row.Runs)}
		for _, metric := range columns {
			text := formatValue(value(row, metric), metric.Unit)
			if row.Cells[metric.Name].Partial {
				text, partial = text+"*", true
			}
			line = append(line, text)
		}
		lines = append(lines, line)
	}
	printTable(header, lines)
	if perHour {
		fmt.Println("\n回数と合計は、プレイ時間1時間あたりの値")
	}
	if partial {
		fmt.Println("\n* 一部に記録がないので、実際より小さい可能性がある")
	}
	printCauses(rows, rowLabel)
}

// printCauses は、死因ごとの回数の表を出す。誰も死んでいなければ何も出さない。
func printCauses(rows []record.Row, rowLabel string) {
	seen := map[string]bool{}
	for _, row := range rows {
		for cause := range row.Causes {
			seen[cause] = true
		}
	}
	if len(seen) == 0 {
		return
	}
	causes := slices.Sorted(maps.Keys(seen))
	header := []string{rowLabel}
	for _, cause := range causes {
		header = append(header, strings.ReplaceAll(cause, "minecraft:", ""))
	}
	var lines [][]string
	for _, row := range rows {
		if len(row.Causes) == 0 {
			continue
		}
		line := []string{row.Label}
		for _, cause := range causes {
			line = append(line, fmt.Sprint(row.Causes[cause]))
		}
		lines = append(lines, line)
	}
	fmt.Println("\n死因（種類 / 倒した相手）:")
	printTable(header, lines)
}
