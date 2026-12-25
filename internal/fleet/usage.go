package fleet

import (
	"context"
	"sync"
	"time"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Overview は一覧の1行分。
type Overview struct {
	Server server.Server
	// Settings は、動いているサーバーでは起動したときの設定、止まっているサーバーでは今の設定。
	Settings server.Settings
	Status   Status
	Memory   int64   // 常駐メモリ（バイト）。動いていなければ 0
	CPU      float64 // 使用率（%）。1コアを使い切ると 100
	Err      error
}

const cpuSample = 200 * time.Millisecond

// Survey は、サーバーの状態と使用量を同時に調べる。1台を読めなくても、残りは調べる。
func Survey(ctx context.Context, servers []server.Server) []Overview {
	overviews := make([]Overview, len(servers))
	var group sync.WaitGroup
	for i, srv := range servers {
		group.Go(func() { overviews[i] = survey(ctx, srv) })
	}
	group.Wait()
	return overviews
}

func survey(ctx context.Context, srv server.Server) Overview {
	o := Overview{Server: srv}
	if o.Status, o.Err = InspectWithPlayers(ctx, srv); o.Err != nil {
		return o
	}
	if run := o.Status.Run; run.ProcessAlive() {
		o.Settings = run.Settings
		before, _ := run.Process.Usage()
		began := time.Now()
		time.Sleep(cpuSample)
		after, memory := run.Process.Usage()
		o.Memory = memory
		if after > before {
			o.CPU = float64(after-before) / sys.ClockTicks / time.Since(began).Seconds() * 100
		}
		return o
	}
	o.Settings, o.Err = srv.Settings()
	return o
}
