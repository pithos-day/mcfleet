package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var applyCommands = []command{
	{"preset save", "<サーバー名> <プリセット名> [--yes]", "サーバーの今の設定を、プリセットとして保存する", setupPresetSave},
	{"preset diff", "<サーバー名> [<プリセット名>] [--json]", "サーバーの設定とプリセットの差分を表示する。省くと、作成に使ったもの", setupPresetDiff},
	{"preset apply", "<サーバー名> [<プリセット名>] [--yes] [--json]", "プリセットを再適用する。次の起動から効く", setupPresetApply},
}

func setupPresetSave(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) != 2 {
			return usagef("サーバー名とプリセット名を指定してください")
		}
		srv, err := server.Load(args[0])
		if err != nil {
			return err
		}
		if err := preset.CheckName(args[1]); err != nil {
			return err
		}
		settings, err := srv.Settings()
		if err != nil {
			return err
		}
		text, err := preset.ToTOML(resolvedServer{settings.LogPreset, settings.Server})
		if err != nil {
			return err
		}
		path := filepath.Join(preset.UserDir(preset.KindServer), args[1]+".toml")
		if sys.Exists(path) {
			if err := confirm(ctx, fmt.Sprintf("%s を上書きしますか？", path), *yes); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := sys.WriteFileAtomic(path, []byte(text), 0o644); err != nil {
			return err
		}
		fmt.Printf("%s に保存しました\n", path)
		return nil
	}
}

// comparison は、preset diff と apply に共通の、差分を求めた結果。
type comparison struct {
	srv     server.Server
	preset  string
	desired server.Settings
	changes []fleet.Change
}

func compare(args []string) (comparison, error) {
	var c comparison
	if len(args) != 1 && len(args) != 2 {
		return c, usagef("サーバー名を1つ指定してください")
	}
	var err error
	if c.srv, err = server.Load(args[0]); err != nil {
		return c, err
	}
	c.preset = c.srv.Preset
	if len(args) == 2 {
		c.preset = args[1]
	}
	// 作成時に --set と --log で指定した内容は、プリセットより優先する
	if c.desired, err = resolveSettings(c.preset, c.srv.LogOverride, c.srv.Overrides); err != nil {
		return c, err
	}
	current, err := c.srv.Settings()
	if err != nil {
		return c, err
	}
	c.changes, err = fleet.Diff(c.srv, current, c.desired)
	return c, err
}

func (c comparison) print() {
	if len(c.changes) == 0 {
		fmt.Printf("%s の設定は、プリセット %s と同じです\n", c.srv.Name, c.preset)
		return
	}
	orNone := func(value string) string {
		if value == "" {
			return "（なし）"
		}
		return value
	}
	var rows [][]string
	for _, change := range c.changes {
		note := ""
		if change.Blocked != "" {
			note = "適用できない: " + change.Blocked
		}
		rows = append(rows, []string{change.Key, orNone(change.Current), orNone(change.Desired), note})
	}
	printTable([]string{"項目", "今の設定", "プリセット " + c.preset, "備考"}, rows)
}

func setupPresetDiff(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(_ context.Context, args []string) error {
		c, err := compare(args)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(c.changes)
		}
		c.print()
		return nil
	}
}

func setupPresetApply(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		c, err := compare(args)
		if err != nil {
			return err
		}
		if !*asJSON {
			c.print()
		}
		for _, warning := range preset.RecordingWarnings(c.desired.Server, c.desired.Log) {
			warn(warning)
		}
		applicable := 0
		for _, change := range c.changes {
			if change.Blocked == "" {
				applicable++
			}
		}
		if applicable > 0 {
			question := fmt.Sprintf("%s に %d 件を適用しますか？", c.srv.Name, applicable)
			if err := confirm(ctx, question, *yes); err != nil {
				return err
			}
		}
		if err := fleet.Apply(ctx, c.srv, c.preset, c.desired, progress); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(c.changes)
		}
		if applicable > 0 {
			fmt.Printf("%s: %d 件を適用しました。次の起動から効きます\n", c.srv.Name, applicable)
		}
		return nil
	}
}
