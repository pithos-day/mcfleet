package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// 標準出力には結果だけを出し、途中経過と警告は標準エラーに出す。

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

var stderrLock sync.Mutex

// progress は途中経過を出す。複数の goroutine から呼べる。
func progress(format string, args ...any) {
	stderrLock.Lock()
	defer stderrLock.Unlock()
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

func warn(message string) { progress("警告: %s", message) }

// displayWidth は端末での表示幅を返す。日本語などの全角文字は2桁と数える。
func displayWidth(text string) int {
	width := 0
	for _, r := range text {
		switch {
		case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
			r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60,
			r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
			width += 2
		default:
			width++
		}
	}
	return width
}

func printTable(header []string, rows [][]string) {
	lines := append([][]string{header}, rows...)
	widths := make([]int, len(header))
	for _, line := range lines {
		for i, cell := range line {
			widths[i] = max(widths[i], displayWidth(cell))
		}
	}
	for _, line := range lines {
		var text strings.Builder
		for i, cell := range line {
			text.WriteString(cell)
			text.WriteString(strings.Repeat(" ", widths[i]-displayWidth(cell)+2))
		}
		fmt.Println(strings.TrimRight(text.String(), " "))
	}
}
