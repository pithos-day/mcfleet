// Package server は、サーバー1台分のファイル（設定、ポート、ワールド、起動回の記録）を扱う。
package server

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"time"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
)

const worldName = "world"

// Record は server.json の中身。サーバーの名前はフォルダ名が正なので、ここには書かない。
type Record struct {
	Schema       int       `json:"schema"`
	ID           string    `json:"id"`
	CreatedAt    time.Time `json:"createdAt"`
	Tags         []string  `json:"tags"`
	Ports        Ports     `json:"ports"`
	RCONPassword string    `json:"rconPassword"`
	// Seed は実際に使われるシード値。既存のワールドから作ったときは、初回起動まで空。
	Seed string `json:"seed"`
	// InitDone は、初回コマンドを実行済みかどうか。
	InitDone bool `json:"initDone"`
	// PlayersPending は、プリセットのプレイヤーを、次の起動の前に登録する必要があるかどうか。
	PlayersPending bool `json:"playersPending,omitempty"`

	Preset string `json:"preset"`
	// LogOverride は作成時に --log で指定した名前。空なら、プリセットの log_preset に従う。
	LogOverride string `json:"logOverride,omitempty"`
	// Overrides は作成時に --set などで指定した「キー=値」。preset apply のときも優先する。
	Overrides []string `json:"overrides,omitempty"`
}

// Settings は preset.json の中身。作成時に解決した設定の写し。
type Settings struct {
	LogPreset string        `json:"logPreset"`
	Server    preset.Server `json:"server"`
	Log       preset.Log    `json:"log"`
}

// Target は、この設定で動かすサーバー本体を返す。
func (s Settings) Target() mcversion.Target {
	return mcversion.Target{Loader: s.Server.Loader, Version: s.Server.Version, Build: s.Server.Build}
}

type Server struct {
	Record
	Name string
	dir  string // 削除したサーバーの記録の場所。今あるサーバーでは空
}

func Dir(name string) string            { return filepath.Join(sys.ServersDir(), name) }
func (s Server) Dir() string            { return cmp.Or(s.dir, Dir(s.Name)) }
func (s Server) DataDir() string        { return filepath.Join(s.Dir(), "data") }
func (s Server) WorldDir() string       { return filepath.Join(s.DataDir(), worldName) }
func (s Server) RunsDir() string        { return filepath.Join(s.Dir(), "runs") }
func (s Server) SupervisorLog() string  { return filepath.Join(s.Dir(), "supervisor.log") }
func (s Server) lockName() string       { return "server-" + s.ID }
func (s Server) supervisorLock() string { return "supervisor-" + s.ID }

var serverName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func CheckName(name string) error {
	if !serverName.MatchString(name) {
		return fmt.Errorf(`サーバー名 "%s" は使えません。英数字で始まる、英数字と - _ だけの64文字以内で指定してください`, name)
	}
	return nil
}

func Load(name string) (Server, error) {
	server := Server{Name: name}
	if serverName.MatchString(name) && sys.Exists(server.Dir()) {
		if err := sys.ReadJSON(filepath.Join(server.Dir(), "server.json"), &server.Record); err != nil {
			return server, fmt.Errorf(`サーバー "%s" を読めません: %w`, name, err)
		}
		return server, nil
	}
	return server, fmt.Errorf(`サーバー "%s" はありません`, name)
}

func Names() ([]string, error) { return sys.ListDirs(sys.ServersDir()) }

func LoadAll() ([]Server, error) {
	names, err := Names()
	if err != nil {
		return nil, err
	}
	var servers []Server
	for _, name := range names {
		server, err := Load(name)
		if err != nil {
			return nil, err
		}
		servers = append(servers, server)
	}
	return servers, nil
}

func (s Server) Settings() (Settings, error) {
	var settings Settings
	err := sys.ReadJSON(filepath.Join(s.Dir(), "preset.json"), &settings)
	return settings, err
}

func writeSettings(dir string, settings Settings) error {
	return sys.WriteJSON(filepath.Join(dir, "preset.json"), settings, 0o644)
}

func (s Server) SaveSettings(settings Settings) error { return writeSettings(s.Dir(), settings) }

func writeRecord(dir string, record Record) error {
	return sys.WriteJSON(filepath.Join(dir, "server.json"), record, 0o600)
}

// Update は server.json を読み直してから書き換える。CLI と監視プロセスの両方が書くため。
func (s Server) Update(ctx context.Context, change func(*Record)) (Server, error) {
	err := sys.WithLock(ctx, "record-"+s.ID, func() error {
		latest, err := Load(s.Name)
		if err != nil {
			return err
		}
		change(&latest.Record)
		s = latest
		return writeRecord(s.Dir(), s.Record)
	})
	return s, err
}

// Lock は、同じサーバーへの操作（起動、停止、復元など）が重ならないようにする。
func (s Server) Lock(ctx context.Context, onWait func()) (*sys.Lock, error) {
	return sys.WaitLock(ctx, s.lockName(), onWait)
}

// LockSupervisor は、監視プロセスが動いている間ずっと持つロック。1台に2つ付くのを防ぐ。
func (s Server) LockSupervisor(ctx context.Context) (*sys.Lock, error) {
	return sys.WaitLock(ctx, s.supervisorLock(), nil)
}

// SupervisorRunning は、監視プロセスが動いているかを返す。
func (s Server) SupervisorRunning() (bool, error) {
	return sys.IsLocked(s.supervisorLock())
}

// WithRegistry は、名前とポートの登録を変える処理を1つずつ行う。
func WithRegistry(ctx context.Context, action func() error) error {
	return sys.WithLock(ctx, "registry", action)
}

// CheckUnused は、同じ名前のサーバーがまだないことを確かめる。
func CheckUnused(name string) error {
	if sys.Exists(Dir(name)) {
		return fmt.Errorf(`サーバー "%s" は既にあります`, name)
	}
	return nil
}
