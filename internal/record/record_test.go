package record

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var start = time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)

func quiet(string, ...any) {}

func openIndex(t *testing.T) *Index {
	t.Helper()
	index, err := Open(t.Context(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	return index
}

func newServer(t *testing.T, name string) server.Server {
	t.Helper()
	srv := server.Server{Name: name, Record: server.Record{Schema: 1, ID: "id-" + name}}
	if err := os.MkdirAll(srv.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := sys.WriteJSON(filepath.Join(srv.Dir(), "server.json"), srv.Record, 0o600); err != nil {
		t.Fatal(err)
	}
	return srv
}

// fixture は、記録のある起動回1つ。
type fixture struct {
	t   *testing.T
	srv server.Server
	run server.Run
	seq map[string]int
}

func newRun(t *testing.T, srv server.Server, id string, log preset.Log) *fixture {
	t.Helper()
	f := &fixture{t: t, srv: srv, seq: map[string]int{}, run: server.Run{
		Schema: 1, ID: id, ServerID: srv.ID, StartedAt: start, Settings: server.Settings{Log: log},
	}}
	if err := os.MkdirAll(srv.RunDir(id), 0o755); err != nil {
		t.Fatal(err)
	}
	f.save()
	f.status("recording")
	return f
}

func (f *fixture) save() {
	f.t.Helper()
	if err := f.srv.SaveRun(f.run); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) status(state string) {
	f.t.Helper()
	if err := sys.WriteJSON(filepath.Join(f.srv.RunDir(f.run.ID), "recorder.json"), Status{Schema: 1, State: state}, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) finish() {
	f.t.Helper()
	ended := start.Add(time.Hour)
	f.run.EndedAt, f.run.EndReason = &ended, server.EndStopped
	f.status(StateClosed)
	f.save()
}

func (f *fixture) raw(file, text string) {
	f.t.Helper()
	out, err := os.OpenFile(filepath.Join(f.srv.RunDir(f.run.ID), file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		f.t.Fatal(err)
	}
	defer out.Close()
	if _, err := out.WriteString(text); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) line(file, kind, player, extra string) string {
	f.seq[file]++
	if extra != "" {
		extra = "," + extra
	}
	at := start.Add(time.Duration(f.seq[file]) * time.Second).Format(time.RFC3339Nano)
	return fmt.Sprintf(`{"v":1,"instance":"i","seq":%d,"at":%q,"tick":1,"type":%q,"player":{"uuid":"u-%s","name":%q},"session":"s-%s"%s}`+"\n",
		f.seq[file], at, kind, player, player, player, extra)
}

func (f *fixture) event(kind, player, extra string) {
	f.t.Helper()
	f.raw(eventsFile, f.line(eventsFile, kind, player, extra))
}

func allOn() preset.Log {
	log := preset.Log{Events: map[string]bool{}, Samples: preset.Samples{IntervalSec: 10}}
	for _, name := range []string{"death", "advancement", "block_break", "block_place", "craft", "kill"} {
		log.Events[name] = true
	}
	return log
}

func (x *Index) cells(t *testing.T, metrics ...preset.Metric) []Row {
	t.Helper()
	runs, err := x.Runs(t.Context(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	set := CollectMetrics(runs, &preset.Log{Metrics: metrics})
	rows, err := x.Report(t.Context(), runs, set, ByPlayer)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// value は、行の項目の値を返す。記録なしなら "なし"。
func value(row Row, name, agg string) string {
	v, ok := row.Cells[name].Value(agg)
	if !ok {
		return "なし"
	}
	return fmt.Sprint(v)
}

func scalars(t *testing.T, text string) []preset.Scalar {
	t.Helper()
	var values []preset.Scalar
	if err := json.Unmarshal([]byte(text), &values); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestMeasure(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	f := newRun(t, newServer(t, "a"), "r1", allOn())
	for _, player := range []string{"Kai", "Sora"} {
		f.event("session_start", player, "")
	}
	f.event("block_break", "Kai", `"block":{"type":"minecraft:stone"}`)
	f.event("block_break", "Kai", `"block":{"type":"minecraft:diamond_ore"}`)
	f.event("craft", "Kai", `"item":"minecraft:stick","count":4,"via":"inventory"`)
	f.event("craft", "Kai", `"item":"minecraft:iron_ingot","count":9,"via":"furnace"`)
	f.event("craft", "Kai", `"item":"minecraft:torch","count":2,"via":null`)
	f.event("kill", "Kai", `"victim":{"type":"minecraft:zombie"}`)
	f.event("kill", "Kai", `"victim":{"type":"minecraft:player","name":"Sora"}`)
	f.event("advancement", "Kai", `"announced":true`)
	f.event("advancement", "Kai", `"announced":false`)
	f.event("death", "Sora", `"damageType":"minecraft:arrow","killer":{"type":"minecraft:skeleton"}`)
	f.event("death", "Sora", `"damageType":"minecraft:fall","killer":null`)
	// 累計なので、最後の行だけを使う
	f.event("totals", "Kai", `"totals":{"playTicks":1200,"distanceCm":{"walk":100,"sprint":50},"damageTaken":1}`)
	f.event("session_end", "Kai", `"reason":"quit","totals":{"playTicks":2400,"distanceCm":{"walk":300,"sprint":50},"damageTaken":null}`)
	for _, health := range []string{"20", "10", "null"} {
		f.raw(samplesFile, f.line(samplesFile, "sample", "Kai", `"health":`+health))
	}
	f.finish()

	index := openIndex(t)
	defer index.Close()
	rows := index.cells(t,
		preset.Metric{Name: "diamonds", Source: preset.SourceEvents, Type: "block_break", Agg: preset.AggCount,
			Where: map[string][]preset.Scalar{"block.type": scalars(t, `["minecraft:diamond_ore","minecraft:deepslate_diamond_ore"]`)}},
		preset.Metric{Name: "walked", Source: preset.SourceTotals, Field: "distanceCm.walk", Agg: preset.AggSum},
	)
	if len(rows) != 2 || rows[0].Label != "Kai" || rows[1].Label != "Sora" {
		t.Fatalf("行 = %+v", rows)
	}
	for _, c := range []struct{ name, agg, kai, sora string }{
		{"play_time", preset.AggSum, "2400", "なし"}, // Sora の累計は、まだ1行もない
		{"distance", preset.AggSum, "350", "なし"},
		{"damage_taken", preset.AggSum, "なし", "なし"},
		{"blocks_broken", preset.AggCount, "2", "0"},
		{"crafted", preset.AggSum, "6", "0"},
		{"mob_kills", preset.AggCount, "1", "0"},
		{"player_kills", preset.AggCount, "1", "0"},
		{"advancements", preset.AggCount, "1", "0"},
		{"deaths", preset.AggCount, "0", "2"},
		{"health_avg", preset.AggAvg, "15", "なし"},
		{"health_min", preset.AggMin, "10", "なし"},
		{"diamonds", preset.AggCount, "1", "0"},
		{"walked", preset.AggSum, "300", "なし"},
	} {
		if kai, sora := value(rows[0], c.name, c.agg), value(rows[1], c.name, c.agg); kai != c.kai || sora != c.sora {
			t.Errorf("%s = %s, %s、期待は %s, %s", c.name, kai, sora, c.kai, c.sora)
		}
	}
	if want := map[string]int{"minecraft:arrow / minecraft:skeleton": 1, "minecraft:fall": 1}; !reflect.DeepEqual(rows[1].Causes, want) {
		t.Errorf("死因 = %v", rows[1].Causes)
	}
}

// 記録を切っていた起動回は、0 ではなく「記録なし」にする。
func TestNotRecorded(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	srv := newServer(t, "a")
	off := allOn()
	off.Events["block_break"] = false
	first := newRun(t, srv, "r1", off)
	first.event("session_start", "Kai", "")
	first.finish()
	index := openIndex(t)
	if got := value(index.cells(t)[0], "blocks_broken", preset.AggCount); got != "なし" {
		t.Errorf("記録していない項目 = %s", got)
	}
	// 設定に mob_target がないのは、対応する前の起動回
	targeted := preset.Metric{Name: "targeted", Source: preset.SourceEvents, Type: "mob_target_end", Agg: preset.AggCount}
	joined := preset.Metric{Name: "joined", Source: preset.SourceEvents, Type: "session_start", Agg: preset.AggCount}
	row := index.cells(t, targeted, joined)[0]
	if got := value(row, "targeted", preset.AggCount); got != "なし" {
		t.Errorf("対応する前の起動回の項目 = %s", got)
	}
	if got := value(row, "joined", preset.AggCount); got != "1" {
		t.Errorf("いつも記録する項目 = %s", got)
	}
	index.Close()

	second := newRun(t, srv, "r2", allOn())
	second.event("session_start", "Kai", "")
	second.event("block_break", "Kai", "")
	second.finish()
	third := newRun(t, srv, "r3", allOn()) // log4mc が動いていない起動回
	if err := os.Remove(filepath.Join(srv.RunDir("r3"), "recorder.json")); err != nil {
		t.Fatal(err)
	}
	third.run.EndedAt = &start
	third.save()
	index = openIndex(t)
	defer index.Close()
	row = index.cells(t)[0]
	if got := value(row, "blocks_broken", preset.AggCount); got != "1" || !row.Cells["blocks_broken"].Partial || row.Cells["deaths"].Partial || row.Runs != 2 {
		t.Errorf("一部だけの記録 = %s、%+v", got, row)
	}
	runs, err := index.Runs(t.Context(), Filter{})
	if err != nil || len(runs) != 3 || !slices.Equal(runs[2].Gaps(), []string{"記録なし"}) || runs[1].Gaps() != nil {
		t.Errorf("起動回 = %+v, %v", runs, err)
	}
}

func dump(t *testing.T, index *Index) string {
	t.Helper()
	runs, err := index.Runs(t.Context(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, run := range runs {
		sessions, err := index.Sessions(t.Context(), run.Key)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&out, run.Key, run.EndReason, run.BadLines, run.MissingLines, run.Gaps(), sessions)
	}
	players, err := index.Players(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&out, players)
	visit := func(e Event) error { _, err := fmt.Fprintln(&out, e.Seq, e.Type, string(e.Data)); return err }
	if err := index.EachEvent(t.Context(), runs, EventFilter{}, visit); err != nil {
		t.Fatal(err)
	}
	if err := index.EachSample(t.Context(), runs, EventFilter{}, visit); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestIncrementalImport(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	srv := newServer(t, "a")
	f := newRun(t, srv, "r1", allOn())
	f.event("session_start", "Kai", "")
	half := f.line(eventsFile, "block_break", "Kai", "")
	f.raw(eventsFile, half[:20])

	count := func() (events int, run Run) {
		index := openIndex(t)
		defer index.Close()
		runs, err := index.Runs(t.Context(), Filter{})
		if err != nil || len(runs) != 1 {
			t.Fatalf("起動回 = %+v, %v", runs, err)
		}
		if err := index.EachEvent(t.Context(), runs, EventFilter{}, func(Event) error { events++; return nil }); err != nil {
			t.Fatal(err)
		}
		return events, runs[0]
	}
	if events, run := count(); events != 1 || run.BadLines != 0 || run.EndedAt != nil {
		t.Errorf("書きかけの行がある間: %d 件、%+v", events, run)
	}
	f.raw(eventsFile, half[20:])
	if events, _ := count(); events != 2 {
		t.Errorf("続きを取り込んだ後: %d 件", events)
	}
	f.raw(eventsFile, "壊れた行\n"+`{"v":2,"instance":"i","seq":9,"at":"2026-12-26T01:00:00Z","type":"x"}`+"\n")
	f.line(eventsFile, "death", "Kai", "") // 書けずに捨てられた行
	f.event("death", "Kai", "")
	f.finish()
	events, run := count()
	if events != 3 || run.BadLines != 2 || run.MissingLines != 1 || run.EndedAt == nil {
		t.Errorf("終わった後: %d 件、%+v", events, run)
	}
	if want := []string{"1 行を書けなかった", "2 行を読めない"}; !slices.Equal(run.Gaps(), want) {
		t.Errorf("欠け = %v", run.Gaps())
	}

	index := openIndex(t)
	before := dump(t, index)
	index.Close()
	index, err := Rebuild(t.Context(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	if after := dump(t, index); after != before {
		t.Errorf("作り直すと結果が変わる:\n%s\n---\n%s", before, after)
	}
	index.Close()

	// 壊れたファイルは、黙って作り直す
	if err := os.WriteFile(indexPath(), []byte(strings.Repeat("壊れた", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	index = openIndex(t)
	if after := dump(t, index); after != before {
		t.Errorf("壊れた後の結果が違う:\n%s", after)
	}
	index.Close()

	// 消した起動回は、集計からも消える
	if err := os.RemoveAll(srv.RunDir("r1")); err != nil {
		t.Fatal(err)
	}
	index = openIndex(t)
	defer index.Close()
	if left := dump(t, index); strings.Contains(left, "death") || strings.Contains(left, "r1") {
		t.Errorf("消した起動回が残っている:\n%s", left)
	}
}

func TestBatches(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	defer func(old int) { batchLines = old }(batchLines)
	batchLines = 100
	f := newRun(t, newServer(t, "a"), "r1", allOn())
	var text strings.Builder
	text.WriteString(f.line(eventsFile, "session_start", "Kai", ""))
	for range batchLines + 10 {
		text.WriteString(f.line(eventsFile, "block_break", "Kai", ""))
	}
	f.raw(eventsFile, text.String())
	f.finish()
	index := openIndex(t)
	defer index.Close()
	if got := value(index.cells(t)[0], "blocks_broken", preset.AggCount); got != fmt.Sprint(batchLines+10) {
		t.Errorf("件数 = %s", got)
	}
}

func TestEventFilter(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	f := newRun(t, newServer(t, "a"), "r1", allOn())
	f.event("session_start", "Kai", "") // 1秒
	f.event("death", "Kai", "")         // 2秒
	f.event("death", "Sora", "")        // 3秒
	f.event("block_break", "Sora", "")  // 4秒
	index := openIndex(t)
	defer index.Close()
	runs, err := index.Runs(t.Context(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		filter EventFilter
		want   []int64
	}{
		"全部":    {EventFilter{}, []int64{1, 2, 3, 4}},
		"種類":    {EventFilter{Types: []string{"death"}}, []int64{2, 3}},
		"プレイヤー": {EventFilter{Players: []string{"u-Sora"}, Types: []string{"death"}}, []int64{3}},
		"期間":    {EventFilter{Since: start.Add(2 * time.Second), Until: start.Add(4 * time.Second)}, []int64{2, 3}},
		"最後の2件": {EventFilter{Last: 2}, []int64{3, 4}},
	} {
		var got []int64
		if err := index.EachEvent(t.Context(), runs, c.filter, func(e Event) error { got = append(got, e.Seq); return nil }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s = %v、期待は %v", name, got, c.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	if s := Describe([]float64{2, 4, 6}); s.N != 3 || s.Mean != 4 || *s.SD != 2 || s.Min != 2 || s.Max != 6 {
		t.Errorf("分布 = %+v", s)
	}
	if s := Describe([]float64{5}); s.N != 1 || s.SD != nil {
		t.Errorf("1件の分布 = %+v", s)
	}
	if s := Describe(nil); s.N != 0 {
		t.Errorf("0件の分布 = %+v", s)
	}
}

func TestMergeAverage(t *testing.T) {
	a := Cell{Recorded: true, Sum: 10, N: 1, Min: 10, Max: 10}
	b := Cell{Recorded: true, Sum: 60, N: 3, Min: 15, Max: 25}
	merged := a.Merge(Cell{Recorded: true}).Merge(b) // 平均の平均ではなく、全体の平均
	avg, _ := merged.Value(preset.AggAvg)
	low, _ := merged.Value(preset.AggMin)
	high, _ := merged.Value(preset.AggMax)
	if avg != 17.5 || low != 10 || high != 25 || merged.Partial {
		t.Errorf("合成 = %+v", merged)
	}
	if merged := a.Merge(Cell{}); !merged.Partial || merged.N != 1 {
		t.Errorf("記録なしとの合成 = %+v", merged)
	}
}

func TestPerHour(t *testing.T) {
	cells := map[string]Cell{"play_time": {Recorded: true, Sum: 36000, N: 1}, "x": {Recorded: true, Sum: 5, N: 5}}
	if v, ok := PerHour(cells, preset.Metric{Name: "x", Agg: preset.AggCount}); !ok || v != 10 {
		t.Errorf("1時間あたり = %v, %v", v, ok)
	}
	if v, _ := PerHour(cells, preset.Metric{Name: "x", Agg: preset.AggAvg}); v != 1 {
		t.Errorf("平均は直さない = %v", v)
	}
	delete(cells, "play_time")
	if _, ok := PerHour(cells, preset.Metric{Name: "x", Agg: preset.AggCount}); ok {
		t.Error("プレイ時間がないのに、1時間あたりを求めた")
	}
}

func TestMetricConflict(t *testing.T) {
	metric := func(label, field string) preset.Metric {
		return preset.Metric{Name: "x", Label: label, Source: preset.SourceTotals, Field: field, Agg: preset.AggSum}
	}
	run := func(m preset.Metric) Run {
		return Run{Run: server.Run{Settings: server.Settings{Log: preset.Log{Metrics: []preset.Metric{m}}}}}
	}
	set := CollectMetrics([]Run{run(metric("古い", "a")), run(metric("新しい", "a"))}, nil)
	if len(set.Warnings) != 0 || set.List[len(set.List)-1].Label != "新しい" {
		t.Errorf("表示名だけの違い = %+v", set)
	}
	if set := CollectMetrics([]Run{run(metric("", "a")), run(metric("", "b"))}, nil); len(set.Warnings) != 1 {
		t.Errorf("定義の違い = %v", set.Warnings)
	}
}
