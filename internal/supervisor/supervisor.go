// Package supervisor は、サーバー1台に1つ付く監視プロセスと、CLI からそれを操作する手段を持つ。
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Arg は、自分自身を監視プロセスとして起動するときの、内部用の引数。
const Arg = "__supervisor"

const (
	// healthyUptime より長く動いた後の異常終了は、連続した失敗とみなさない。
	healthyUptime = 10 * time.Minute
	maxBackoff    = 30 * time.Second
)

// Main は監視プロセスの本体。標準エラーは supervisor.log につながっている。
func Main(args []string) int {
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if len(args) != 2 {
		logger.Print("引数が正しくありません")
		return 2
	}
	if err := run(args[0], args[1], logger); err != nil {
		logger.Printf("エラー: %v", err)
		return 1
	}
	return 0
}

func run(name, id string, logger *log.Logger) error {
	srv, err := server.Load(name)
	if err != nil {
		return err
	}
	if srv.ID != id {
		return fmt.Errorf(`サーバー "%s" の ID が違います`, name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lock, err := srv.LockSupervisor(ctx)
	if err != nil {
		return err
	}
	defer lock.Release()
	// 監視プロセスだけが落ちて残った Java と、同じワールドを開かないようにする
	if latest, err := srv.LatestRun(); err != nil {
		return err
	} else if latest.ProcessAlive() {
		return errors.New("前回の Java がまだ動いています")
	}

	s := newSupervisor(srv, logger)
	if err := s.listen(); err != nil {
		return err
	}
	defer s.close()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	signal.Ignore(syscall.SIGHUP)
	go func() {
		for received := range signals {
			logger.Printf("%v を受け取ったので、サーバーを停止します", received)
			go s.stopUntilFinished()
		}
	}()
	return s.superviseAll()
}

// superviseAll は、必要なら再起動しながら、サーバーが終わるまで見張る。
func (s *supervisor) superviseAll() error {
	for retries := 0; ; retries++ {
		run, err := s.superviseOnce()
		if err != nil {
			s.finish(err)
			return err
		}
		restart := run.Settings.Server.Restart
		if run.ReadyAt != nil && run.EndedAt.Sub(*run.ReadyAt) > healthyUptime {
			retries = 0
		}
		if run.EndReason != server.EndCrashed || retries >= restart.MaxRetries || s.stopRequested() {
			s.finish(nil)
			return nil
		}
		wait := min(time.Second<<min(retries, 10), maxBackoff)
		s.logger.Printf("異常終了したので、%v 後に再起動します（%d/%d 回目）", wait, retries+1, restart.MaxRetries)
		s.setState(StateRestarting)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		err = s.waitFor(ctx, func() bool { return s.stopping })
		cancel()
		if err == nil { // 待っている間に停止を頼まれた
			s.finish(nil)
			return nil
		}
	}
}

// prepare は、起動に必要なファイルを書き、起動回の記録を作る。
func (s *supervisor) prepare() (server.Run, *exec.Cmd, error) {
	var run server.Run
	cfg, err := config.Load()
	if err != nil {
		return run, nil, err
	}
	if !cfg.EULA {
		return run, nil, errors.New("設定に EULA への同意がありません")
	}
	srv, err := server.Load(s.srv.Name)
	if err != nil {
		return run, nil, err
	}
	settings, err := srv.Settings()
	if err != nil {
		return run, nil, err
	}
	version, ok := mcversion.Find(settings.Target().ID())
	if !ok {
		return run, nil, fmt.Errorf("サーバー本体がありません（%s）", settings.Target())
	}
	java, err := mcversion.SelectJava(cfg, version.JavaMajor)
	if err != nil {
		return run, nil, err
	}
	if err := server.WriteProperties(srv.Record, settings, srv.DataDir(), nil); err != nil {
		return run, nil, err
	}
	if err := os.WriteFile(filepath.Join(srv.DataDir(), "eula.txt"), []byte("eula=true\n"), 0o644); err != nil {
		return run, nil, err
	}
	if srv.PlayersPending {
		if err := srv.RegisterPlayers(settings.Server.Players); err != nil {
			return run, nil, err
		}
		if _, err := srv.Update(context.Background(), func(record *server.Record) { record.PlayersPending = false }); err != nil {
			return run, nil, err
		}
	}
	self, err := sys.IdentifyProcess(os.Getpid())
	if err != nil {
		return run, nil, err
	}
	now := time.Now()
	run = server.Run{
		Schema: 1, ID: server.NewRunID(now), ServerID: srv.ID, ServerName: srv.Name, StartedAt: now,
		Loader: version.Loader, Version: version.Version, Build: version.Build, Seed: srv.Seed, Java: java, Supervisor: self, Socket: sys.SocketPath(srv.ID),
		Settings: settings, Warnings: []string{},
	}
	if err := os.MkdirAll(srv.RunDir(run.ID), 0o755); err != nil {
		return run, nil, err
	}
	args := []string{
		"-Xms" + settings.Server.Memory.Min, "-Xmx" + settings.Server.Memory.Max,
		"-Dfile.encoding=UTF-8", "-Dstdout.encoding=UTF-8", "-Dstderr.encoding=UTF-8",
	}
	if version.Loader == mcversion.Paper {
		// 端末ではないので、行の編集と色付けをさせない
		args = append(args, "-Dterminal.jline=false", "-Dterminal.ansi=false")
		// log4mc が入っていなければ、使われないだけ
		recorder, err := record.WriteConfig(srv, run)
		if err != nil {
			return run, nil, err
		}
		args = append(args, recorder)
	}
	args = append(args, settings.Server.JavaArgs...)
	args = append(args, "-DbundlerRepoDir="+version.LibraryDir(), "-jar", mcversion.JarPath(version.ID), "nogui")
	cmd := exec.Command(java.Path, args...)
	cmd.Dir = srv.DataDir()
	// 監視プロセスのグループに送られたシグナルを Java が直接受けると、RCON での停止を待たずに終わってしまう
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return run, cmd, nil
}

// superviseOnce は、Java を1回起動し、終わるまで見張る。
func (s *supervisor) superviseOnce() (server.Run, error) {
	run, cmd, err := s.prepare()
	if err != nil {
		return run, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return run, err
	}
	defer reader.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	// 記録を書けないまま起動すると、監視プロセスが落ちたときに Java を見つけられなくなる
	if err := s.srv.SaveRun(run); err != nil {
		writer.Close()
		return run, err
	}
	output := openConsole(s.srv.ConsolePath(run.ID), masker(run.Settings.Log))
	err = cmd.Start()
	writer.Close()
	if err != nil {
		err = fmt.Errorf("プロセスを起動できません（Java）: %w", err)
		return run, errors.Join(err, s.srv.FinishRun(&run, server.EndCrashed, err.Error()))
	}
	if process, err := sys.IdentifyProcess(cmd.Process.Pid); err == nil {
		run.Process = &process
	}
	s.logger.Printf("Java を起動しました（PID %d、起動回 %s）", cmd.Process.Pid, run.ID)
	s.beginRun(run)

	go output.consume(reader)
	exited := make(chan struct{})
	setupDone := make(chan struct{})
	go func() {
		defer close(setupDone)
		select {
		case <-output.ready:
			s.setUp()
		case <-exited:
		}
	}()

	waitErr := cmd.Wait()
	close(exited)
	s.closeRCON()
	select {
	case <-output.ended:
	case <-time.After(3 * time.Second):
		reader.Close() // Java の子プロセスが標準出力を持ったまま残っている
		<-output.ended
	}
	<-setupDone
	return s.endRun(cmd.ProcessState, waitErr, output), nil
}

func (s *supervisor) endRun(state *os.ProcessState, waitErr error, output *console) server.Run {
	now := time.Now()
	s.mu.Lock()
	run := &s.run
	run.EndedAt = &now
	code := state.ExitCode()
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		run.Signal = status.Signal().String()
	} else {
		run.ExitCode = &code
	}
	// tick の処理中に例外が起きても終了コードは 0 なので、ログも合わせて判断する
	clean := waitErr == nil && !output.crashed && (s.stopping || output.stopped)
	switch {
	case s.killed:
		run.EndReason = server.EndKilled
	case clean:
		run.EndReason = server.EndStopped
	default:
		run.EndReason = server.EndCrashed
		run.LastLines = output.last
	}
	run.LostLines = output.lost
	if output.lostError != nil {
		run.Warnings = append(run.Warnings, fmt.Sprintf("コンソールの %d 行を記録できませんでした: %v", output.lost, output.lostError))
	}
	ended := *run
	s.mu.Unlock()
	s.saveRun()
	s.logger.Printf("Java が終わりました（%s、%v）", ended.EndReason, state)
	return ended
}
