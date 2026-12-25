package record

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

const logPreset = `
[events]
interact = false
[[metrics]]
name = "diamonds"
label = "ダイヤ"
source = "events"
type = "block_break"
where = { "block.type" = "minecraft:diamond_ore" }
agg = "count"
`

func setup(t *testing.T) *testutil.Fleet {
	f := testutil.NewFleet(t)
	jar := filepath.Join(f.Root, "dev", "log4mc.jar")
	testutil.WriteJar(t, jar, map[string]string{"plugin.yml": "name: log4mc"})
	f.WriteFile(filepath.Join(preset.UserDir(preset.KindServer), "p.toml"),
		"loader = \"paper\"\nlog_preset = \"l\"\nplugins = [\""+jar+"\"]\n")
	f.WriteFile(filepath.Join(preset.UserDir(preset.KindLog), "l.toml"), logPreset)
	return f
}

// recorder は、log4mc の代わりに、最後の起動回へ出来事を書く。
type recorder struct {
	t    *testing.T
	path string
	seq  int
	at   time.Time // ゼロなら今
}

func record(t *testing.T, name string) *recorder {
	t.Helper()
	return &recorder{t: t, path: filepath.Join(e2e.Load(t, name).RunDir(e2e.LatestRun(t, name).ID), "events.jsonl")}
}

func (r *recorder) event(kind, player, extra string) {
	r.t.Helper()
	r.seq++
	if extra != "" {
		extra = "," + extra
	}
	at := r.at
	if at.IsZero() {
		at = time.Now()
	}
	out, err := os.OpenFile(r.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		r.t.Fatal(err)
	}
	defer out.Close()
	fmt.Fprintf(out, `{"v":1,"instance":"i","seq":%d,"at":%q,"tick":1,"type":%q,"player":{"uuid":"u-%s","name":%q},"session":"s-%s","pos":{"world":"minecraft:overworld","x":1,"y":2,"z":3}%s}`+"\n",
		r.seq, at.Format(time.RFC3339Nano), kind, player, player, player, extra)
}

// play は、1人が参加し、ダイヤを数個掘って、1回死ぬ起動回を作る。
func (r *recorder) play(player string, diamonds, ticks int) {
	r.t.Helper()
	r.event("session_start", player, `"firstJoin":true`)
	for range diamonds {
		r.event("block_break", player, `"block":{"type":"minecraft:diamond_ore","x":1,"y":2,"z":3}`)
	}
	r.event("death", player, `"damageType":"minecraft:lava","killer":null`)
	r.event("session_end", player, fmt.Sprintf(`"reason":"quit","totals":{"playTicks":%d,"distanceCm":{"walk":12345}}`, ticks))
}

type runEntry struct {
	Server, ID string
	Players    int
	Recorder   *struct{ State string }
	Gaps       []string
}

func TestHandover(t *testing.T) {
	f := setup(t)
	f.Must("create", "a", "--preset", "p")
	f.Must("create", "v")
	f.Must("start", "--all")
	run := e2e.LatestRun(t, "a")
	dir := e2e.Load(t, "a").RunDir(run.ID)
	var config struct {
		Schema                     int
		ServerID, RunID, OutputDir string
		Events                     map[string]bool
		Samples, Load              struct{ IntervalSec int }
		Spectators                 *bool
	}
	if err := sys.ReadJSON(filepath.Join(dir, "recorder-config.json"), &config); err != nil {
		t.Fatal(err)
	}
	if config.Schema != 1 || config.ServerID != run.ServerID || config.RunID != run.ID || config.OutputDir != dir ||
		!config.Events["session"] || !config.Events["death"] || config.Events["interact"] || config.Events["chat"] || config.Samples.IntervalSec != 10 {
		t.Errorf("渡した設定 = %+v", config)
	}
	if config.Load.IntervalSec != 10 || config.Spectators == nil || *config.Spectators || !config.Events["mob_target"] {
		t.Errorf("渡した設定（log4mc 0.3.0 から） = %+v", config)
	}
	if len(run.Warnings) != 0 {
		t.Errorf("警告 = %v", run.Warnings)
	}
	if info := f.Must("info", "a"); !strings.Contains(info, "log4mc 0.0.1、記録中") {
		t.Errorf("info に記録の状態がない:\n%s", info)
	}
	// バニラには渡さない
	if vanilla := e2e.LatestRun(t, "v"); sys.Exists(filepath.Join(e2e.Load(t, "v").RunDir(vanilla.ID), "recorder-config.json")) {
		t.Error("バニラに log4mc の設定を渡した")
	}

	f.Must("exec", "a", "--", "say ひみつの話")
	f.Must("exec", "a", "--", "log Kai[/203.0.113.5:4000] logged in")
	e2e.Eventually(t, "ログへの反映", func() bool { return strings.Contains(f.Must("logs", "a"), "logged in") })
	if console := e2e.ReadFile(t, e2e.Load(t, "a").ConsolePath(run.ID)); strings.Contains(console, "ひみつ") || strings.Contains(console, "203.0.113.5") {
		t.Errorf("チャットか IP が残っている:\n%s", console)
	}
	f.Must("stop", "--all")
	if info := f.Must("info", "a"); !strings.Contains(info, "log4mc 0.0.1、完了") {
		t.Errorf("停止した後の info:\n%s", info)
	}
}

func TestRecorderNotStarted(t *testing.T) {
	f := setup(t)
	f.Must("create", "a", "--preset", "p", "--set", `java_args=["-Dfake.noRecorder=1"]`)
	result := f.Run("start", "a")
	if result.Code != 0 || !strings.Contains(result.Stdout+result.Stderr, "記録が始まっていません") {
		t.Errorf("警告が出ない: %+v", result)
	}
}

// setupPlayed は、停止した a と b の起動回と、続いている a の起動回を作る。a と b にはタグ x が付いている。
func setupPlayed(t *testing.T) *testutil.Fleet {
	t.Helper()
	f := setup(t)
	f.Must("create", "a", "--preset", "p", "--tag", "x")
	f.Must("create", "b", "--preset", "p", "--tag", "x")
	f.Must("start", "--all")
	record(t, "a").play("Kai", 3, 36000)
	record(t, "b").play("Kai", 1, 72000)
	f.Must("stop", "--all")
	f.Must("start", "a")
	second := record(t, "a")
	second.play("Kai", 5, 36000)
	second.play("Sora", 0, 72000)
	return f
}

func TestRuns(t *testing.T) {
	f := setupPlayed(t)
	var runs []runEntry
	f.JSON(&runs, "runs")
	if len(runs) != 3 || runs[2].Server != "a" || runs[2].Players != 2 || runs[2].Recorder.State != "recording" || len(runs[2].Gaps) != 0 {
		t.Errorf("起動回 = %+v", runs)
	}
	if table := f.Must("runs", "a"); strings.Count(table, "\n") != 3 || !strings.Contains(table, "継続中") {
		t.Errorf("起動回の表:\n%s", table)
	}
}

func TestPlayers(t *testing.T) {
	f := setupPlayed(t)
	var players []struct {
		Name              string
		Joins, Runs       int
		PlayTicks, Deaths float64
	}
	f.JSON(&players, "players")
	if len(players) != 2 || players[0].Name != "Kai" || players[0].Joins != 3 || players[0].PlayTicks != 144000 || players[0].Deaths != 3 {
		t.Errorf("プレイヤー = %+v", players)
	}
}

func TestReport(t *testing.T) {
	f := setupPlayed(t)
	var rows []struct {
		Label       string
		Runs        int
		Values      map[string]*float64
		DeathCauses map[string]int
	}
	f.JSON(&rows, "report", "--tag", "x", "--by", "server")
	if len(rows) != 2 || *rows[0].Values["diamonds"] != 8 || *rows[1].Values["diamonds"] != 1 || rows[0].DeathCauses["minecraft:lava"] != 3 || rows[0].Values["health_avg"] != nil {
		t.Errorf("サーバーごとの集計 = %+v", rows)
	}
	table := f.Must("report", "--all")
	for _, want := range []string{"起動回数", "ダイヤ", "2時間", "123m", "lava"} {
		if !strings.Contains(table, want) {
			t.Errorf("集計表に %q がない:\n%s", want, table)
		}
	}
	lines, err := csv.NewReader(strings.NewReader(f.Must("report", "--all", "--csv", "--metric", "deaths,diamonds", "--per-hour"))).ReadAll()
	if err != nil || len(lines) != 3 || strings.Join(lines[1], ",") != "Kai,u-Kai,3,1.5,4.5" {
		t.Errorf("CSV = %v, %v", lines, err)
	}
	f.Fails("集計項目 nothing はありません", "report", "a", "--metric", "nothing")
	f.Fails("--by", "report", "a", "--by", "x")
	f.Fails("--since", "report", "a", "--since", "きのう")
}

func TestCompare(t *testing.T) {
	f := setupPlayed(t)
	var runs []runEntry
	f.JSON(&runs, "runs", "b")
	var comparison struct {
		Groups []struct {
			Label   string
			Metrics map[string]struct {
				N             int
				Mean, SD, Max *float64
			}
		}
		Differences []struct{ Key string }
	}
	f.JSON(&comparison, "compare", "甲=a", "run:"+runs[0].ID)
	a, b := comparison.Groups[0], comparison.Groups[1]
	if a.Label != "甲" || a.Metrics["diamonds"].N != 2 || *a.Metrics["diamonds"].Mean != 4 || *a.Metrics["diamonds"].Max != 5 || b.Metrics["diamonds"].SD != nil {
		t.Errorf("比較 = %+v", comparison)
	}
	if len(comparison.Differences) != 1 || comparison.Differences[0].Key != "seed" {
		t.Errorf("違う条件 = %+v", comparison.Differences)
	}
	if table := f.Must("compare", "a", "b"); !strings.Contains(table, "群の間で違う条件") {
		t.Errorf("比較の表:\n%s", table)
	}
	lines, err := csv.NewReader(strings.NewReader(f.Must("compare", "甲=a", "乙=b", "--csv", "--metric", "diamonds,health_avg"))).ReadAll()
	if err != nil || len(lines) != 5 || strings.Join(lines[2], ",") != "diamonds,乙,1,1,,1,1" || strings.Join(lines[3], ",") != "health_avg,甲,0,,,," {
		t.Errorf("比較の CSV = %v, %v", lines, err)
	}
	f.Fails("2つ以上", "compare", "a")
	f.Fails("ありません", "compare", "a", "zzz")
}

func TestEventsAndExport(t *testing.T) {
	f := setup(t)
	f.Must("create", "a", "--preset", "p")
	f.Must("start", "a")
	r := record(t, "a")
	r.play("Kai", 2, 100)
	r.play("Sora", 1, 100)

	output := f.Must("events", "a", "--type", "block_break,death", "--player", "Kai")
	if strings.Count(output, "\n") != 3 || !strings.Contains(output, "damageType=lava") || strings.Contains(output, "Sora") {
		t.Errorf("出来事:\n%s", output)
	}
	if output := f.Must("events", "a", "-n", "1", "--json"); strings.Count(output, "\n") != 1 || !strings.Contains(output, `"server":"a"`) || !strings.Contains(output, "session_end") {
		t.Errorf("JSON の出来事: %s", output)
	}
	r.event("totals", "Kai", `"totals":{"playTicks":100}`)
	if strings.Contains(f.Must("events", "a"), "playTicks") || !strings.Contains(f.Must("events", "a", "--type", "totals"), "playTicks:100") {
		t.Error("totals は、指定したときだけ表示する")
	}
	r.event("server_load", "Kai", `"tps":19.5`)
	if strings.Contains(f.Must("events", "a"), "tps") || !strings.Contains(f.Must("events", "a", "--type", "server_load"), "tps=19.5") {
		t.Error("server_load は、指定したときだけ表示する")
	}
	f.Fails("記録はありません", "events", "a", "--player", "Nobody")
	if output := f.Must("events", "a", "--since", "2100-01-01"); output != "" {
		t.Errorf("期間の外の出来事: %s", output)
	}

	lines, err := csv.NewReader(strings.NewReader(f.Must("log", "export", "a"))).ReadAll()
	if err != nil || len(lines) != 12 || lines[0][3] != "type" || lines[2][3] != "block_break" || lines[2][7] != "minecraft:overworld" || !strings.Contains(lines[2][11], "diamond_ore") {
		t.Errorf("CSV = %v, %v", lines, err)
	}
	path := filepath.Join(f.Root, "out.jsonl")
	f.Must("log", "export", "a", "--kind", "sessions", "--format", "json", "-o", path)
	var session struct {
		Player, Reason string
		Totals         map[string]any
	}
	first, _, _ := strings.Cut(e2e.ReadFile(t, path), "\n")
	if err := json.Unmarshal([]byte(first), &session); err != nil || session.Player != "Kai" || session.Reason != "quit" || session.Totals["playTicks"] != 100.0 {
		t.Errorf("セッション = %+v, %v", session, err)
	}
	f.Fails("exists", "log", "export", "a", "-o", path) // 上書きしない
	if output := f.Must("log", "rebuild"); !strings.Contains(output, "1 件") {
		t.Errorf("再構築 = %s", output)
	}
}

func TestFollow(t *testing.T) {
	f := setup(t)
	f.Must("create", "a", "--preset", "p")
	f.Must("start", "a")
	r := record(t, "a")
	r.event("session_start", "Kai", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "events", "a", "-f", "--json")
	cmd.Env = append(os.Environ(), testutil.EnvCLI+"=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	lines := bufio.NewScanner(pipe)
	next := func() (seq int) {
		t.Helper()
		var event struct{ Seq int }
		if !lines.Scan() || json.Unmarshal(lines.Bytes(), &event) != nil {
			t.Fatalf("続きを読めない: %q, %v", lines.Text(), lines.Err())
		}
		return event.Seq
	}
	if got := next(); got != 1 {
		t.Errorf("最初の出来事 = %d", got)
	}
	// 起きた時刻は、番号の順と前後することがある
	now := time.Now()
	r.at = now
	r.event("block_break", "Kai", "")
	r.at = now.Add(-5 * time.Second)
	r.event("death", "Kai", "")
	if a, b := next(), next(); a+b != 5 {
		t.Errorf("続きの出来事 = %d, %d", a, b)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if lines.Scan() {
		t.Errorf("同じ出来事を2回表示した: %s", lines.Text())
	}
	if err := cmd.Wait(); err != nil {
		t.Errorf("Ctrl-C で失敗として終わった: %v", err)
	}
}

func TestPrune(t *testing.T) {
	f := setup(t)
	f.Must("create", "a", "--preset", "p")
	for range 3 {
		f.Must("start", "a")
		record(t, "a").play("Kai", 1, 100)
		f.Must("stop", "a")
	}
	ids := func() []string {
		list, err := e2e.Load(t, "a").RunIDs()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	before := ids()
	if output := f.Must("log", "prune", "a"); !strings.Contains(output, "削除する起動回はありません") {
		t.Errorf("keep_runs = 0 なのに消そうとした: %s", output)
	}
	f.Misuse("--keep には 1 以上の整数", "log", "prune", "a", "--keep", "0", "--yes")
	f.Fails("--yes", "log", "prune", "a", "--keep", "1") // 端末でなければ、--yes が要る
	if len(ids()) != 3 {
		t.Error("確認の前に消した")
	}
	f.Must("log", "prune", "a", "--keep", "2", "--yes")
	if after := ids(); len(after) != 2 || after[0] != before[1] {
		t.Errorf("残った起動回 = %v", after)
	}
	var runs []runEntry
	f.JSON(&runs, "runs", "a")
	if len(runs) != 2 {
		t.Errorf("消した起動回が一覧に残っている: %+v", runs)
	}
}

func TestRemoveKeepingRecords(t *testing.T) {
	f := setupPlayed(t)
	f.Must("create", "c", "--preset", "p", "--tag", "x")
	f.Fails("動いています", "remove", "a", "--keep-records", "--yes")
	f.Must("stop", "a")
	f.Must("log", "rebuild")
	before := f.Must("report", "--tag", "x", "--by", "run", "--csv")
	run := e2e.LatestRun(t, "a").ID

	var removed []struct {
		OK       bool
		KeptRuns int
	}
	f.JSON(&removed, "remove", "a", "b", "c", "--keep-records", "--yes")
	if len(removed) != 3 || !removed[0].OK || removed[0].KeptRuns != 2 || removed[1].KeptRuns != 1 || removed[2].KeptRuns != 0 {
		t.Errorf("削除の結果 = %+v", removed)
	}
	if names := e2e.EntryNames(t, sys.ServersDir()); len(names) != 0 {
		t.Errorf("サーバーが残っている: %v", names)
	}
	archives := e2e.EntryNames(t, sys.ArchivesDir())
	if len(archives) != 2 { // 起動していない c には、残す記録がない
		t.Fatalf("残した記録 = %v", archives)
	}
	if text := e2e.ReadFile(t, filepath.Join(sys.ArchivesDir(), archives[0], "server.json")); !strings.Contains(text, `"rconPassword": ""`) {
		t.Errorf("RCON のパスワードが残っている:\n%s", text)
	}

	// 名前、タグ、起動回のどれでも選べ、取り込み直しても結果は変わらない
	for range 2 {
		if after := f.Must("report", "--tag", "x", "--by", "run", "--csv"); after != before {
			t.Errorf("集計が変わった:\n%s\n---\n%s", before, after)
		}
		f.Must("log", "rebuild")
	}
	f.Must("compare", "a", "b")
	f.Must("compare", "tag:x", "run:"+run)
	f.Must("events", "a", "--run", run)
	f.Must("log", "export", "--all")

	// 記録だけのサーバーは、ほかのコマンドの対象にならない
	f.Fails("ありません", "start", "a")
	f.Fails("ありません", "remove", "--tag", "x", "--yes")

	// 同じ名前で作り直せて、記録は両方とも見える
	f.Must("create", "a", "--preset", "p")
	f.Must("start", "a")
	record(t, "a").play("Kai", 1, 100)
	f.Must("stop", "a")
	var runs []runEntry
	f.JSON(&runs, "runs", "a")
	if len(runs) != 3 {
		t.Errorf("起動回 = %+v", runs)
	}
	f.Must("remove", "a", "--yes") // --keep-records がなければ、今のサーバーの記録だけを消す
	f.JSON(&runs, "runs", "a")
	if len(runs) != 2 {
		t.Errorf("削除した後の起動回 = %+v", runs)
	}
}
