package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/pithos-day/mcfleet/internal/server"
)

var logsCommands = []command{
	{
		"logs", "<サーバー名> [-f] [-n 行数] [--run 起動回] [--json]",
		"コンソールの記録を表示する。-f は、再起動をまたいで追い続ける。--json は1行に1つの JSON", setupLogs,
	},
}

const followInterval = 200 * time.Millisecond

func setupLogs(flags *flag.FlagSet) runFunc {
	follow := flags.Bool("f", false, "")
	count := flags.Int("n", 50, "")
	runID := flags.String("run", "", "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		name, err := one(args, "サーバー名")
		if err != nil {
			return err
		}
		if *count < 0 {
			return usagef("-n には 0 以上の整数を指定してください")
		}
		srv, err := server.Load(name)
		if err != nil {
			return err
		}
		ids, err := srv.RunIDs()
		if err != nil {
			return err
		}
		id := *runID
		if id != "" {
			if _, err := srv.LoadRun(id); err != nil {
				return fmt.Errorf(`起動回 "%s" はありません（mcfleet info %s で確認）`, id, name)
			}
		} else if len(ids) > 0 {
			id = ids[len(ids)-1]
		} else if !*follow {
			return errors.New("まだ起動したことがありません")
		}
		view := logView{srv: srv, id: id, asJSON: *asJSON}
		defer view.close()
		if err := view.showLast(*count); err != nil || !*follow {
			return err
		}
		return view.follow(ctx, *runID == "")
	}
}

type logView struct {
	srv    server.Server
	id     string
	asJSON bool
	file   *os.File
	reader *bufio.Reader
	// partial は、まだ改行まで書かれていない行。
	partial string
}

func (v *logView) close() {
	if v.file != nil {
		v.file.Close()
	}
}

// open は記録を開く。起動した直後で、まだファイルがなければ false を返す。
func (v *logView) open() (bool, error) {
	if v.file != nil {
		return true, nil
	}
	if v.id == "" {
		return false, nil
	}
	file, err := os.Open(v.srv.ConsolePath(v.id))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v.file, v.reader, v.partial = file, bufio.NewReader(file), ""
	return true, nil
}

// next は、書き終わった行を1つ返す。なければ false を返す。
func (v *logView) next() (string, bool, error) {
	text, err := v.reader.ReadString('\n')
	v.partial += text
	if errors.Is(err, io.EOF) {
		return "", false, nil
	}
	line := v.partial
	v.partial = ""
	return line, err == nil, err
}

func (v *logView) print(line string) {
	if v.asJSON {
		fmt.Print(line)
		return
	}
	var entry server.ConsoleLine
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		fmt.Print(line) // 電源断などで壊れた行も、隠さずに見せる
		return
	}
	fmt.Println(entry.Line)
}

func (v *logView) showLast(count int) error {
	if ok, err := v.open(); !ok {
		return err
	}
	var last []string
	for {
		line, ok, err := v.next()
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		last = append(last, line)
		if len(last) > 2*count+1024 { // 長い記録でも、メモリを使いすぎないようにする
			last = append([]string{}, last[len(last)-count:]...)
		}
	}
	for _, line := range last[max(len(last)-count, 0):] {
		v.print(line)
	}
	return nil
}

func (v *logView) follow(ctx context.Context, nextRuns bool) error {
	for {
		ok, err := v.open()
		for ok && err == nil {
			var line string
			if line, ok, err = v.next(); ok {
				v.print(line)
			}
		}
		if err != nil {
			return err
		}
		if nextRuns {
			ids, err := v.srv.RunIDs()
			if err != nil {
				return err
			}
			if len(ids) > 0 && ids[len(ids)-1] > v.id {
				v.close()
				v.id, v.file = ids[len(ids)-1], nil
				progress("--- 起動回 %s ---", v.id)
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil // Ctrl-C は、追うのをやめる普通の終わり方
		case <-time.After(followInterval):
		}
	}
}
