package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
)

// parallel は、待つだけの操作を同時に行う台数。
const parallel = 16

var lifecycleCommands = []command{
	{"start", targetUsage + " [--force] [--json]", "起動し、準備が終わるまで待つ。--force はメモリの確認を省く", setupStart},
	{"stop", targetUsage + " [--json]", "安全に停止し、プロセスの終了まで待つ", setupStop},
	{"restart", targetUsage + " [--force] [--json]", "停止してから、もう一度起動する", setupRestart},
	{"kill", "<サーバー名> [--yes]", "応答しないサーバーを強制終了する。保存していない変更は失われる", setupKill},
}

func describeStart(name string, result fleet.StartResult) string {
	address := server.Address(result.Port)
	if result.Already {
		return fmt.Sprintf("%s: 既に動いています（%s）", name, address)
	}
	return fmt.Sprintf("%s: 起動しました（%s）", name, address)
}

func start(ctx context.Context, name string, cfg config.Config, force bool) (fleet.StartResult, error) {
	result, err := fleet.Start(ctx, name, cfg, force, progress)
	if !result.Already {
		for _, warning := range result.Warnings {
			warn(name + ": " + warning)
		}
	}
	return result, err
}

func setupStart(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	force := flags.Bool("force", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		cfg, err := requireEULA(ctx)
		if err != nil {
			return err
		}
		outcomes := runBatch(names, cfg.Start.Concurrency, func(name string) (fleet.StartResult, error) {
			return start(ctx, name, cfg, *force)
		})
		return reportOutcomes(outcomes, *asJSON, describeStart)
	}
}

func setupStop(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		outcomes := runBatch(names, parallel, func(name string) (fleet.StopResult, error) {
			return fleet.Stop(ctx, name, progress)
		})
		return reportOutcomes(outcomes, *asJSON, func(name string, result fleet.StopResult) string {
			if result.Already {
				return name + ": 既に止まっています"
			}
			return name + ": 停止しました"
		})
	}
}

func setupRestart(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	force := flags.Bool("force", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		cfg, err := requireEULA(ctx)
		if err != nil {
			return err
		}
		outcomes := runBatch(names, cfg.Start.Concurrency, func(name string) (fleet.StartResult, error) {
			if _, err := fleet.Stop(ctx, name, progress); err != nil {
				return fleet.StartResult{}, err
			}
			return start(ctx, name, cfg, *force)
		})
		return reportOutcomes(outcomes, *asJSON, describeStart)
	}
}

func setupKill(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		name, err := one(args, "サーバー名")
		if err != nil {
			return err
		}
		srv, err := server.Load(name)
		if err != nil {
			return err
		}
		question := fmt.Sprintf("%s を強制終了しますか？ 保存していない変更は失われます", name)
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		if err := fleet.Kill(ctx, srv); err != nil {
			return err
		}
		fmt.Printf("%s: 強制終了しました\n", name)
		return nil
	}
}
