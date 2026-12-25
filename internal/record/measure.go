package record

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/preset"
)

// Cell は、後から足し合わせられる形の集計値。平均も正しく合成できるよう、合計と件数を持つ。
type Cell struct {
	Recorded bool // 記録を取っていたかどうか。取っていなければ、0 ではなく「記録なし」
	Partial  bool // 足し合わせたものの一部に、記録がない
	Sum      float64
	N        int64
	Min, Max float64
}

// Merge は2つの集計値を合わせる。
func (c Cell) Merge(other Cell) Cell {
	if !c.Recorded || !other.Recorded {
		if other.Recorded {
			c = other
		}
		c.Partial = c.Recorded
		return c
	}
	merged := Cell{Recorded: true, Partial: c.Partial || other.Partial, Sum: c.Sum + other.Sum, N: c.N + other.N, Min: c.Min, Max: c.Max}
	if c.N == 0 || other.N > 0 && other.Min < c.Min {
		merged.Min = other.Min
	}
	if c.N == 0 || other.N > 0 && other.Max > c.Max {
		merged.Max = other.Max
	}
	return merged
}

// Value は、集計のしかたに応じた値を返す。記録がなければ false。
func (c Cell) Value(agg string) (float64, bool) {
	if !c.Recorded {
		return 0, false
	}
	switch agg {
	case preset.AggCount:
		return float64(c.N), true
	case preset.AggSum:
		return c.Sum, true
	}
	if c.N == 0 {
		return 0, false // 平均、最小、最大は、1件もなければ決まらない
	}
	switch agg {
	case preset.AggAvg:
		return c.Sum / float64(c.N), true
	case preset.AggMin:
		return c.Min, true
	}
	return c.Max, true
}

// Measurement は、起動回1つの、プレイヤーごとの集計値。
type Measurement struct {
	Run      Run
	Sessions map[string]int             // プレイヤーごとの参加回数
	Cells    map[string]map[string]Cell // プレイヤー → 項目名 → 値
	Causes   map[string]map[string]int  // プレイヤー → 死因 → 回数
}

// Measure は、起動回1つを集計する。
func (x *Index) Measure(ctx context.Context, run Run, metrics []preset.Metric) (Measurement, error) {
	m := Measurement{Run: run, Sessions: map[string]int{}, Cells: map[string]map[string]Cell{}, Causes: map[string]map[string]int{}}
	sessions, err := x.Sessions(ctx, run.Key)
	if err != nil {
		return m, err
	}
	for _, session := range sessions {
		m.Sessions[session.Player]++
	}
	for player := range m.Sessions {
		m.Cells[player] = map[string]Cell{}
	}
	for _, metric := range metrics {
		cells := map[string]Cell{}
		if recorded(run, metric) {
			if metric.Source == preset.SourceTotals {
				cells = sumTotals(sessions, metric.Field)
			} else if cells, err = x.query(ctx, run.Key, metric); err != nil {
				return m, fmt.Errorf("集計項目 %s: %w", metric.Name, err)
			}
			for player := range m.Sessions { // 参加したのに行がなければ、0 回だったということ
				if _, ok := cells[player]; !ok {
					cells[player] = Cell{Recorded: true}
				}
			}
		}
		for player := range m.Sessions {
			m.Cells[player][metric.Name] = cells[player]
		}
	}
	return m, x.countCauses(ctx, run.Key, m.Causes)
}

// condition は、項目の値がどれかに一致するという条件を SQL にする。
func condition(field string, values []preset.Scalar, exclude bool) (string, []any) {
	args := []any{"$." + field}
	for _, value := range values {
		args = append(args, value.SQL())
	}
	const extract = "json_extract(data, ?)"
	list := placeholders(len(values))
	if exclude { // 値が null の行は「一致しない」とみなして残す
		return fmt.Sprintf("coalesce(%s NOT IN (%s), 1)", extract, list), args
	}
	return fmt.Sprintf("%s IN (%s)", extract, list), args
}

// query は、events か samples の行をプレイヤーごとに集計する。
func (x *Index) query(ctx context.Context, runKey string, metric preset.Metric) (map[string]Cell, error) {
	value, args := "1", []any{}
	if metric.Field != "" {
		value, args = "json_extract(data, ?)", []any{"$." + metric.Field}
	}
	table, where := "samples", []string{"run_id = ?", "player IS NOT NULL"}
	args = append(args, runKey)
	if metric.Source == preset.SourceEvents {
		table, where = "events", append(where, "type = ?")
		args = append(args, metric.Type)
	}
	for i, conditions := range []map[string][]preset.Scalar{metric.Where, metric.Exclude} {
		for _, field := range slices.Sorted(maps.Keys(conditions)) {
			text, more := condition(field, conditions[field], i == 1)
			where, args = append(where, text), append(args, more...)
		}
	}
	rows, err := x.db.QueryContext(ctx, fmt.Sprintf(`SELECT player, count(v), coalesce(total(v), 0), coalesce(min(v + 0.0), 0), coalesce(max(v + 0.0), 0)
		FROM (SELECT player, %s AS v FROM %s WHERE %s) GROUP BY player`, value, table, strings.Join(where, " AND ")), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cells := map[string]Cell{}
	for rows.Next() {
		var player string
		cell := Cell{Recorded: true}
		if err := rows.Scan(&player, &cell.N, &cell.Sum, &cell.Min, &cell.Max); err != nil {
			return nil, err
		}
		cells[player] = cell
	}
	return cells, rows.Err()
}

// sumTotals は、各セッションの最後の累計を足し合わせる。
func sumTotals(sessions []Session, field string) map[string]Cell {
	cells := map[string]Cell{}
	for _, session := range sessions {
		cell := Cell{}
		if value, ok := lookup(session.Totals, field); ok {
			cell = Cell{Recorded: true, Sum: value, N: 1, Min: value, Max: value}
		}
		if current, ok := cells[session.Player]; ok {
			cell = current.Merge(cell)
		}
		cells[session.Player] = cell
	}
	return cells
}

// lookup は、`distanceCm.walk` のような道筋で値を取り出す。
// 行き先が表なら、中の値を足し合わせる（distanceCm は、移動手段ごとの距離の表）。
func lookup(totals map[string]any, field string) (float64, bool) {
	var value any = totals
	for name := range strings.SplitSeq(field, ".") {
		table, ok := value.(map[string]any)
		if !ok {
			return 0, false
		}
		value = table[name]
	}
	switch value := value.(type) {
	case float64:
		return value, true
	case map[string]any:
		sum, found := 0.0, false
		for _, entry := range value {
			if number, ok := entry.(float64); ok {
				sum, found = sum+number, true
			}
		}
		return sum, found || len(value) == 0
	}
	return 0, false
}

func (x *Index) countCauses(ctx context.Context, runKey string, causes map[string]map[string]int) error {
	rows, err := x.db.QueryContext(ctx, `SELECT player, coalesce(json_extract(data, '$.damageType'), '不明'),
		coalesce(json_extract(data, '$.killer.type'), ''), count(*)
		FROM events WHERE run_id = ? AND type = 'death' AND player IS NOT NULL GROUP BY 1, 2, 3`, runKey)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var player, cause, killer string
		var count int
		if err := rows.Scan(&player, &cause, &killer, &count); err != nil {
			return err
		}
		if killer != "" {
			cause += " / " + killer
		}
		if causes[player] == nil {
			causes[player] = map[string]int{}
		}
		causes[player][cause] += count
	}
	return rows.Err()
}
