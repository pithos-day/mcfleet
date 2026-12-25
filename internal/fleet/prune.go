package fleet

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// StaleRuns は、新しいものから keep 件を残したときに、消してよい起動回を返す。
// keep が 0 なら、ログ用プリセットの keep_runs に従う。それも 0 なら、何も消さない。
// 状態の判定に使うので、最後の起動回は必ず残る。
func StaleRuns(srv server.Server, keep int) ([]string, error) {
	if keep == 0 {
		settings, err := srv.Settings()
		if err != nil {
			return nil, err
		}
		if keep = settings.Log.Retention.KeepRuns; keep == 0 {
			return nil, nil
		}
	}
	ids, err := srv.RunIDs()
	if err != nil {
		return nil, err
	}
	return ids[:max(len(ids)-keep, 0)], nil
}

// RemoveRuns は、起動回の記録を消す。
func RemoveRuns(ctx context.Context, srv server.Server, ids []string, progress Progress) error {
	held, err := lock(ctx, srv, progress)
	if err != nil {
		return err
	}
	defer held.Release()
	current, err := srv.RunIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.Contains(current, id) {
			continue
		}
		if run, err := srv.LoadRun(id); err == nil && run.ProcessAlive() || id == current[len(current)-1] {
			return fmt.Errorf("起動回 %s は使用中か、最後の起動回なので消せません", id)
		}
		// 途中で落ちても、壊れた起動回として見えないようにする
		doomed := sys.TempSibling(srv.RunDir(id))
		if err := os.Rename(srv.RunDir(id), doomed); err != nil {
			return err
		}
		if err := os.RemoveAll(doomed); err != nil {
			return err
		}
	}
	return nil
}
