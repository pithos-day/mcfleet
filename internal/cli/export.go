package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/pithos-day/mcfleet/internal/record"
)

var exportCommands = []command{
	{"log export", targetUsage + " [--kind events|samples|sessions] [--format csv|json] [-o ファイル] [--since 時刻] [--until 時刻]", "記録を書き出す。json は1行に1件", setupExport},
}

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
