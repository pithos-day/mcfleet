package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/rcon"
	"github.com/pithos-day/mcfleet/internal/record"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

const (
	execTimeout = 60 * time.Second
	// saveTimeout は save-all flush の上限。大きなワールドでは、保存に時間がかかる。
	saveTimeout = 10 * time.Minute
)

type supervisor struct {
	// srv は起動時に読んだもの。シード値などは後から変わるので、名前、ID、ポート、パスワードだけに使う。
	srv      server.Server
	logger   *log.Logger
	listener net.Listener
	requests sync.WaitGroup

	// rcon は1本の接続を使い回すための、長さ1のチャネル。取り出した goroutine だけが使える。
	rcon chan *rcon.Client

	mu       sync.Mutex
	changed  chan struct{} // 下のどれかが変わるたびに、閉じて作り直す
	state    State
	run      server.Run
	stopping bool
	killed   bool
	holding  bool
	failure  error // 監視を続けられなくなった理由
	conns    map[net.Conn]bool
}

func newSupervisor(srv server.Server, logger *log.Logger) *supervisor {
	s := &supervisor{
		srv: srv, logger: logger, state: StateStarting,
		rcon: make(chan *rcon.Client, 1), changed: make(chan struct{}), conns: map[net.Conn]bool{},
	}
	s.rcon <- nil
	return s
}

// update は状態を変え、waitFor で待っている goroutine に知らせる。
func (s *supervisor) update(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
	close(s.changed)
	s.changed = make(chan struct{})
}

// waitFor は、condition が満たされるまで待つ。condition はロックを持った状態で呼ばれる。
func (s *supervisor) waitFor(ctx context.Context, condition func() bool) error {
	for {
		s.mu.Lock()
		ok, changed := condition(), s.changed
		s.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (s *supervisor) setState(state State) { s.update(func() { s.state = state }) }

func (s *supervisor) stopRequested() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

func (s *supervisor) beginRun(run server.Run) {
	s.update(func() {
		s.run = run
		s.state = StateStarting
		if s.stopping {
			s.state = StateStopping
		}
	})
	s.saveRun()
}

func (s *supervisor) finish(failure error) {
	s.update(func() { s.state, s.failure = StateFinished, failure })
}

func (s *supervisor) saveRun() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.srv.SaveRun(s.run); err != nil {
		s.logger.Printf("run.json を書けません: %v", err)
	}
}

func (s *supervisor) addWarning(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	s.logger.Printf("警告: %s", message)
	s.update(func() { s.run.Warnings = append(slices.Clone(s.run.Warnings), message) })
}

// exec は RCON でコマンドを送る。接続がなければつなぐ。
func (s *supervisor) exec(ctx context.Context, command string) (string, error) {
	var client *rcon.Client
	select {
	case client = <-s.rcon:
	case <-ctx.Done():
		return "", fmt.Errorf("前のコマンドの返答を待っています: %w", ctx.Err())
	}
	defer func() { s.rcon <- client }()
	if client == nil {
		var err error
		if client, err = rcon.Dial(ctx, server.Address(s.srv.Ports.RCON), s.srv.RCONPassword); err != nil {
			client = nil
			return "", err
		}
	}
	reply, err := client.Exec(ctx, command)
	var invalid *rcon.CommandError
	if err != nil && !errors.As(err, &invalid) {
		client.Close()
		client = nil
	}
	return reply, err
}

func (s *supervisor) closeRCON() {
	client := <-s.rcon // Java は終わっているので、使用中のコマンドもすぐに失敗して戻ってくる
	if client != nil {
		client.Close()
	}
	s.rcon <- nil
}

var (
	seedPattern    = regexp.MustCompile(`Seed: \[(-?\d+)\]`)
	playersPattern = regexp.MustCompile(`There are (\d+) of a max of (\d+) players online:(.*)`)
)

// setUp は、準備ができたサーバーに、ゲームルールと初回コマンドを反映する。
func (s *supervisor) setUp() {
	ctx, cancel := context.WithTimeout(context.Background(), execTimeout)
	defer cancel()
	latest, loadErr := server.Load(s.srv.Name)
	if loadErr != nil {
		s.addWarning("%v", loadErr)
	}
	s.recordSeed(ctx, latest.Seed)
	settings := s.run.Settings.Server
	for _, rule := range slices.Sorted(maps.Keys(settings.GameRules)) {
		if err := s.applyGameRule(ctx, rule, settings.GameRules[rule].String()); err != nil {
			s.addWarning("ゲームルール %s を設定できませんでした: %v", rule, err)
		}
	}
	if loadErr == nil && !latest.InitDone && !s.stopRequested() {
		s.runInitCommands(settings.Init.Commands)
	}
	s.checkRecorder()
	now := time.Now()
	s.update(func() {
		s.run.ReadyAt = &now
		if s.state == StateStarting {
			s.state = StateRunning
		}
	})
	s.saveRun()
}

// checkRecorder は、log4mc が入っているのに記録が始まっていなければ、警告を残す。
func (s *supervisor) checkRecorder() {
	if s.run.Loader != mcversion.Paper || !record.PluginInstalled(s.srv) || record.OverridesConfig(s.run.Settings.Server) {
		return
	}
	status, err := record.ReadStatus(s.srv, s.run.ID)
	switch {
	case err != nil:
		s.addWarning("log4mc の状態を読めません: %v", err)
	case status == nil:
		s.addWarning("log4mc が入っていますが、記録が始まっていません。mcfleet logs %s で確認してください", s.srv.Name)
	case status.State == record.StateFailed:
		s.addWarning("log4mc が記録に失敗しました: %s", status.LastError)
	}
}

func (s *supervisor) recordSeed(ctx context.Context, recorded string) {
	reply, err := s.exec(ctx, "seed")
	match := seedPattern.FindStringSubmatch(reply)
	if err != nil || match == nil {
		s.addWarning("シード値を確かめられませんでした: %s%v", reply, errorOrEmpty(err))
		return
	}
	s.update(func() { s.run.Seed = match[1] })
	if recorded != match[1] {
		s.updateRecord(ctx, func(saved *server.Record) { saved.Seed = match[1] })
	}
}

func errorOrEmpty(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *supervisor) updateRecord(ctx context.Context, change func(*server.Record)) bool {
	_, err := s.srv.Update(ctx, change)
	if err != nil {
		s.addWarning("server.json を書けませんでした: %v", err)
	}
	return err == nil
}

// applyGameRule は、値が違うときだけ設定し、反映されたことを確かめる。
// 同じ値を設定しようとすると、サーバーはエラーを返す。
func (s *supervisor) applyGameRule(ctx context.Context, rule, value string) error {
	current := func() (string, error) {
		reply, err := s.exec(ctx, "gamerule "+rule)
		if err == nil && rcon.Failed(reply) {
			err = errors.New(reply)
		}
		return reply, err
	}
	reply, err := current()
	if err != nil || strings.HasSuffix(reply, " "+value) {
		return err
	}
	answer, err := s.exec(ctx, "gamerule "+rule+" "+value)
	if err != nil {
		return err
	}
	if reply, err = current(); err == nil && !strings.HasSuffix(reply, " "+value) {
		return errors.New(answer)
	}
	return err
}

func (s *supervisor) runInitCommands(commands []string) {
	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	// 途中で落ちても2度は実行しないよう、先に記録する
	if !s.updateRecord(ctx, func(saved *server.Record) { saved.InitDone = true }) {
		return
	}
	for _, command := range commands {
		reply, err := s.exec(ctx, strings.TrimPrefix(command, "/"))
		if err == nil && rcon.Failed(reply) {
			err = errors.New(reply)
		}
		if err != nil {
			s.addWarning("初回コマンド「%s」が失敗しました: %v", command, err)
		}
	}
}

func (s *supervisor) players(ctx context.Context) *Players {
	reply, err := s.exec(ctx, "list")
	match := playersPattern.FindStringSubmatch(reply)
	if err != nil || match == nil {
		return nil
	}
	players := &Players{Names: []string{}}
	players.Online, _ = strconv.Atoi(match[1])
	players.Max, _ = strconv.Atoi(match[2])
	for name := range strings.SplitSeq(match[3], ",") {
		if name = strings.TrimSpace(name); name != "" {
			players.Names = append(players.Names, name)
		}
	}
	return players
}

func (s *supervisor) finished() bool { return s.state == StateFinished }

// stop は RCON で停止を頼み、終わるまで待つ。時間内に終わらなくても、強制終了はしない。
func (s *supervisor) stop() error {
	s.mu.Lock()
	seconds := s.run.Settings.Server.StopTimeoutSec
	s.mu.Unlock()
	if seconds == 0 {
		seconds = 60 // まだ Java を起動していない
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	s.update(func() {
		s.stopping = true
		if s.state != StateFinished {
			s.state = StateStopping
		}
	})
	timeout := func(detail string) error {
		return fmt.Errorf("%d 秒以内に停止しませんでした（%s）。応答がないときは mcfleet kill で強制終了できます", seconds, detail)
	}
	if s.waitFor(ctx, func() bool { return s.finished() || s.run.ReadyAt != nil && s.run.EndedAt == nil }) != nil {
		return timeout("起動が終わっていません")
	}
	_, execErr := s.exec(ctx, "stop") // 返答の前に切断されることもあるので、結果は終了したかどうかで判断する
	if s.waitFor(ctx, s.finished) != nil {
		if execErr != nil {
			return timeout(execErr.Error())
		}
		return timeout("停止の処理中です")
	}
	return nil
}

func (s *supervisor) stopUntilFinished() {
	for {
		err := s.stop()
		if err == nil {
			return
		}
		s.logger.Printf("停止できません。やり直します: %v", err)
	}
}

func (s *supervisor) kill() error {
	s.update(func() { s.stopping, s.killed = true, true })
	s.mu.Lock()
	process := s.run.Process
	s.mu.Unlock()
	if process != nil {
		if err := process.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.waitFor(ctx, s.finished)
}

// holdSave は、ワールドをディスクに書き出してから、自動保存を止める。
func (s *supervisor) holdSave() error {
	s.mu.Lock()
	state, busy := s.state, s.holding
	if state == StateRunning && !busy {
		s.holding = true
	}
	s.mu.Unlock()
	if state != StateRunning {
		return fmt.Errorf("サーバーが動いていません（%s）", state)
	}
	if busy {
		return errors.New("ほかの処理が自動保存を止めています")
	}
	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	_, err := s.exec(ctx, "save-off")
	if err == nil {
		var reply string
		if reply, err = s.exec(ctx, "save-all flush"); err == nil && !strings.Contains(reply, "Saved the game") {
			err = fmt.Errorf("ワールドを保存できません: %s", reply)
		}
	}
	if err != nil {
		return errors.Join(err, s.releaseSave())
	}
	return nil
}

// releaseSave は自動保存を再開する。サーバーが動いている限り、成功するまでやり直す。
func (s *supervisor) releaseSave() error {
	defer s.update(func() { s.holding = false })
	for {
		s.mu.Lock()
		ended := s.run.EndedAt != nil || s.stopping
		s.mu.Unlock()
		if ended {
			// 停止するときは、save-off でも全体が保存される
			return errors.New("バックアップの途中でサーバーが停止しました")
		}
		ctx, cancel := context.WithTimeout(context.Background(), execTimeout)
		reply, err := s.exec(ctx, "save-on")
		cancel()
		if err == nil && !rcon.Failed(reply) {
			return nil
		}
		s.logger.Printf("自動保存を再開できません。やり直します: %s%v", reply, errorOrEmpty(err))
		time.Sleep(time.Second)
	}
}

func (s *supervisor) listen() error {
	path := sys.SocketPath(s.srv.ID)
	if err := os.MkdirAll(sys.RuntimeDir(), 0o700); err != nil {
		return err
	}
	// 監視プロセスのロックを持っているので、残っているソケットは前回の残骸
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("ソケット %s を作れません: %w", path, err)
	}
	s.listener = listener
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.update(func() { s.conns[conn] = true })
			s.requests.Go(func() {
				s.serve(conn)
				conn.Close()
				s.update(func() { delete(s.conns, conn) })
			})
		}
	}()
	return nil
}

// close は、処理中の返答を送り終えてからソケットを閉じる。
func (s *supervisor) close() {
	s.listener.Close()
	s.mu.Lock()
	for conn := range s.conns {
		conn.SetReadDeadline(time.Now()) // 次の要求を待っている接続を終わらせる
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.requests.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func (s *supervisor) serve(conn net.Conn) {
	decoder := json.NewDecoder(conn)
	encoder := json.NewEncoder(conn)
	held := false
	for {
		var req request
		if err := decoder.Decode(&req); err != nil {
			break
		}
		var res response
		var err error
		switch req.Op {
		case opStatus:
			res.Status = s.status(req.Players)
		case opWaitReady:
			err = s.waitReady()
		case opExec:
			res.Reply, err = s.execRequest(req.Command)
		case opStop:
			err = s.stop()
		case opKill:
			err = s.kill()
		case opHoldSave:
			err = s.holdSave()
			held = err == nil
		case opRelease:
			if held {
				held = false
				err = s.releaseSave()
			}
		default:
			err = fmt.Errorf("未知の要求です: %s", req.Op)
		}
		res.Error = errorOrEmpty(err)
		if encoder.Encode(res) != nil {
			break
		}
	}
	if held { // CLI が落ちても、自動保存は必ず元に戻す
		s.logger.Print("バックアップの途中で接続が切れたので、自動保存を再開します")
		if err := s.releaseSave(); err != nil {
			s.logger.Print(err)
		}
	}
}

func (s *supervisor) status(withPlayers bool) *Status {
	s.mu.Lock()
	status := &Status{State: s.state, RunID: s.run.ID, Process: s.run.Process}
	s.mu.Unlock()
	if withPlayers && status.State == StateRunning {
		// サーバーが重いときに一覧まで止まらないよう、返答は別に待つ
		result := make(chan *Players, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), execTimeout)
			defer cancel()
			result <- s.players(ctx)
		}()
		select {
		case status.Players = <-result:
		case <-time.After(2 * time.Second):
		}
	}
	return status
}

func (s *supervisor) waitReady() error {
	err := s.waitFor(context.Background(), func() bool { return s.finished() || s.state == StateRunning || s.stopping })
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.state == StateRunning:
		return nil
	case s.failure != nil:
		return s.failure
	case s.state == StateFinished:
		return errors.New("準備が終わる前に終了しました。" + DescribeEnd(s.run))
	}
	return errors.New("準備が終わる前に、停止を頼まれました")
}

// DescribeEnd は、起動回の終わり方を説明する。
func DescribeEnd(run server.Run) string {
	var text strings.Builder
	switch {
	case run.Signal != "":
		fmt.Fprintf(&text, "シグナル: %s", run.Signal)
	case run.ExitCode != nil:
		fmt.Fprintf(&text, "終了コード: %d", *run.ExitCode)
	default:
		text.WriteString("終了コード: 不明")
	}
	if run.Note != "" {
		text.WriteString("（" + run.Note + "）")
	}
	if len(run.LastLines) > 0 {
		text.WriteString("\n最後のログ:\n  " + strings.Join(run.LastLines, "\n  "))
	}
	return text.String()
}

func (s *supervisor) execRequest(command string) (string, error) {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	if state != StateRunning {
		return "", fmt.Errorf("サーバーがコマンドを受け付けられる状態ではありません（%s）", state)
	}
	command = strings.TrimPrefix(strings.TrimSpace(command), "/")
	if command == "stop" || command == "minecraft:stop" {
		return "Stopping the server", s.stop()
	}
	ctx, cancel := context.WithTimeout(context.Background(), execTimeout)
	defer cancel()
	return s.exec(ctx, command)
}
