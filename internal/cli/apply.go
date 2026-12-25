package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var applyCommands = []command{
	{"preset default", "[<プリセット名>]", "create で --preset を省いたときに使うプリセットを選ぶ。名前を省くと、今の既定を表示する", setupPresetDefault},
	{
		"preset import", "<サーバーのフォルダ> <プリセット名> [--default] [--set キー=値]... [--yes]",
		"mcfleet で作っていないサーバーの設定（server.properties、ホワイトリスト、op、版、メモリ）を、プリセットとして取り込む", setupPresetImport,
	},
	{"preset save", "<サーバー名> <プリセット名> [--default] [--yes]", "mcfleet のサーバーの今の設定を、プリセットとして保存する。--default は create の既定にもする", setupPresetSave},
	{"preset diff", "<サーバー名> [<プリセット名>] [--json]", "サーバーの設定とプリセットの差分を表示する。省くと、作成に使ったもの", setupPresetDiff},
	{"preset apply", "<サーバー名> [<プリセット名>] [--yes] [--json]", "プリセットを再適用する。次の起動から効く", setupPresetApply},
}

// savePreset は、利用者のプリセットを書く。makeDefault なら、create の既定にもする。
func savePreset(ctx context.Context, name, text string, yes, makeDefault bool) error {
	path := filepath.Join(preset.UserDir(preset.KindServer), name+".toml")
	if sys.Exists(path) {
		if err := confirm(ctx, fmt.Sprintf("%s を上書きしますか？", path), yes); err != nil {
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
	if makeDefault {
		return setDefaultPreset(name)
	}
	return nil
}

func setDefaultPreset(name string) error {
	if _, err := resolveSettings(name, "", nil); err != nil { // 壊れたプリセットは既定にしない
		return err
	}
	if err := config.SetDefaultPreset(name); err != nil {
		return err
	}
	fmt.Printf("create の既定を、プリセット %s にしました\n", name)
	return nil
}

func setupPresetDefault(*flag.FlagSet) runFunc {
	return func(_ context.Context, args []string) error {
		if len(args) > 1 {
			return usagef("プリセット名を1つ指定してください")
		}
		if len(args) == 1 {
			return setDefaultPreset(args[0])
		}
		name, err := defaultPreset()
		if err == nil {
			fmt.Println(name)
		}
		return err
	}
}

func setupPresetImport(flags *flag.FlagSet) runFunc {
	var set listFlag
	flags.Var(&set, "set", "")
	makeDefault := flags.Bool("default", false, "")
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) != 2 {
			return usagef("サーバーのフォルダとプリセット名を指定してください")
		}
		if err := preset.CheckName(args[1]); err != nil {
			return err
		}
		dir, err := filepath.Abs(sys.ExpandHome(args[0]))
		if err != nil {
			return err
		}
		overrides, err := preset.ParseOverrides(set)
		if err != nil {
			return err
		}
		profile, err := fleet.ReadProfile(dir)
		if err != nil {
			return err
		}
		text, err := preset.Compose(profile.Layer, overrides, dir)
		if err != nil {
			return err
		}
		if err := savePreset(ctx, args[1], text, *yes, *makeDefault); err != nil {
			return err
		}
		for _, note := range profile.Notes {
			progress("・%s", note)
		}
		return nil
	}
}

func setupPresetSave(flags *flag.FlagSet) runFunc {
	makeDefault := flags.Bool("default", false, "")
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
		// ゲーム内のコマンドで登録した人も含める
		if settings.Server.Players, err = srv.Players(settings.Server); err != nil {
			return err
		}
		text, err := preset.ToTOML(resolvedServer{settings.LogPreset, settings.Server})
		if err != nil {
			return err
		}
		return savePreset(ctx, args[1], text, *yes, *makeDefault)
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
