package record

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/pithos-day/mcfleet/internal/preset"
)

// MetricSet は、起動回ごとの集計項目の定義をまとめたもの。
type MetricSet struct {
	// List は表示する順の項目。定義が起動回によって違うときは、新しい起動回のもの。
	List []preset.Metric
	// override は --log-preset の指定。nil なら、起動回に写した設定を使う。
	override *preset.Log
	// only は、計算する項目の名前。nil なら全部。
	only     []string
	Warnings []string
}

// Only は、計算する項目を絞る。1時間あたりの値に要るプレイ時間は、いつも残す。
func (s MetricSet) Only(names ...string) MetricSet {
	s.only = append([]string{preset.MetricPlayTime}, names...)
	return s
}

func (s MetricSet) forRun(run Run) []preset.Metric {
	log := run.Settings.Log
	if s.override != nil {
		log = *s.override
	}
	metrics := slices.Concat(preset.BuiltinMetrics, log.Metrics)
	if s.only == nil {
		return metrics
	}
	return slices.DeleteFunc(metrics, func(metric preset.Metric) bool { return !slices.Contains(s.only, metric.Name) })
}

// CollectMetrics は、起動回の設定にある独自の項目を集める。
func CollectMetrics(runs []Run, override *preset.Log) MetricSet {
	set := MetricSet{List: slices.Clone(preset.BuiltinMetrics), override: override}
	if override != nil {
		set.List = append(set.List, override.Metrics...)
		return set
	}
	seen := map[string]preset.Metric{}
	for _, run := range slices.Backward(runs) {
		for _, metric := range run.Settings.Log.Metrics {
			known, ok := seen[metric.Name]
			if !ok {
				seen[metric.Name] = metric
				set.List = append(set.List, metric)
				continue
			}
			known.Label = metric.Label // 表示名だけの違いは、値に影響しない
			warning := fmt.Sprintf("集計項目 %s の定義が、起動回によって違います。--log-preset で1つにそろえられます", metric.Name)
			if !reflect.DeepEqual(known, metric) && !slices.Contains(set.Warnings, warning) {
				set.Warnings = append(set.Warnings, warning)
			}
		}
	}
	return set
}

// Row は、集計表の1行。
type Row struct {
	Key, Label string
	Runs       int
	Cells      map[string]Cell
	Causes     map[string]int
}

func (r *Row) add(cells map[string]Cell, causes map[string]int) {
	for name, cell := range cells {
		if current, ok := r.Cells[name]; ok {
			cell = current.Merge(cell)
		}
		r.Cells[name] = cell
	}
	for cause, count := range causes {
		r.Causes[cause] += count
	}
}

// 集計表の行の分け方。
const (
	ByPlayer = "player"
	ByServer = "server"
	ByRun    = "run"
)

// Report は、起動回をまとめて集計し、行ごとの値を返す。
func (x *Index) Report(ctx context.Context, runs []Run, metrics MetricSet, by string) ([]Row, error) {
	players, err := x.Players(ctx)
	if err != nil {
		return nil, err
	}
	rows := map[string]*Row{}
	var order []string
	for _, run := range runs {
		measured, err := x.Measure(ctx, run, metrics.forRun(run))
		if err != nil {
			return nil, err
		}
		counted := map[string]bool{} // この起動回を数え終わった行
		for _, player := range slices.Sorted(maps.Keys(measured.Cells)) {
			key, label := player, players[player].Name
			switch by {
			case ByServer:
				key, label = run.ServerID, run.Server
			case ByRun:
				key, label = run.Key, run.Server+" "+run.ID
			}
			row := rows[key]
			if row == nil {
				row = &Row{Key: key, Label: label, Cells: map[string]Cell{}, Causes: map[string]int{}}
				rows[key], order = row, append(order, key)
			}
			if !counted[key] {
				counted[key] = true
				row.Runs++
			}
			row.add(measured.Cells[player], measured.Causes[player])
		}
	}
	result := make([]Row, len(order))
	for i, key := range order {
		result[i] = *rows[key]
	}
	if by != ByRun { // 起動回は、古い順のまま
		slices.SortStableFunc(result, func(a, b Row) int { return cmp.Compare(a.Label, b.Label) })
	}
	return result, nil
}

const ticksPerHour = 20 * 60 * 60

// PerHour は、プレイ時間1時間あたりに直した値を返す。
// 平均などの、時間に比例しない値と、プレイ時間そのものは、直さずに返す。
func PerHour(cells map[string]Cell, metric preset.Metric) (float64, bool) {
	value, ok := cells[metric.Name].Value(metric.Agg)
	if !ok || !Accumulates(metric) || metric.Name == preset.MetricPlayTime {
		return value, ok
	}
	ticks, ok := cells[preset.MetricPlayTime].Value(preset.AggSum)
	if !ok || ticks <= 0 {
		return 0, false
	}
	return value * ticksPerHour / ticks, true
}

// Accumulates は、長く動かすほど増える値かどうかを返す。
func Accumulates(metric preset.Metric) bool {
	return metric.Agg == preset.AggCount || metric.Agg == preset.AggSum
}

// Statistics は、起動回を1件とした値の分布。
type Statistics struct {
	N              int
	Mean, Min, Max float64
	// SD は標本標準偏差。2件以上ないと決まらない。
	SD *float64
}

func Describe(values []float64) Statistics {
	s := Statistics{N: len(values)}
	if s.N == 0 {
		return s
	}
	s.Min, s.Max = slices.Min(values), slices.Max(values)
	for _, value := range values {
		s.Mean += value / float64(s.N)
	}
	if s.N > 1 {
		squares := 0.0
		for _, value := range values {
			squares += (value - s.Mean) * (value - s.Mean)
		}
		sd := math.Sqrt(squares / float64(s.N-1))
		s.SD = &sd
	}
	return s
}

// Group は、比べる群の1つ。
type Group struct {
	Label string
	Runs  []Run // 参加者のいた起動回だけ
	// Empty は、参加者がいなかったので除いた起動回の数。Unrecorded は、記録がないので除いた数。
	Empty, Unrecorded int
	Statistics        map[string]Statistics // 項目名 → 分布
}

// Compare は、起動回を1件として、群の中での分布を求める。
func (x *Index) Compare(ctx context.Context, label string, runs []Run, metrics MetricSet, perHour bool) (Group, error) {
	group := Group{Label: label, Statistics: map[string]Statistics{}}
	values := map[string][]float64{}
	for _, run := range runs {
		if run.Status == nil {
			group.Unrecorded++
			continue
		}
		rows, err := x.Report(ctx, []Run{run}, metrics, ByRun)
		if err != nil {
			return group, err
		}
		if len(rows) == 0 {
			group.Empty++
			continue
		}
		group.Runs = append(group.Runs, run)
		for _, metric := range metrics.forRun(run) {
			value, ok := rows[0].Cells[metric.Name].Value(metric.Agg)
			if perHour {
				value, ok = PerHour(rows[0].Cells, metric)
			}
			if ok {
				values[metric.Name] = append(values[metric.Name], value)
			}
		}
	}
	for name, list := range values {
		group.Statistics[name] = Describe(list)
	}
	return group, nil
}
