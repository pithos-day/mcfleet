package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/server"
)

var createCommands = []command{
	{
		"create",
		"<名前> [--count N | --seeds 1,2,3] [--preset P] [--log L] [--set キー=値]... [--tag T]... [--json]",
		"サーバーを作る。--count と --seeds では、<名前>-1 のような名前で複数台を作る。--preset を省くと、preset default で選んだものを使う",
		setupCreate,
	},
}

type createResult struct {
	ID      string       `json:"id"`
	Loader  string       `json:"loader"`
	Version string       `json:"version"`
	Build   int          `json:"build,omitempty"`
	Ports   server.Ports `json:"ports"`
	Seed    string       `json:"seed"`
	Preset  string       `json:"preset"`
}

func newCreateResult(srv server.Server, settings server.Settings) createResult {
	target := settings.Target()
	return createResult{srv.ID, target.Loader, target.Version, target.Build, srv.Ports, srv.Seed, srv.Preset}
}

type createOptions struct {
	count, seeds, preset, log string
	set, tags                 listFlag
}

var tagPattern = regexp.MustCompile(`^[^\s,]{1,64}$`)

func checkTags(tags []string) error {
	for _, tag := range tags {
		if !tagPattern.MatchString(tag) {
			return usagef(`タグ "%s" は使えません。空白とカンマを含まない64文字以内で指定してください`, tag)
		}
	}
	return nil
}

// numbered は <接頭辞>-1 から始まる名前を返す。count が空なら、名前をそのまま使う。
func numbered(name, count string) ([]string, error) {
	if count == "" {
		return []string{name}, nil
	}
	n, err := positive("count", count)
	if err != nil {
		return nil, err
	}
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s-%d", name, i+1)
	}
	return names, nil
}

// specs は、作るサーバーの一覧を組み立てる。版はまだ latest のことがある。
func (o createOptions) specs(name string) ([]server.Spec, error) {
	if err := checkTags(o.tags); err != nil {
		return nil, err
	}
	var seeds []string
	if o.seeds != "" {
		if o.count != "" {
			return nil, usagef("--count と --seeds は同時に指定できません")
		}
		seeds = strings.Split(o.seeds, ",")
		for _, seed := range seeds {
			if strings.TrimSpace(seed) == "" { // 「1,,3」のような書き間違い
				return nil, usagef("--seeds に空の値があります")
			}
		}
		o.count = fmt.Sprint(len(seeds))
	}
	names, err := numbered(name, o.count)
	if err != nil {
		return nil, err
	}
	specs := make([]server.Spec, len(names))
	for i, name := range names {
		if err := server.CheckName(name); err != nil {
			return nil, err
		}
		overrides := slices.Clone([]string(o.set))
		if seeds != nil {
			overrides = append(overrides, "world.seed="+seeds[i])
		}
		settings, err := resolveSettings(o.preset, o.log, overrides)
		if err != nil {
			return nil, err
		}
		specs[i] = server.Spec{
			Name: name, Tags: slices.Compact(slices.Sorted(slices.Values(o.tags))),
			Preset: o.preset, LogOverride: o.log, Overrides: overrides, Settings: settings,
		}
	}
	return specs, nil
}

func resolveSettings(name, logOverride string, overrides []string) (server.Settings, error) {
	var settings server.Settings
	layer, err := preset.ParseOverrides(overrides)
	if err != nil {
		return settings, err
	}
	settings.Server, settings.LogPreset, err = preset.LoadServer(name, layer)
	if err != nil {
		return settings, err
	}
	if logOverride != "" {
		settings.LogPreset = logOverride
	}
	settings.Log, err = preset.LoadLog(settings.LogPreset)
	return settings, err
}

// defaultPreset は、--preset を省いたときに使うプリセットの名前を返す。
func defaultPreset() (string, error) {
	cfg, err := config.Load()
	return cmp.Or(cfg.DefaultPreset, preset.DefaultServer), err
}

func setupCreate(flags *flag.FlagSet) runFunc {
	var options createOptions
	flags.StringVar(&options.count, "count", "", "")
	flags.StringVar(&options.seeds, "seeds", "", "")
	flags.StringVar(&options.preset, "preset", "", "")
	flags.StringVar(&options.log, "log", "", "")
	flags.Var(&options.set, "set", "")
	flags.Var(&options.tags, "tag", "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		name, err := one(args, "サーバー名")
		if err != nil {
			return err
		}
		if options.preset == "" {
			if options.preset, err = defaultPreset(); err != nil {
				return err
			}
		}
		// ダウンロードなどの時間のかかる処理より先に、設定の誤りを見つける
		specs, err := options.specs(name)
		if err != nil {
			return err
		}
		settings := specs[0].Settings // 台ごとに違うのはシード値だけ
		for _, warning := range preset.RecordingWarnings(settings.Server, settings.Log) {
			warn(warning)
		}
		if err := server.CheckFiles(settings.Server); err != nil {
			return err
		}
		cfg, err := requireEULA(ctx)
		if err != nil {
			return err
		}
		target, err := mcversion.Resolve(ctx, settings.Target())
		if err != nil {
			return err
		}
		installed, err := mcversion.Ensure(ctx, target, cfg, progress)
		if err != nil {
			return err
		}
		noteChannel(installed)
		names := make([]string, len(specs))
		byName := map[string]server.Spec{}
		for i, spec := range specs {
			spec.Settings.Server.Version, spec.Settings.Server.Build = target.Version, target.Build
			names[i], byName[spec.Name] = spec.Name, spec
		}
		// 名前の順にポートが並ぶよう、1台ずつ作る
		outcomes := runBatch(names, 1, func(name string) (createResult, error) {
			created, err := server.Create(ctx, byName[name], cfg)
			return newCreateResult(created, byName[name].Settings), err
		})
		return report(outcomes, *asJSON, func(name string, result createResult) string {
			seed := result.Seed
			if seed == "" {
				seed = "既存のワールドに従う"
			}
			return fmt.Sprintf("%s: 作成しました（%s、ポート %d、シード値 %s）", name, target, result.Ports.Game, seed)
		})
	}
}

func positive(name, text string) (int, error) {
	var number int
	if _, err := fmt.Sscanf(text, "%d", &number); err != nil || fmt.Sprint(number) != text || number < 1 {
		return 0, usagef("--%s には 1 以上の整数を指定してください", name)
	}
	if number > 1000 && name == "count" {
		return 0, errors.New("--count は 1000 以下で指定してください")
	}
	return number, nil
}
