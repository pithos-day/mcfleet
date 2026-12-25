package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var compareCommands = []command{
	{
		"compare", "<群> <群>..." + reportUsage,
		"起動回を1件として群を比べる。群は、サーバー名、tag:<タグ>、run:<起動回> をカンマでつなぐ。名前=... で名前を付けられる", setupCompare,
	},
	{"log export", targetUsage + " [--kind events|samples|sessions] [--format csv|json] [-o ファイル] [--since 時刻] [--until 時刻]", "記録を書き出す。json は1行に1件", setupExport},
	{"log rebuild", "", "集計用の index.sqlite を、記録から作り直す", setupRebuild},
	{"log prune", targetUsage + " [--keep N] [--yes]", "古い起動回の記録を削除する。--keep を省くと、ログ用プリセットの keep_runs に従う", setupPrune},
}

// groupSpec は、比べる群の指定を読んだもの。
type groupSpec struct {
	label  string
	filter record.Filter
}

func parseGroup(text string) (groupSpec, error) {
	label, members, named := strings.Cut(text, "=")
	if !named {
		members = text
	}
	group := groupSpec{label: label}
	for member := range strings.SplitSeq(members, ",") {
		if id, ok := strings.CutPrefix(member, "run:"); ok {
			group.filter.RunIDs = append(group.filter.RunIDs, id)
			continue
		}
		names := []string{member}
		if tag, ok := strings.CutPrefix(member, "tag:"); ok {
			servers, err := withTag(tag)
			if err != nil {
				return group, err
			}
			if tag == "" || len(servers) == 0 {
				return group, fmt.Errorf(`群 "%s": タグ "%s" の付いたサーバーはありません`, label, tag)
			}
			names = nil
			for _, srv := range servers {
				names = append(names, srv.Name)
			}
		}
		ids, err := serverIDs(names)
		if err != nil {
			return group, fmt.Errorf(`群 "%s": %w`, label, err)
		}
		group.filter.ServerIDs = append(group.filter.ServerIDs, ids...)
	}
	return group, nil
}

func setupCompare(flags *flag.FlagSet) runFunc {
	options := metricFlags(flags)
	return func(ctx context.Context, args []string) error {
		if len(args) < 2 {
			return usagef("比べる群を2つ以上指定してください")
		}
		within, err := options.when.parse()
		if err != nil {
			return err
		}
		index, err := record.Open(ctx, progress)
		if err != nil {
			return err
		}
		defer index.Close()
		var all []record.Run
		specs := make([]groupSpec, len(args))
		members := make([][]record.Run, len(args))
		for i, arg := range args {
			if specs[i], err = parseGroup(arg); err != nil {
				return err
			}
			filter := specs[i].filter
			filter.Period = within
			if members[i], err = index.Runs(ctx, filter); err != nil {
				return err
			}
			if len(members[i]) == 0 {
				return fmt.Errorf(`群 "%s" に当てはまる起動回がありません`, specs[i].label)
			}
			for _, run := range members[i] {
				if slices.ContainsFunc(all, func(other record.Run) bool { return other.Key == run.Key }) {
					warn(fmt.Sprintf("起動回 %s は、複数の群に入っています", run.ID))
				} else {
					all = append(all, run)
				}
			}
		}
		set, columns, err := options.collect(all)
		if err != nil {
			return err
		}
		groups := make([]record.Group, len(args))
		var used []record.Run
		for i := range args {
			if groups[i], err = index.Compare(ctx, specs[i].label, members[i], set, options.perHour); err != nil {
				return err
			}
			used = append(used, groups[i].Runs...)
		}
		noteGaps(used)
		differences, err := groupDifferences(groups)
		if err != nil {
			return err
		}
		return printComparison(groups, columns, differences, options)
	}
}

// difference は、群の間で違う条件1つ。
type difference struct {
	Key    string     `json:"key"`
	Values [][]string `json:"values"` // 群ごとの、出てくる値の一覧
}

// groupDifferences は、版、シード値、設定のうち、群の間で違うものを返す。
func groupDifferences(groups []record.Group) ([]difference, error) {
	values := make([]map[string]map[string]bool, len(groups))
	keys := map[string]bool{}
	for i, group := range groups {
		values[i] = map[string]map[string]bool{}
		for _, run := range group.Runs {
			flat, err := fleet.Flatten(run.Settings)
			if err != nil {
				return nil, err
			}
			flat["seed"] = run.Seed
			// シード値は、実際に使われた値で比べる。説明は動きに影響しない
			for _, ignored := range []string{"world.seed", "description", "log.description", "log.metrics", "log.retention.keep_runs"} {
				delete(flat, ignored)
			}
			for key, value := range flat {
				keys[key] = true
				if values[i][key] == nil {
					values[i][key] = map[string]bool{}
				}
				values[i][key][value] = true
			}
		}
	}
	differences := []difference{}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		d := difference{Key: key}
		same := true
		for i := range groups {
			d.Values = append(d.Values, slices.Sorted(maps.Keys(values[i][key])))
			same = same && slices.Equal(d.Values[i], d.Values[0])
		}
		if !same {
			differences = append(differences, d)
		}
	}
	return differences, nil
}

func printComparison(groups []record.Group, columns []preset.Metric, differences []difference, options *metricOptions) error {
	switch {
	case options.json:
		return printComparisonJSON(groups, columns, differences)
	case options.csv:
		return printComparisonCSV(groups, columns)
	}
	printComparisonTable(groups, columns, options.perHour)
	printDifferences(groups, differences)
	return nil
}

func printComparisonCSV(groups []record.Group, columns []preset.Metric) error {
	lines := [][]string{{"metric", "group", "n", "mean", "sd", "min", "max"}}
	for _, metric := range columns {
		for _, group := range groups {
			s := group.Statistics[metric.Name]
			line := []string{metric.Name, group.Label, fmt.Sprint(s.N)}
			if s.N == 0 {
				line = append(line, "", "", "", "")
			} else {
				line = append(line, csvNumber(&s.Mean), csvNumber(s.SD), csvNumber(&s.Min), csvNumber(&s.Max))
			}
			lines = append(lines, line)
		}
	}
	return csv.NewWriter(os.Stdout).WriteAll(lines)
}

func printComparisonTable(groups []record.Group, columns []preset.Metric, perHour bool) {
	var rows [][]string
	for _, metric := range columns {
		for _, group := range groups {
			s := group.Statistics[metric.Name]
			row := []string{metricLabel(metric), group.Label, fmt.Sprint(s.N)}
			for _, value := range []*float64{&s.Mean, s.SD, &s.Min, &s.Max} {
				switch {
				case s.N == 0:
					row = append(row, "記録なし")
				case value == nil:
					row = append(row, "-") // 1件では、ばらつきが決まらない
				default:
					row = append(row, formatValue(value, metric.Unit))
				}
			}
			rows = append(rows, row)
		}
	}
	printTable([]string{"項目", "群", "件数", "平均", "標準偏差", "最小", "最大"}, rows)
	fmt.Println("\n1件 = 起動回1つ（参加者全員の合計）")
	if perHour {
		fmt.Println("回数と合計は、プレイ時間1時間あたりの値")
	}
	for _, group := range groups {
		if group.Empty > 0 {
			fmt.Printf("%s: 参加者のいない起動回を %d 件除いた\n", group.Label, group.Empty)
		}
		if group.Unrecorded > 0 {
			fmt.Printf("%s: 記録のない起動回を %d 件除いた\n", group.Label, group.Unrecorded)
		}
	}
}

func printDifferences(groups []record.Group, differences []difference) {
	if len(differences) == 0 {
		return
	}
	header := []string{"条件"}
	for _, group := range groups {
		header = append(header, group.Label)
	}
	var lines [][]string
	for _, d := range differences {
		line := []string{d.Key}
		for _, values := range d.Values {
			line = append(line, summarizeValues(values))
		}
		lines = append(lines, line)
	}
	fmt.Println("\n群の間で違う条件:")
	printTable(header, lines)
}

func summarizeValues(values []string) string {
	const shown = 3
	switch {
	case len(values) == 0:
		return "（なし）"
	case len(values) > shown:
		return fmt.Sprintf("%s ほか %d 種類", strings.Join(values[:shown], "、"), len(values)-shown)
	}
	return strings.Join(values, "、")
}

func printComparisonJSON(groups []record.Group, columns []preset.Metric, differences []difference) error {
	type statistics struct {
		N    int      `json:"n"`
		Mean *float64 `json:"mean"`
		SD   *float64 `json:"sd"`
		Min  *float64 `json:"min"`
		Max  *float64 `json:"max"`
	}
	type entry struct {
		Label      string                `json:"label"`
		Runs       []string              `json:"runs"`
		Empty      int                   `json:"emptyRuns"`
		Unrecorded int                   `json:"unrecordedRuns"`
		Metrics    map[string]statistics `json:"metrics"`
	}
	entries := make([]entry, len(groups))
	for i, group := range groups {
		e := entry{Label: group.Label, Runs: []string{}, Empty: group.Empty, Unrecorded: group.Unrecorded, Metrics: map[string]statistics{}}
		for _, run := range group.Runs {
			e.Runs = append(e.Runs, run.ID)
		}
		for _, metric := range columns {
			s := group.Statistics[metric.Name]
			if s.N == 0 {
				e.Metrics[metric.Name] = statistics{}
				continue
			}
			e.Metrics[metric.Name] = statistics{s.N, &s.Mean, s.SD, &s.Min, &s.Max}
		}
		entries[i] = e
	}
	return printJSON(map[string]any{"groups": entries, "differences": differences})
}

// ---- export

var exportHeaders = map[string][]string{
	"events":   {"server", "run", "at", "type", "player", "uuid", "gamemode", "world", "x", "y", "z", "detail"},
	"samples":  {"server", "run", "at", "player", "uuid", "gamemode", "world", "x", "y", "z", "health", "food", "saturation", "xp_level", "detail"},
	"sessions": {"server", "run", "player", "uuid", "started_at", "ended_at", "reason", "totals"},
}

func setupExport(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	when := periodFlags(flags)
	kind := flags.String("kind", "events", "")
	format := flags.String("format", "csv", "")
	output := flags.String("o", "", "")
	return func(ctx context.Context, args []string) (err error) {
		if exportHeaders[*kind] == nil {
			return usagef("--kind には events、samples、sessions のどれかを指定してください")
		}
		if *format != "csv" && *format != "json" {
			return usagef("--format には csv か json を指定してください")
		}
		ids, err := targetIDs(selected, args)
		if err != nil {
			return err
		}
		var filter record.EventFilter
		if filter.Period, err = when.parse(); err != nil {
			return err
		}
		index, runs, err := openRuns(ctx, record.Filter{ServerIDs: ids})
		if err != nil {
			return err
		}
		defer index.Close()
		out := io.Writer(os.Stdout)
		if *output != "" {
			// 既にあるファイルを、確認なしに上書きしない
			file, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, file.Close()) }()
			out = file
		}
		return export(ctx, index, runs, *kind, filter, newExporter(out, *kind, *format))
	}
}

type exporter struct {
	header []string
	csv    *csv.Writer
	json   *json.Encoder
}

func newExporter(out io.Writer, kind, format string) *exporter {
	e := &exporter{header: exportHeaders[kind]}
	if format == "json" {
		e.json = json.NewEncoder(out)
		e.json.SetEscapeHTML(false)
	} else {
		e.csv = csv.NewWriter(out)
		e.csv.Write(e.header) // 失敗は、最後の Flush の後にまとめて確かめる
	}
	return e
}

func (e *exporter) write(fields map[string]any) error {
	if e.json != nil {
		return e.json.Encode(fields)
	}
	line := make([]string, len(e.header))
	for i, name := range e.header {
		switch value := fields[name].(type) {
		case nil:
		case string:
			line[i] = value
		case float64:
			line[i] = csvNumber(&value)
		default:
			text, err := json.Marshal(value)
			if err != nil {
				return err
			}
			line[i] = string(text)
		}
	}
	return e.csv.Write(line)
}

func export(ctx context.Context, index *record.Index, runs []record.Run, kind string, filter record.EventFilter, out *exporter) error {
	byKey := map[string]record.Run{}
	for _, run := range runs {
		byKey[run.Key] = run
	}
	each := index.EachEvent
	if kind == "samples" {
		each = index.EachSample
	}
	var err error
	if kind == "sessions" {
		err = exportSessions(ctx, index, runs, filter, out)
	} else {
		err = each(ctx, runs, filter, func(event record.Event) error {
			fields := map[string]any{}
			if err := json.Unmarshal(event.Data, &fields); err != nil {
				return err
			}
			run := byKey[event.RunKey]
			if out.csv != nil {
				fields = flattenRow(fields)
			}
			fields["server"], fields["run"] = run.Server, run.ID
			return out.write(fields)
		})
	}
	if err == nil && out.csv != nil {
		out.csv.Flush()
		err = out.csv.Error()
	}
	return err
}

// flattenRow は、よく使う項目を列に分け、残りを detail にまとめる。
func flattenRow(fields map[string]any) map[string]any {
	row, detail := map[string]any{}, map[string]any{}
	for name, value := range fields {
		switch name {
		case "player":
			player, _ := value.(map[string]any)
			row["player"], row["uuid"] = player["name"], player["uuid"]
		case "pos":
			pos, _ := value.(map[string]any)
			for _, axis := range []string{"world", "x", "y", "z"} {
				row[axis] = pos[axis]
			}
		case "at", "type", "gamemode", "health", "food", "saturation":
			row[name] = value
		case "xpLevel":
			row["xp_level"] = value
		case "v", "instance", "seq", "tick", "session":
		default:
			detail[name] = value
		}
	}
	if row["type"] != "sample" { // events では、これらは列ではなく固有の項目
		for _, name := range []string{"health", "food", "saturation"} {
			if value, ok := fields[name]; ok {
				detail[name] = value
			}
		}
	}
	if len(detail) > 0 {
		row["detail"] = detail
	}
	return row
}

func exportSessions(ctx context.Context, index *record.Index, runs []record.Run, filter record.EventFilter, out *exporter) error {
	players, err := index.Players(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		sessions, err := index.Sessions(ctx, run.Key)
		if err != nil {
			return err
		}
		for _, session := range sessions {
			if !filter.Contains(session.StartedAt) {
				continue
			}
			fields := map[string]any{
				"server": run.Server, "run": run.ID, "player": players[session.Player].Name, "uuid": session.Player,
				"started_at": session.StartedAt.Format(time.RFC3339Nano), "ended_at": nil, "reason": session.Reason, "totals": nil,
			}
			if session.EndedAt != nil {
				fields["ended_at"] = session.EndedAt.Format(time.RFC3339Nano)
			}
			if session.Totals != nil {
				fields["totals"] = session.Totals
			}
			if err := out.write(fields); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- rebuild / prune

func setupRebuild(*flag.FlagSet) runFunc {
	return func(ctx context.Context, _ []string) error {
		index, err := record.Rebuild(ctx, progress)
		if err != nil {
			return err
		}
		defer index.Close()
		runs, err := index.Runs(ctx, record.Filter{})
		if err != nil {
			return err
		}
		fmt.Printf("%d 件の起動回を取り込み直しました\n", len(runs))
		return nil
	}
}

func setupPrune(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	keep := flags.Int("keep", 0, "")
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		if *keep < 0 {
			return usagef("--keep には 1 以上の整数を指定してください")
		}
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		plans := map[string][]string{}
		var rows [][]string
		for _, name := range names {
			srv, err := server.Load(name)
			if err != nil {
				return err
			}
			ids, err := fleet.StaleRuns(srv, *keep)
			if err != nil {
				return err
			}
			for _, id := range ids {
				size, err := server.DirSize(srv.RunDir(id))
				if err != nil {
					return err
				}
				rows = append(rows, []string{name, id, sys.FormatBytes(size)})
			}
			plans[name] = ids
		}
		if len(rows) == 0 {
			fmt.Println("削除する起動回はありません")
			return nil
		}
		printTable([]string{"サーバー", "起動回", "サイズ"}, rows)
		question := fmt.Sprintf("この %d 件の記録（コンソール、出来事、状態）を削除しますか？ 元に戻せません", len(rows))
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		outcomes := runBatch(names, 1, func(name string) (int, error) {
			srv, err := server.Load(name)
			if err != nil {
				return 0, err
			}
			return len(plans[name]), fleet.RemoveRuns(ctx, srv, plans[name], progress)
		})
		return reportOutcomes(outcomes, false, func(name string, count int) string {
			return fmt.Sprintf("%s: %d 件を削除しました", name, count)
		})
	}
}
