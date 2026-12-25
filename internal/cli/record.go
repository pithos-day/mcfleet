package cli

import (
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
)

const reportUsage = " [--metric 項目,...|all] [--per-hour] [--log-preset L] [--since 時刻] [--until 時刻] [--csv|--json]"

var recordCommands = []command{
	{"runs", "[" + targetUsage + "] [--since 時刻] [--until 時刻] [--json]", "起動回の一覧を表示する。対象を省くと全部", setupRuns},
	{"players", "[" + targetUsage + "] [--json]", "プレイヤーの一覧を表示する。最終参加、プレイ時間、死亡数", setupPlayers},
	{
		"events", targetUsage + " [--player P]... [--type T,...] [--run 起動回] [--since 時刻] [--until 時刻] [-n 件数] [-f] [--json]",
		"出来事の一覧を表示する。-f は追い続ける。累計の途中経過（totals）は、--type で指定したときだけ表示する。時刻は 2026-12-26、2026-12-26T01:30、2h（2時間前から）の形", setupEvents,
	},
	{"report", targetUsage + " [--by player|server|run]" + reportUsage, "集計表を表示する", setupReport},
}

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

// serverIDs は、対象のサーバーの ID を返す。
func serverIDs(names []string) ([]string, error) {
	ids := make([]string, len(names))
	for i, name := range names {
		srv, err := server.Load(name)
		if err != nil {
			return nil, err
		}
		ids[i] = srv.ID
	}
	return ids, nil
}

// targetIDs は、対象のサーバーの ID を返す。
func targetIDs(selected *target, args []string) ([]string, error) {
	names, err := selected.names(args)
	if err != nil {
		return nil, err
	}
	return serverIDs(names)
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

// ---- events

func setupEvents(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	when := periodFlags(flags)
	var playerNames listFlag
	flags.Var(&playerNames, "player", "")
	types := flags.String("type", "", "")
	runID := flags.String("run", "", "")
	count := flags.Int("n", 50, "")
	follow := flags.Bool("f", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		if *count < 0 {
			return usagef("-n には 0 以上の整数を指定してください（0 は全部）")
		}
		view := eventView{asJSON: *asJSON, runID: *runID, names: playerNames, seen: map[string]int64{}}
		if view.serverIDs, err = serverIDs(names); err != nil {
			return err
		}
		view.filter.Last = *count
		if *types != "" {
			view.filter.Types = strings.Split(*types, ",")
		} else {
			view.filter.ExceptType = record.EventTotals // 途中経過が並ぶと、ほかの出来事が埋もれる
		}
		if view.filter.Period, err = when.parse(); err != nil {
			return err
		}
		if err := view.show(ctx); err != nil || !*follow {
			return err
		}
		view.filter.Last = 0
		for {
			select {
			case <-ctx.Done():
				return nil // Ctrl-C は、追うのをやめる普通の終わり方
			case <-time.After(time.Second):
			}
			if err := view.show(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}

type eventView struct {
	asJSON    bool
	runID     string
	names     []string // --player の指定。名前か UUID
	serverIDs []string
	filter    record.EventFilter
	seen      map[string]int64 // 起動回と instance ごとの、表示し終えた番号
}

func (v *eventView) show(ctx context.Context) error {
	index, runs, err := openRuns(ctx, record.Filter{ServerIDs: v.serverIDs})
	if err != nil {
		return err
	}
	defer index.Close() // -f の間も、ほかの mcfleet が集計できるようにする
	if v.runID != "" {
		runs = slices.DeleteFunc(runs, func(run record.Run) bool { return run.ID != v.runID })
		if len(runs) == 0 {
			return fmt.Errorf(`起動回 "%s" はありません（mcfleet runs で確認）`, v.runID)
		}
	}
	players, err := index.Players(ctx)
	if err != nil {
		return err
	}
	filter := v.filter
	if len(v.names) > 0 {
		if filter.Players = matchPlayers(players, v.names); len(filter.Players) == 0 {
			return fmt.Errorf("プレイヤー %s の記録はありません", strings.Join(v.names, "、"))
		}
	}
	byKey := map[string]record.Run{}
	for _, run := range runs {
		byKey[run.Key] = run
	}
	shown := maps.Clone(v.seen) // 時刻の順に渡されるので、番号は前後する。前回までに表示した分とだけ比べる
	return index.EachEvent(ctx, runs, filter, func(e record.Event) error {
		cursor := e.RunKey + "\x00" + e.Instance
		if e.Seq <= shown[cursor] {
			return nil
		}
		v.seen[cursor] = max(v.seen[cursor], e.Seq)
		// 次からは、少し前までさかのぼれば足りる（at は番号の順と前後することがある）
		if since := e.At.Add(-time.Minute); since.After(v.filter.Since) {
			v.filter.Since = since
		}
		run := byKey[e.RunKey]
		if v.asJSON {
			return printEventJSON(run, e)
		}
		fmt.Printf("%s  %s  %-16s %-12s %s\n", e.At.Format(timeLayout), run.Server, e.Type,
			cmp.Or(players[e.Player].Name, "-"), describeEvent(e.Type, e.Data))
		return nil
	})
}

func matchPlayers(players map[string]record.Player, names []string) []string {
	var matched []string
	for uuid, player := range players {
		if slices.Contains(names, player.Name) || slices.Contains(names, uuid) {
			matched = append(matched, uuid)
		}
	}
	return matched
}

// printEventJSON は、元の行にサーバー名と起動回を足して、1行で出す。
func printEventJSON(run record.Run, e record.Event) error {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(e.Data, &fields); err != nil {
		return err
	}
	for name, value := range map[string]string{"server": run.Server, "run": run.ID} {
		text, err := json.Marshal(value)
		if err != nil {
			return err
		}
		fields[name] = text
	}
	return json.NewEncoder(os.Stdout).Encode(fields)
}

// commonFields は、どの行にもあるか、1行で表すには長すぎる項目。
var commonFields = []string{"v", "instance", "seq", "at", "tick", "type", "player", "session", "gamemode", "pos", "nearby"}

// describeEvent は、出来事に固有の項目を「名前=値」の1行にする。
func describeEvent(kind string, data json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil {
		return ""
	}
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if name == "totals" && kind != record.EventTotals {
			continue // session_end に付く累計は長いので、report と --json で見る
		}
		if fields[name] != nil && !slices.Contains(commonFields, name) {
			parts = append(parts, name+"="+compact(fields[name]))
		}
	}
	return strings.Join(parts, " ")
}

func compact(value any) string {
	switch value := value.(type) {
	case nil:
		return "-"
	case string:
		return strings.TrimPrefix(value, "minecraft:")
	case float64:
		if math.Abs(value) >= 1e15 { // kill コマンドのダメージなど
			return strconv.FormatFloat(value, 'g', 3, 64)
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	case []any:
		parts := make([]string, len(value))
		for i, entry := range value {
			parts[i] = compact(entry)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]any:
		var parts []string
		for _, name := range slices.Sorted(maps.Keys(value)) {
			if name != "uuid" && value[name] != nil {
				parts = append(parts, name+":"+compact(value[name]))
			}
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	return fmt.Sprint(value)
}

// ---- report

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

// noteGaps は、欠けのある起動回を知らせる。
func noteGaps(runs []record.Run) {
	for _, run := range runs {
		if gaps := run.Gaps(); len(gaps) > 0 {
			warn(fmt.Sprintf("%s の起動回 %s には欠けがあります: %s", run.Server, run.ID, strings.Join(gaps, "、")))
		}
	}
}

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
	header := []string{rowLabel, "回数"}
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

func csvNumber(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}
