package supervisor

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pithos-day/mcfleet/internal/preset"
)

func TestMask(t *testing.T) {
	hide := masker(preset.Log{})
	for line, want := range map[string]string{
		"[00:43:25] [Server thread/INFO]: [Not Secure] <Gou> 本文":            "[00:43:25] [Server thread/INFO]: [Not Secure] <Gou> （記録していません）",
		"[00:43:25 INFO]: <Kai> Kai fell from a high place":                 "[00:43:25 INFO]: <Kai> （記録していません）",
		"[00:43:25 INFO]: [Not Secure] [Rcon] こんにちは":                        "[00:43:25 INFO]: [Not Secure] [Rcon] （記録していません）",
		"[00:43:25 INFO]: * Kai waves":                                      "[00:43:25 INFO]: * Kai （記録していません）",
		"[00:43:25 INFO]: Kai issued server command: /login hunter2":        "[00:43:25 INFO]: Kai issued server command: /login （記録していません）",
		"[00:43:25 INFO]: Kai issued server command: /list":                 "[00:43:25 INFO]: Kai issued server command: /list",
		"[00:32:50 INFO]: Kai[/127.0.0.1:42872] logged in with entity id 4": "[00:32:50 INFO]: Kai[/（IP）] logged in with entity id 4",
		"[00:32:50 INFO]: Kai[/[2001:db8::1]:42872] logged in":              "[00:32:50 INFO]: Kai[/（IP）] logged in",
		"[00:32:50 INFO]: Banned IP 203.0.113.5: x":                         "[00:32:50 INFO]: Banned IP （IP）: x",
		"[00:32:50 INFO]: Starting Minecraft server on 127.0.0.1:25700":     "[00:32:50 INFO]: Starting Minecraft server on 127.0.0.1:25700",
		"[00:32:50 INFO]: Kai fell from a high place":                       "[00:32:50 INFO]: Kai fell from a high place",
		"[00:32:50 INFO]: This server is running Paper version 26.4.1-90":   "[00:32:50 INFO]: This server is running Paper version 26.4.1-90",
	} {
		if got := hide(line); got != want {
			t.Errorf("伏せた結果 = %q\n期待は %q", got, want)
		}
	}
	show := masker(preset.Log{Events: map[string]bool{"chat": true}, Privacy: preset.Privacy{IP: true}})
	const line = "[00:43:25 INFO]: <Kai> 203.0.113.5"
	if got := show(line); got != line {
		t.Errorf("記録する設定なのに伏せた: %q", got)
	}
}

func TestConsoleDetection(t *testing.T) {
	const done, rcon = "Done (1.0s)! For help, type \"help\"\n", "RCON running on 127.0.0.1:1\n"
	for name, c := range map[string]struct {
		output                  string
		ready, stopped, crashed bool
	}{
		"バニラ":        {"[01:00:00] [Server thread/INFO]: " + done + "[01:00:00] [Server thread/INFO]: " + rcon, true, false, false},
		"Paper":      {"[01:00:00 INFO]: " + rcon + "\x1b[m[01:00:00 INFO]: " + done, true, false, false},
		"Done だけ":    {"[01:00:00 INFO]: " + done, false, false, false},
		"チャットに書かれた文": {"[01:00:00 INFO]: <Kai> " + done + "[01:00:00 INFO]: <Kai> [01:00:00 INFO]: " + rcon + "[01:00:00 INFO]: <Kai> Stopping the server\n", false, false, false},
		"ゲーム内での停止":   {"[01:00:00] [Server thread/INFO]: [Kai: Stopping the server]\n", false, true, false},
		"例外":         {"[01:00:00 ERROR]: Encountered an unexpected exception\n", false, false, true},
	} {
		console := openConsole(filepath.Join(t.TempDir(), "console.jsonl"), masker(preset.Log{}))
		console.consume(strings.NewReader(c.output))
		ready := false
		select {
		case <-console.ready:
			ready = true
		default:
		}
		if ready != c.ready || console.stopped != c.stopped || console.crashed != c.crashed {
			t.Errorf("%s: ready=%v stopped=%v crashed=%v", name, ready, console.stopped, console.crashed)
		}
	}
}
