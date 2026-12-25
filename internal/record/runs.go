package record

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
)

// Run は、集計の単位になる起動回。
type Run struct {
	server.Run
	Key    string // データベースの中での ID
	Server string // 今のサーバー名。起動した後に名前を変えていることがある
	Tags   []string
	Status *Status // log4mc が動いていなければ nil
	// BadLines は読めなかった行、MissingLines は番号が抜けている行の数。
	BadLines, MissingLines int64
}

// Live は、まだ動いている（終わりが記録されていない）起動回かを返す。
func (r Run) Live() bool { return r.EndedAt == nil }

// Gaps は、記録に欠けがあれば、その内容を返す。
func (r Run) Gaps() []string {
	if r.Status == nil {
		return []string{"記録なし"}
	}
	var gaps []string
	if r.Status.State != StateClosed && !r.ProcessAlive() {
		gaps = append(gaps, "途中までの記録")
	}
	if dropped := max(r.Status.Dropped.Events+r.Status.Dropped.Samples, r.MissingLines); dropped > 0 {
		gaps = append(gaps, fmt.Sprintf("%d 行を書けなかった", dropped))
	}
	if r.BadLines > 0 {
		gaps = append(gaps, fmt.Sprintf("%d 行を読めない", r.BadLines))
	}
	return gaps
}

// Period は時刻の範囲。Since は含み、Until は含まない。ゼロなら、その側では絞り込まない。
type Period struct{ Since, Until time.Time }

func (p Period) Contains(at time.Time) bool {
	return (p.Since.IsZero() || !at.Before(p.Since)) && (p.Until.IsZero() || at.Before(p.Until))
}

// Filter は起動回の絞り込み。ServerIDs と RunIDs は、どちらかに当てはまればよい。両方とも空なら全部。
type Filter struct {
	ServerIDs, RunIDs []string
	Period            // 起動回の開始時刻の範囲
}

func (f Filter) match(serverID string, run server.Run) bool {
	if len(f.ServerIDs)+len(f.RunIDs) > 0 && !slices.Contains(f.ServerIDs, serverID) && !slices.Contains(f.RunIDs, run.ID) {
		return false
	}
	return f.Contains(run.StartedAt)
}

// Runs は、条件に合う起動回を古い順に返す。
func (x *Index) Runs(ctx context.Context, filter Filter) ([]Run, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT runs.id, server_id, name, tags, run, status, bad_lines, missing_lines
		FROM runs JOIN servers ON servers.id = server_id ORDER BY started_at, runs.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		var r Run
		var serverID, tags, run string
		var status *string
		if err := rows.Scan(&r.Key, &serverID, &r.Server, &tags, &run, &status, &r.BadLines, &r.MissingLines); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(run), &r.Run); err != nil {
			return nil, err
		}
		if !filter.match(serverID, r.Run) {
			continue
		}
		if err := json.Unmarshal([]byte(tags), &r.Tags); err != nil {
			return nil, err
		}
		if status != nil {
			if err := json.Unmarshal([]byte(*status), &r.Status); err != nil {
				return nil, err
			}
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// Session は、1人のプレイヤーの、参加から退出までの1回分。
type Session struct {
	RunKey, ID, Player string
	StartedAt          time.Time
	EndedAt            *time.Time
	Reason             string
	Totals             map[string]any // 記録がなければ nil
}

// Sessions は、起動回のセッションを、参加した順に返す。
func (x *Index) Sessions(ctx context.Context, runKey string) ([]Session, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT id, player, started_at, ended_at, coalesce(reason, ''), totals
		FROM sessions WHERE run_id = ? ORDER BY started_at, id`, runKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []Session
	for rows.Next() {
		s := Session{RunKey: runKey}
		var started int64
		var ended *int64
		var totals *string
		if err := rows.Scan(&s.ID, &s.Player, &started, &ended, &s.Reason, &totals); err != nil {
			return nil, err
		}
		s.StartedAt = time.UnixMilli(started)
		if ended != nil {
			at := time.UnixMilli(*ended)
			s.EndedAt = &at
		}
		if totals != nil {
			if err := json.Unmarshal([]byte(*totals), &s.Totals); err != nil {
				return nil, err
			}
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// Player は、記録に出てきたプレイヤー。
type Player struct{ UUID, Name string }

// Players は、UUID ごとのプレイヤーを返す。名前は、最後に見たもの。
func (x *Index) Players(ctx context.Context) (map[string]Player, error) {
	rows, err := x.db.QueryContext(ctx, "SELECT uuid, name FROM players")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	players := map[string]Player{}
	for rows.Next() {
		var p Player
		if err := rows.Scan(&p.UUID, &p.Name); err != nil {
			return nil, err
		}
		players[p.UUID] = p
	}
	return players, rows.Err()
}

// Event は出来事1件。Data は、log4mc が書いた行そのもの。
type Event struct {
	RunKey, Instance string
	Seq              int64
	At               time.Time
	Type, Player     string
	Data             json.RawMessage
}

// EventFilter は出来事の絞り込み。空の項目では絞り込まない。
type EventFilter struct {
	Players, Types []string
	ExceptType     string
	Period
	// Last は、新しいものから数えた件数の上限。0 なら全部。
	Last int
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func anySlice[T any](values []T) []any {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	return args
}

// EachEvent は、条件に合う出来事を起きた順に渡す。
func (x *Index) EachEvent(ctx context.Context, runs []Run, filter EventFilter, visit func(Event) error) error {
	return x.eachRow(ctx, "events", runs, filter, visit)
}

// EachSample は、定期的に取った状態を、取った順に渡す。
func (x *Index) EachSample(ctx context.Context, runs []Run, filter EventFilter, visit func(Event) error) error {
	return x.eachRow(ctx, "samples", runs, filter, visit)
}

func (x *Index) eachRow(ctx context.Context, table string, runs []Run, filter EventFilter, visit func(Event) error) error {
	if len(runs) == 0 {
		return nil
	}
	keys := make([]string, len(runs))
	for i, run := range runs {
		keys[i] = run.Key
	}
	list, err := json.Marshal(keys) // 起動回が多いと、? の数の上限を超える
	if err != nil {
		return err
	}
	kind := "type"
	if table == "samples" {
		kind = "'sample'"
	}
	query := fmt.Sprintf(`SELECT run_id, instance, seq, at, %s, coalesce(player, ''), data FROM %s
		WHERE run_id IN (SELECT value FROM json_each(?))`, kind, table)
	args := []any{string(list)}
	if len(filter.Players) > 0 {
		query += " AND player IN (" + placeholders(len(filter.Players)) + ")"
		args = append(args, anySlice(filter.Players)...)
	}
	if len(filter.Types) > 0 {
		query += " AND " + kind + " IN (" + placeholders(len(filter.Types)) + ")"
		args = append(args, anySlice(filter.Types)...)
	}
	if filter.ExceptType != "" {
		query += " AND " + kind + " <> ?"
		args = append(args, filter.ExceptType)
	}
	if !filter.Since.IsZero() {
		query += " AND at >= ?"
		args = append(args, filter.Since.UnixMilli())
	}
	if !filter.Until.IsZero() {
		query += " AND at < ?"
		args = append(args, filter.Until.UnixMilli())
	}
	if filter.Last > 0 {
		query = "SELECT * FROM (" + query + " ORDER BY at DESC, seq DESC LIMIT ?)"
		args = append(args, filter.Last)
	}
	rows, err := x.db.QueryContext(ctx, query+" ORDER BY at, seq", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		var at int64
		var data string
		if err := rows.Scan(&e.RunKey, &e.Instance, &e.Seq, &at, &e.Type, &e.Player, &data); err != nil {
			return err
		}
		e.At, e.Data = time.UnixMilli(at), json.RawMessage(data)
		if err := visit(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// recorded は、起動回の設定で、その集計項目の元になる記録を取っていたかを返す。
func recorded(run Run, metric preset.Metric) bool {
	if run.Status == nil {
		return false
	}
	if OverridesConfig(run.Settings.Server) {
		return true // 実際に使われた設定が分からないので、取っていたとみなす
	}
	switch metric.Source {
	case preset.SourceEvents:
		enabled, known := run.Settings.Log.Events[preset.EventSetting(metric.Type)]
		return enabled || !known // session_start など、いつも記録するもの
	case preset.SourceSamples:
		return run.Settings.Log.Samples.IntervalSec > 0
	}
	return true
}
