package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/pithos-day/mcfleet/internal/sys"
)

// CLI と監視プロセスは、Unix ソケットの上で、1行に1つの JSON をやり取りする。

const (
	opStatus    = "status"
	opWaitReady = "wait-ready"
	opExec      = "exec"
	opStop      = "stop"
	opKill      = "kill"
	opHoldSave  = "hold-save"
	opRelease   = "release"
)

type request struct {
	Op      string `json:"op"`
	Command string `json:"command,omitempty"`
	// Players は、status でプレイヤーの人数も調べるかどうか。
	Players bool `json:"players,omitempty"`
}

type response struct {
	Error  string  `json:"error,omitempty"`
	Reply  string  `json:"reply,omitempty"`
	Status *Status `json:"status,omitempty"`
}

type State string

const (
	StateStarting   State = "starting"
	StateRunning    State = "running"
	StateStopping   State = "stopping"
	StateRestarting State = "restarting" // 自動再起動までの待ち時間
	StateFinished   State = "finished"   // 監視プロセスも、まもなく終わる
)

type Status struct {
	State   State          `json:"state"`
	RunID   string         `json:"runId"`
	Process *sys.ProcessID `json:"process,omitempty"`
	Players *Players       `json:"players,omitempty"`
}

type Players struct {
	Online int      `json:"online"`
	Max    int      `json:"max"`
	Names  []string `json:"names"`
}

// ErrUnreachable は、監視プロセスにつながらないことを示す。
var ErrUnreachable = errors.New("監視プロセスに接続できません")

// Conn は監視プロセスへの接続。
type Conn struct {
	conn    net.Conn
	decoder *json.Decoder
}

func Connect(socket string) (*Conn, error) {
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return &Conn{conn, json.NewDecoder(conn)}, nil
}

func (c *Conn) Close() error { return c.conn.Close() }

func (c *Conn) call(ctx context.Context, req request) (response, error) {
	stop := context.AfterFunc(ctx, func() { c.conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	var res response
	err := json.NewEncoder(c.conn).Encode(req)
	if err == nil {
		err = c.decoder.Decode(&res)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return res, fmt.Errorf("監視プロセスとの通信に失敗しました: %w", err)
	}
	if res.Error != "" {
		return res, errors.New(res.Error)
	}
	return res, nil
}

func (c *Conn) Status(ctx context.Context, players bool) (Status, error) {
	res, err := c.call(ctx, request{Op: opStatus, Players: players})
	if err == nil && res.Status == nil {
		err = errors.New("監視プロセスの返答に状態がありません")
	}
	if err != nil {
		return Status{}, err
	}
	return *res.Status, nil
}

func (c *Conn) WaitReady(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: opWaitReady})
	return err
}

func (c *Conn) Exec(ctx context.Context, command string) (string, error) {
	res, err := c.call(ctx, request{Op: opExec, Command: command})
	return res.Reply, err
}

// Stop は、サーバーが終わるまで待つ。
func (c *Conn) Stop(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: opStop})
	return err
}

func (c *Conn) Kill(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: opKill})
	return err
}

// HoldSave は、ワールドをディスクに書き出し、自動保存を止める。
// ReleaseSave を呼ぶか、接続が切れる（CLI が落ちた場合も含む）と、監視プロセスが自動保存を再開する。
func (c *Conn) HoldSave(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: opHoldSave})
	return err
}

func (c *Conn) ReleaseSave(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: opRelease})
	return err
}
