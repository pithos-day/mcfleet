package cli

import (
	"cmp"
	"context"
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

	"github.com/pithos-day/mcfleet/internal/record"
)

var eventsCommands = []command{
	{
		"events", targetUsage + " [--player P]... [--type T,...] [--run 起動回] [--since 時刻] [--until 時刻] [-n 件数] [-f] [--json]",
		"出来事の一覧を表示する。-f は追い続ける。累計の途中経過（totals）とサーバーの負荷（server_load）は、--type で指定したときだけ表示する。時刻は 2026-12-26、2026-12-26T01:30、2h（2時間前から）の形", setupEvents,
	},
}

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
		ids, err := targetIDs(selected, args)
		if err != nil {
			return err
		}
		if *count < 0 {
			return usagef("-n には 0 以上の整数を指定してください（0 は全部）")
		}
		view := eventView{asJSON: *asJSON, runID: *runID, names: playerNames, serverIDs: ids, seen: map[string]int64{}}
		view.filter.Last = *count
		if *types != "" {
			view.filter.Types = strings.Split(*types, ",")
		} else {
			view.filter.ExceptTypes = []string{record.EventTotals, record.EventServerLoad} // 定期的な行が並ぶと、ほかの出来事が埋もれる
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
		if mob, ok := fields[name].(map[string]any); ok && name == "mob" {
			delete(mob, "id") // 個体の UUID。対になる行は --json で探す
		}
		if fields[name] != nil && !slices.Contains(commonFields, name) {
			parts = append(parts, name+"="+compact(tally(name, fields[name])))
		}
	}
	return strings.Join(parts, " ")
}

// tally は、爆発で壊れたブロック、死亡時に落とした物、参加したときの持ち物の長い一覧を、種類ごとの数にまとめる。
// 位置やエンチャント、持ち物の枠は --json で見る。ほかの項目は、そのまま返す。
func tally(name string, value any) any {
	key, ok := map[string]string{"blocks": "type", "drops": "item", "inventory": "item"}[name]
	list, isList := value.([]any)
	if !ok || !isList {
		return value
	}
	counts := map[string]float64{}
	for _, entry := range list {
		fields, _ := entry.(map[string]any)
		kind, ok := fields[key].(string)
		if !ok {
			return value
		}
		count, ok := fields["count"].(float64)
		if !ok {
			count = 1 // ブロックは、1件が1個
		}
		counts[compact(kind)] += count
	}
	totals := map[string]any{}
	for kind, count := range counts {
		totals[kind] = count
	}
	return totals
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
