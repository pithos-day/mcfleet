package cli

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/record"
)

var compareCommands = []command{
	{
		"compare", "<群> <群>..." + reportUsage,
		"起動回を1件として群を比べる。群は、サーバー名、tag:<タグ>、run:<起動回> をカンマでつなぐ。名前=... で名前を付けられる", setupCompare,
	},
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
