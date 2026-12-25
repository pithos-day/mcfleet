package fleet

import (
	"context"
	"os"
	"slices"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Clone は、ワールドと設定を複製した新しいサーバーを作る。
// ID、ポート、パスワードは新しく割り当て、起動回の記録は引き継がない。port が 0 なら、ゲームのポートも自動で選ぶ。
func Clone(
	ctx context.Context, source server.Server, name string, port int, cfg config.Config, progress Progress,
) (server.Server, error) {
	held, err := lock(ctx, source, progress)
	if err != nil {
		return server.Server{}, err
	}
	defer held.Release()
	source, err = server.Load(source.Name)
	if err != nil {
		return source, err
	}
	settings, err := source.Settings()
	if err != nil {
		return source, err
	}
	// 初回コマンドを実行済みなら、その結果はワールドに入っているので、複製先では実行しない
	record := server.Record{
		Tags: slices.Clone(source.Tags), Ports: server.Ports{Game: port}, Seed: source.Seed,
		InitDone: source.InitDone, PlayersPending: source.PlayersPending,
		Preset: source.Preset, LogOverride: source.LogOverride, Overrides: source.Overrides,
	}
	return server.Install(ctx, name, cfg, record, settings, func(data string) error {
		duplicate := func(bool) error {
			progress("%s: %s を複製しています", name, source.Name)
			if err := os.Remove(data); err != nil {
				return err
			}
			_, err := server.CopyTree(ctx, source.DataDir(), data,
				"logs", "crash-reports", "debug", "world/session.lock")
			return err
		}
		if !sys.Exists(source.WorldDir()) {
			return duplicate(false) // まだ起動していないので、設定だけを複製する
		}
		return withQuietWorld(ctx, source, duplicate)
	})
}
