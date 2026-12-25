package supervisor

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/server"
)

const lastLineCount = 20

// サーバー自身が出す行だけに一致させる。チャットは「<名前> 本文」の形なので、一致しない。
// 行頭は、バニラが「[時刻] [スレッド/INFO]: 」、Paper が「[時刻 INFO]: 」。
const prefix = `^\[[0-9:]+(?:\] \[[^\]]+| [A-Z]+)\]: `

// ansiPattern は、文字の色を変える制御文字。Paper は行をまたいで出すことがあり、行頭の判定の邪魔になる。
var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

var (
	donePattern  = regexp.MustCompile(prefix + `Done \(`)
	rconPattern  = regexp.MustCompile(prefix + `RCON running on `)
	stopPattern  = regexp.MustCompile(prefix + `(System chat: )?(\[[^\]]*: )?Stopping the server\]?$`)
	crashPattern = regexp.MustCompile(prefix + `(Encountered an unexpected exception|This crash report has been saved to: |Failed to start the minecraft server)`)
)

// console は、標準出力の記録と、そこから分かる出来事の検出を受け持つ。
// 記録に失敗しても、サーバーは止めない。
type console struct {
	file  *os.File
	mask  func(string) string // 記録しないと決めた部分を伏せる
	ready chan struct{}       // Done と RCON の両方がログに出たら閉じる
	ended chan struct{}       // 標準出力が閉じたら閉じる

	// ここから下は、ended が閉じた後にだけ読んでよい。
	last      []string
	lost      int
	lostError error
	stopped   bool
	crashed   bool
}

func openConsole(path string, mask func(string) string) *console {
	c := &console{mask: mask, ready: make(chan struct{}), ended: make(chan struct{})}
	c.file, c.lostError = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	return c
}

func (c *console) consume(output io.Reader) {
	defer close(c.ended)
	if c.file != nil {
		defer c.file.Close()
	}
	var done, rcon, ready bool
	reader := bufio.NewReader(output)
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			line = strings.ToValidUTF8(strings.TrimRight(line, "\r\n"), "\uFFFD")
			line = ansiPattern.ReplaceAllLiteralString(line, "")
			c.write(c.mask(line))
			done = done || donePattern.MatchString(line)
			rcon = rcon || rconPattern.MatchString(line)
			c.stopped = c.stopped || stopPattern.MatchString(line)
			c.crashed = c.crashed || crashPattern.MatchString(line)
			if done && rcon && !ready {
				ready = true
				close(c.ready)
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *console) write(line string) {
	c.last = append(c.last, line)
	if len(c.last) > lastLineCount {
		c.last = c.last[1:]
	}
	err := os.ErrClosed
	if c.file != nil {
		var data []byte
		entry := server.ConsoleLine{At: time.Now().Format("2006-01-02T15:04:05.000Z07:00"), Line: line}
		if data, err = json.Marshal(entry); err == nil {
			_, err = c.file.Write(append(data, '\n'))
		}
	}
	if err != nil {
		c.lost++
		if c.lostError == nil {
			c.lostError = err
		}
	}
}
