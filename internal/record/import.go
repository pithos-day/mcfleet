package record

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/server"
)

const (
	eventsFile  = "events.jsonl"
	samplesFile = "samples.jsonl"
	// lineVersion は、読める JSONL の形式の版（v）。
	lineVersion = 1
)

// 取り込むときに特別に扱う、出来事の種類。
const (
	eventSessionStart = "session_start"
	eventSessionEnd   = "session_end"
	// EventTotals は、累計の途中経過。
	EventTotals = "totals"
	// EventServerLoad は、一定の間隔で書かれるサーバーの負荷。
	EventServerLoad = "server_load"
)

// batchLines ごとに区切って書き込む。大きな記録でも、中断したところから再開できる。テストでは小さくする。
var batchLines = 50_000

// line は、events.jsonl と samples.jsonl に共通の項目。残りは data にそのまま残す。
type line struct {
	V        int       `json:"v"`
	Instance string    `json:"instance"`
	Seq      int64     `json:"seq"`
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Session  string    `json:"session"`
	Player   *struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
	} `json:"player"`
	Reason *string         `json:"reason"`
	Totals json.RawMessage `json:"totals"`
}

func parseLine(text []byte) (line, bool) {
	var l line
	if json.Unmarshal(text, &l) != nil || l.V != lineVersion || l.Instance == "" || l.Seq < 1 || l.At.IsZero() || l.Type == "" {
		return l, false
	}
	return l, true
}

func millis(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

// importRun は、起動回1つの続きを取り込む。
func (x *Index) importRun(ctx context.Context, srv server.Server, id string, progress func(string, ...any)) error {
	// 取り込みの途中で終わった起動回を「取り込み済み」としないよう、終わったかどうかを先に確かめる
	run, err := srv.LoadRun(id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // 起動の直後で、まだ run.json がない
	}
	if err != nil {
		return err
	}
	status, err := ReadStatus(srv, id)
	if err != nil {
		return err
	}
	key := runKey(srv.ID, id)
	runText, err := json.Marshal(run)
	if err != nil {
		return err
	}
	// ended_at は、最後まで取り込めたときにだけ書く
	_, err = x.db.ExecContext(ctx, `INSERT INTO runs (id, server_id, started_at, end_reason, run) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET end_reason = excluded.end_reason, run = excluded.run`,
		key, srv.ID, run.StartedAt.UnixMilli(), string(run.EndReason), string(runText))
	if err != nil {
		return err
	}
	for _, file := range []string{eventsFile, samplesFile} {
		if err := x.importFile(ctx, key, filepath.Join(srv.RunDir(id), file), file, func(lines int) {
			progress("%s の起動回 %s を取り込んでいます（%s、%d 行）", srv.Name, id, file, lines)
		}); err != nil {
			return err
		}
	}
	var statusText any
	if status != nil {
		text, err := json.Marshal(status)
		if err != nil {
			return err
		}
		statusText = string(text)
	}
	// 番号の抜けは、書けずに捨てられた行。recorder.json を更新する前に落ちた場合にも気付ける
	_, err = x.db.ExecContext(ctx, `UPDATE runs SET status = ?, ended_at = ?, missing_lines = (
			SELECT coalesce(sum(missing), 0) FROM (
				SELECT max(seq) - count(*) AS missing FROM events WHERE run_id = runs.id GROUP BY instance
				UNION ALL
				SELECT max(seq) - count(*) FROM samples WHERE run_id = runs.id GROUP BY instance
			)
		) WHERE id = ?`, statusText, millis(run.EndedAt), key)
	return err
}

func (x *Index) importFile(ctx context.Context, key, path, name string, report func(lines int)) error {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	var offset int64
	err = x.db.QueryRowContext(ctx, "SELECT offset FROM imports WHERE run_id = ? AND file = ?", key, name).Scan(&offset)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(file, 1<<20)
	for total := 0; ; {
		read, consumed, err := x.importBatch(ctx, key, name, reader, offset)
		if err != nil {
			return err
		}
		offset += consumed
		if total += read; read < batchLines {
			return nil
		}
		report(total)
	}
}

// importBatch は、最大 batchLines 行を1つのトランザクションで取り込む。
// 改行まで書かれていない最後の行は、書いている途中かもしれないので、次の機会に読む。
func (x *Index) importBatch(ctx context.Context, key, name string, reader *bufio.Reader, offset int64) (read int, consumed int64, err error) {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback() // Commit の後は何もしない
	w, err := newWriter(ctx, tx, key, name)
	if err != nil {
		return 0, 0, err
	}
	bad := 0
	for read < batchLines {
		text, readErr := reader.ReadBytes('\n')
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return 0, 0, readErr
		}
		read++
		consumed += int64(len(text))
		l, ok := parseLine(text)
		if !ok {
			bad++
			continue
		}
		if err := w.write(ctx, l, strings.TrimSpace(string(text))); err != nil {
			return 0, 0, err
		}
	}
	if read == 0 {
		return 0, 0, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO imports (run_id, file, offset) VALUES (?, ?, ?)
		ON CONFLICT (run_id, file) DO UPDATE SET offset = excluded.offset`, key, name, offset+consumed)
	if err == nil && bad > 0 {
		_, err = tx.ExecContext(ctx, "UPDATE runs SET bad_lines = bad_lines + ? WHERE id = ?", bad, key)
	}
	if err != nil {
		return 0, 0, err
	}
	return read, consumed, tx.Commit()
}

type writer struct {
	key                                      string
	row, player, sessionStart, sessionTotals *sql.Stmt
	samples                                  bool
	names                                    map[string]string
}

func newWriter(ctx context.Context, tx *sql.Tx, key, name string) (*writer, error) {
	w := &writer{key: key, samples: name == samplesFile, names: map[string]string{}}
	row := "INSERT OR IGNORE INTO events (run_id, instance, seq, at, player, data, type) VALUES (?, ?, ?, ?, ?, ?, ?)"
	if w.samples {
		row = "INSERT OR IGNORE INTO samples (run_id, instance, seq, at, player, data) VALUES (?, ?, ?, ?, ?, ?)"
	}
	for _, statement := range []struct {
		target **sql.Stmt
		query  string
	}{
		{&w.row, row},
		{&w.player, `INSERT INTO players (uuid, name, seen_at) VALUES (?, ?, ?)
			ON CONFLICT (uuid) DO UPDATE SET name = excluded.name, seen_at = excluded.seen_at WHERE excluded.seen_at >= seen_at`},
		{&w.sessionStart, `INSERT INTO sessions (run_id, id, player, started_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`},
		{&w.sessionTotals, `UPDATE sessions SET totals = coalesce(?1, totals), totals_seq = ?2,
			ended_at = coalesce(?3, ended_at), reason = coalesce(?4, reason)
			WHERE run_id = ?5 AND id = ?6 AND totals_seq < ?2`},
	} {
		var err error
		if *statement.target, err = tx.PrepareContext(ctx, statement.query); err != nil {
			return nil, err
		}
	}
	return w, nil // 準備した文は、トランザクションと一緒に閉じる
}

func (w *writer) write(ctx context.Context, l line, text string) error {
	at := l.At.UnixMilli()
	var player any
	if l.Player != nil && l.Player.UUID != "" {
		player = l.Player.UUID
		// 名前は毎行に付いているので、変わったときと、参加・退出のときだけ書く
		if w.names[l.Player.UUID] != l.Player.Name || strings.HasPrefix(l.Type, "session_") {
			w.names[l.Player.UUID] = l.Player.Name
			if _, err := w.player.ExecContext(ctx, l.Player.UUID, l.Player.Name, at); err != nil {
				return err
			}
		}
	}
	args := []any{w.key, l.Instance, l.Seq, at, player, text}
	if !w.samples {
		args = append(args, l.Type)
	}
	if _, err := w.row.ExecContext(ctx, args...); err != nil {
		return err
	}
	if w.samples || l.Session == "" || player == nil {
		return nil
	}
	if l.Type != eventSessionStart && l.Type != eventSessionEnd && l.Type != EventTotals {
		return nil
	}
	// session_start の行が失われていても、そのセッションの累計は使えるようにする
	if _, err := w.sessionStart.ExecContext(ctx, w.key, l.Session, player, at); err != nil {
		return err
	}
	if l.Type == eventSessionStart {
		return nil
	}
	var totals, ended, reason any
	if len(l.Totals) > 0 && string(l.Totals) != "null" {
		totals = string(l.Totals)
	}
	if l.Type == eventSessionEnd {
		ended, reason = at, l.Reason
	}
	_, err := w.sessionTotals.ExecContext(ctx, totals, l.Seq, ended, reason, w.key, l.Session)
	return err
}
