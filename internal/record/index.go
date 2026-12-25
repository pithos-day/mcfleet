package record

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // database/sql のドライバー

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// indexVersion は、表の形か取り込み方を変えるたびに上げる。違う版の index.sqlite は作り直す。
const indexVersion = 1

// JSONL が正で、この中身はいつでも作り直せる。時刻は、すべて UNIX 時間のミリ秒。
const indexSchema = `
CREATE TABLE servers (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, tags TEXT NOT NULL
) STRICT;
CREATE TABLE runs (
	id TEXT PRIMARY KEY, server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
	started_at INTEGER NOT NULL, ended_at INTEGER, end_reason TEXT NOT NULL,
	run TEXT NOT NULL,       -- run.json
	status TEXT,             -- recorder.json。log4mc が動いていなければ NULL
	bad_lines INTEGER NOT NULL DEFAULT 0, missing_lines INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX runs_server ON runs(server_id, started_at);
CREATE TABLE imports (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, file TEXT NOT NULL, offset INTEGER NOT NULL,
	PRIMARY KEY (run_id, file)
) STRICT, WITHOUT ROWID;
CREATE TABLE players (
	uuid TEXT PRIMARY KEY, name TEXT NOT NULL, seen_at INTEGER NOT NULL
) STRICT;
CREATE TABLE sessions (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, id TEXT NOT NULL, player TEXT NOT NULL,
	started_at INTEGER NOT NULL, ended_at INTEGER, reason TEXT,
	totals TEXT, totals_seq INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (run_id, id)
) STRICT, WITHOUT ROWID;
CREATE TABLE events (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, instance TEXT NOT NULL, seq INTEGER NOT NULL,
	at INTEGER NOT NULL, type TEXT NOT NULL, player TEXT, data TEXT NOT NULL,
	PRIMARY KEY (run_id, instance, seq)
) STRICT, WITHOUT ROWID;
CREATE INDEX events_type ON events(run_id, type, player);
CREATE TABLE samples (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE, instance TEXT NOT NULL, seq INTEGER NOT NULL,
	at INTEGER NOT NULL, player TEXT, data TEXT NOT NULL,
	PRIMARY KEY (run_id, instance, seq)
) STRICT, WITHOUT ROWID;
`

func indexPath() string { return filepath.Join(sys.DataDir(), "index.sqlite") }

// Index は集計用のデータベース。
type Index struct {
	db   *sql.DB
	lock *sys.Lock
}

// Open は、まだ読んでいない記録を取り込んでから、データベースを返す。使い終わったら Close すること。
func Open(ctx context.Context, progress func(format string, args ...any)) (*Index, error) {
	return open(ctx, progress, false)
}

// Rebuild は、データベースを消して、記録から作り直す。
func Rebuild(ctx context.Context, progress func(format string, args ...any)) (*Index, error) {
	return open(ctx, progress, true)
}

func open(ctx context.Context, progress func(string, ...any), rebuild bool) (_ *Index, err error) {
	if err := os.MkdirAll(sys.DataDir(), 0o755); err != nil {
		return nil, err
	}
	lock, err := sys.WaitLock(ctx, "index", func() {
		progress("ほかの mcfleet が記録を集計しています。終わるのを待っています")
	})
	if err != nil {
		return nil, err
	}
	index := &Index{lock: lock}
	defer func() {
		if err != nil {
			index.Close()
		}
	}()
	if !rebuild {
		if err = index.connect(ctx); err != nil {
			return nil, err
		}
		var version int
		// 壊れたファイルや、古い版のファイルは、作り直せばよい
		if index.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != indexVersion {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			rebuild = true
			index.db.Close()
		}
	}
	if rebuild {
		if err = index.create(ctx); err != nil {
			return nil, err
		}
	}
	if err = index.sync(ctx, progress); err != nil {
		return nil, fmt.Errorf("記録を取り込めません: %w", err)
	}
	return index, nil
}

func (x *Index) Close() {
	if x.db != nil {
		x.db.Close()
	}
	x.lock.Release()
}

func (x *Index) connect(ctx context.Context) error {
	// 作り直せるデータなので、電源断への備えより速さを優先する
	source := url.URL{Scheme: "file", Path: indexPath(), RawQuery: url.Values{
		"_pragma": {"foreign_keys(1)", "journal_mode(MEMORY)", "synchronous(OFF)", "cache_size(-65536)"},
	}.Encode()}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	x.db = db
	return ctx.Err()
}

func (x *Index) create(ctx context.Context) error {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if err := os.Remove(indexPath() + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := x.connect(ctx); err != nil {
		return err
	}
	_, err := x.db.ExecContext(ctx, indexSchema+fmt.Sprintf("PRAGMA user_version = %d;", indexVersion))
	return err
}

// sync は、サーバーと起動回の増減を反映し、記録の続きを取り込む。
func (x *Index) sync(ctx context.Context, progress func(string, ...any)) error {
	servers, err := server.LoadRecorded()
	if err != nil {
		return err
	}
	known, err := x.runStates(ctx)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, srv := range servers {
		tags, err := json.Marshal(srv.Tags)
		if err != nil {
			return err
		}
		_, err = x.db.ExecContext(ctx, `INSERT INTO servers (id, name, tags) VALUES (?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET name = excluded.name, tags = excluded.tags`, srv.ID, srv.Name, string(tags))
		if err != nil {
			return err
		}
		ids, err := srv.RunIDs()
		if err != nil {
			return err
		}
		for _, id := range ids {
			key := runKey(srv.ID, id)
			kept[key] = true
			if known[key] {
				continue // 終わった起動回で、最後まで取り込み済み
			}
			if err := x.importRun(ctx, srv, id, progress); err != nil {
				return fmt.Errorf("%s の起動回 %s: %w", srv.Name, id, err)
			}
		}
	}
	return x.forget(ctx, servers, known, kept)
}

// runKey は、データベースの中での起動回の ID。複製したフォルダを手で置いた場合にも重ならないようにする。
func runKey(serverID, runID string) string { return serverID + "/" + runID }

// runStates は、起動回ごとに、もう変わることがないかどうかを返す。
func (x *Index) runStates(ctx context.Context) (map[string]bool, error) {
	rows, err := x.db.QueryContext(ctx, "SELECT id, ended_at IS NOT NULL FROM runs")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := map[string]bool{}
	for rows.Next() {
		var id string
		var final bool
		if err := rows.Scan(&id, &final); err != nil {
			return nil, err
		}
		states[id] = final
	}
	return states, rows.Err()
}

// forget は、フォルダのなくなったサーバーと起動回を消す。
func (x *Index) forget(ctx context.Context, servers []server.Server, known, kept map[string]bool) error {
	for id := range known {
		if !kept[id] {
			if _, err := x.db.ExecContext(ctx, "DELETE FROM runs WHERE id = ?", id); err != nil {
				return err
			}
		}
	}
	ids := make([]string, len(servers))
	for i, srv := range servers {
		ids[i] = srv.ID
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = x.db.ExecContext(ctx, "DELETE FROM servers WHERE id NOT IN (SELECT value FROM json_each(?))", string(list))
	return err
}
