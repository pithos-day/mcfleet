package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var pruneCommands = []command{
	{"log rebuild", "", "集計用の index.sqlite を、記録から作り直す", setupRebuild},
	{"log prune", targetUsage + " [--keep N] [--yes]", "古い起動回の記録を削除する。--keep を省くと、ログ用プリセットの keep_runs に従う", setupPrune},
}

func setupRebuild(*flag.FlagSet) runFunc {
	return func(ctx context.Context, args []string) error {
		if err := none(args); err != nil {
			return err
		}
		index, err := record.Rebuild(ctx, progress)
		if err != nil {
			return err
		}
		defer index.Close()
		runs, err := index.Runs(ctx, record.Filter{})
		if err != nil {
			return err
		}
		fmt.Printf("%d 件の起動回を取り込み直しました\n", len(runs))
		return nil
	}
}

func setupPrune(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	keepText := flags.String("keep", "", "")
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		keep, err := optionalPositive("keep", *keepText)
		if err != nil {
			return err
		}
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		plans := map[string][]string{}
		var rows [][]string
		for _, name := range names {
			srv, err := server.Load(name)
			if err != nil {
				return err
			}
			ids, err := fleet.StaleRuns(srv, keep)
			if err != nil {
				return err
			}
			for _, id := range ids {
				size, err := server.DirSize(srv.RunDir(id))
				if err != nil {
					return err
				}
				rows = append(rows, []string{name, id, sys.FormatBytes(size)})
			}
			plans[name] = ids
		}
		if len(rows) == 0 {
			fmt.Println("削除する起動回はありません")
			return nil
		}
		printTable([]string{"サーバー", "起動回", "サイズ"}, rows)
		question := fmt.Sprintf("この %d 件の記録（コンソール、出来事、状態）を削除しますか？ 元に戻せません", len(rows))
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		outcomes := runBatch(names, 1, func(name string) (int, error) {
			srv, err := server.Load(name)
			if err != nil {
				return 0, err
			}
			return len(plans[name]), fleet.RemoveRuns(ctx, srv, plans[name], progress)
		})
		return reportOutcomes(outcomes, false, func(name string, count int) string {
			return fmt.Sprintf("%s: %d 件を削除しました", name, count)
		})
	}
}
