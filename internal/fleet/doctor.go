package fleet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Level は点検結果の重さ。
type Level string

const (
	LevelOK    Level = "ok"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// Finding は点検結果の1件。
type Finding struct {
	Level   Level  `json:"level"`
	Topic   string `json:"topic"`
	Message string `json:"message"`
}

type doctor struct {
	cfg      config.Config
	findings []Finding
}

func (d *doctor) add(level Level, topic, format string, args ...any) {
	d.findings = append(d.findings, Finding{level, topic, fmt.Sprintf(format, args...)})
}

// Diagnose は環境とサーバーを点検する。何も変更しない。
func Diagnose(ctx context.Context) []Finding {
	d := &doctor{}
	var err error
	if d.cfg, err = config.Load(); err != nil {
		d.add(LevelError, "設定", "%v", err)
		return d.findings
	}
	if d.cfg.EULA {
		d.add(LevelOK, "EULA", "同意済み")
	} else {
		d.add(LevelWarn, "EULA", "まだ同意していないので、サーバーを作成・起動できません")
	}
	d.checkResources()
	servers := d.loadServers()
	d.checkJava(servers)
	d.checkServers(ctx, servers)
	d.checkLeftovers(servers)
	return d.findings
}

func (d *doctor) checkResources() {
	if available, err := sys.MemAvailable(); err != nil {
		d.add(LevelError, "メモリ", "%v", err)
	} else {
		d.add(LevelOK, "メモリ", "使えるメモリは %s", sys.FormatBytes(available))
	}
	dir := sys.DataDir()
	for !sys.Exists(dir) {
		dir = filepath.Dir(dir)
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(dir, &disk); err != nil {
		d.add(LevelError, "ディスク", "%v", err)
		return
	}
	free, level := int64(disk.Bavail)*disk.Bsize, LevelOK
	if free < 10<<30 {
		level = LevelWarn
	}
	d.add(level, "ディスク", "%s の空きは %s", dir, sys.FormatBytes(free))
}

func (d *doctor) loadServers() []server.Server {
	names, err := server.Names()
	if err != nil {
		d.add(LevelError, "サーバー", "%v", err)
	}
	var servers []server.Server
	for _, name := range names {
		srv, err := server.Load(name)
		if err == nil {
			_, err = srv.Settings()
		}
		if err != nil {
			d.add(LevelError, name, "%v", err)
			continue
		}
		servers = append(servers, srv)
	}
	return servers
}

func (d *doctor) checkJava(servers []server.Server) {
	javas := mcversion.FindJavas(d.cfg)
	if len(javas) == 0 {
		d.add(LevelError, "Java", "見つかりません（探した場所: %s、JAVA_HOME、PATH）", strings.Join(d.cfg.Java.Search, "、"))
	}
	for _, java := range javas {
		d.add(LevelOK, "Java", "%s（%s）", java.Version, java.Path)
	}
	users := map[mcversion.Target][]string{}
	for _, srv := range servers {
		if settings, err := srv.Settings(); err == nil {
			users[settings.Target()] = append(users[settings.Target()], srv.Name)
		}
	}
	for target, names := range users {
		version, ok := mcversion.Find(target.ID())
		if !ok {
			d.add(LevelWarn, "本体", "%s がありません。次の起動のときに取得します（使用: %s）", target, strings.Join(names, "、"))
		} else if _, err := mcversion.SelectJava(d.cfg, version.JavaMajor); err != nil {
			d.add(LevelError, "Java", "%s に必要な Java %d 以上がありません（使用: %s）", target, version.JavaMajor, strings.Join(names, "、"))
		}
	}
}

func (d *doctor) checkServers(ctx context.Context, servers []server.Server) {
	owners := map[int]string{}
	for _, srv := range servers {
		status, err := Inspect(ctx, srv, false)
		if err != nil {
			d.add(LevelError, srv.Name, "%v", err)
			continue
		}
		before := len(d.findings)
		switch status.State {
		case StateOrphaned:
			d.add(LevelError, srv.Name, "監視プロセスが落ちて、Java だけが残っています（PID %d）。mcfleet stop %s で止められます", status.Run.Process.PID, srv.Name)
		case StateUnresponsive:
			d.add(LevelError, srv.Name, "監視プロセスが応答しません。mcfleet kill %s で強制終了できます", srv.Name)
		case StateCrashed:
			d.add(LevelWarn, srv.Name, "前回は異常終了しました（mcfleet info %s で確認）", srv.Name)
		}
		if srv.InitDone && !sys.Exists(srv.WorldDir()) {
			d.add(LevelError, srv.Name, "ワールドがありません。復元の途中で落ちた可能性があります（mcfleet backup list %s で確認）", srv.Name)
		}
		if run := status.Run; run != nil && run.LostLines > 0 {
			d.add(LevelWarn, srv.Name, "最後の起動回で、コンソールの %d 行を記録できていません", run.LostLines)
		}
		for _, port := range []int{srv.Ports.Game, srv.Ports.RCON} {
			if owner, ok := owners[port]; ok {
				d.add(LevelError, srv.Name, "ポート %d が %s と重なっています", port, owner)
			}
			owners[port] = srv.Name
			if !status.State.Active() && !server.PortFree(port) {
				d.add(LevelError, srv.Name, "ポート %d を、ほかのプロセスが使っています", port)
			}
		}
		if len(d.findings) == before {
			d.add(LevelOK, srv.Name, "%s", status.State)
		}
	}
}

// checkLeftovers は、途中で落ちた処理が残したファイルと、持ち主のいない監視プロセスを探す。
func (d *doctor) checkLeftovers(servers []server.Server) {
	known := map[string]server.Server{}
	for _, srv := range servers {
		known[srv.ID] = srv
	}
	for _, pattern := range []string{
		filepath.Join(sys.ServersDir(), sys.TempPrefix+"*"),
		filepath.Join(sys.ServersDir(), "*", "data", sys.TempPrefix+"*"),
		filepath.Join(sys.ServersDir(), "*", "runs", sys.TempPrefix+"*"),
		filepath.Join(sys.JarsDir(), "*", sys.TempPrefix+"*"),
		filepath.Join(sys.BackupsDir(), "*", sys.TempPrefix+"*"),
	} {
		paths, _ := filepath.Glob(pattern) // 誤りになるのは、パターンの形が悪いときだけ
		for _, path := range paths {
			d.add(LevelWarn, "残骸", "作りかけのファイルがあります。ほかの mcfleet が動いていなければ消せます: %s", path)
		}
	}
	sockets, _ := filepath.Glob(filepath.Join(sys.RuntimeDir(), "*.sock"))
	for _, path := range sockets {
		id := strings.TrimSuffix(filepath.Base(path), ".sock")
		srv, ok := known[id]
		if !ok {
			continue // 別の XDG_DATA_HOME で動いているサーバーかもしれない
		}
		if running, err := srv.SupervisorRunning(); err == nil && !running {
			d.add(LevelOK, "残骸", "古いソケットがあります。次の起動のときに作り直します: %s", path)
		}
	}
	d.checkStrays(known)
}

// checkStrays は、サーバーのフォルダが消えたのに動いている監視プロセスを探す。
func (d *doctor) checkStrays(known map[string]server.Server) {
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) != 4 || args[1] != supervisor.Arg {
			continue
		}
		if _, ok := known[args[3]]; ok || !sameDataDir(filepath.Dir(path)) {
			continue
		}
		d.add(LevelError, "残骸", "サーバー %s のフォルダがないのに、監視プロセスが動いています（PID %s）", args[2], filepath.Base(filepath.Dir(path)))
	}
}

// sameDataDir は、プロセスが今と同じ保存先を使っているかを、環境変数から判断する。
func sameDataDir(proc string) bool {
	data, err := os.ReadFile(filepath.Join(proc, "environ"))
	if err != nil {
		return false
	}
	const name = "XDG_DATA_HOME="
	for entry := range strings.SplitSeq(string(data), "\x00") {
		if value, ok := strings.CutPrefix(entry, name); ok {
			return value == os.Getenv("XDG_DATA_HOME")
		}
	}
	return os.Getenv("XDG_DATA_HOME") == ""
}
