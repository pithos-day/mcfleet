package server

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Spec は作るサーバーの指定。Settings の版は、実際の版に固定済みであること。
type Spec struct {
	Name string
	// Port はゲームのポート。0 なら自動で選ぶ。
	Port        int
	Tags        []string
	Preset      string
	LogOverride string
	Overrides   []string
	Settings    Settings
}

func randomSeed() string {
	var buf [8]byte
	rand.Read(buf[:])
	return strconv.FormatInt(int64(binary.BigEndian.Uint64(buf[:])), 10)
}

// Install は、一時フォルダで中身を作り、ポートを割り当ててから、正規の名前に置き換える。
// 途中で失敗したら、作りかけのフォルダを消す。
// record の ID、作成日時、ポート、パスワードは、ここで新しく割り当てる。
// record.Ports.Game が 0 でなければ、ゲームのポートにはその番号を使う。
func Install(
	ctx context.Context, name string, cfg config.Config, record Record, settings Settings,
	prepare func(data string) error,
) (Server, error) {
	server := Server{Name: name}
	if err := CheckName(name); err != nil {
		return server, err
	}
	if err := CheckUnused(name); err != nil {
		return server, err
	}
	port := record.Ports.Game
	if port != 0 { // ワールドの複製などの時間のかかる処理より先に確かめる
		registered, err := registeredPorts()
		if err != nil {
			return server, err
		}
		if err := checkPort(port, registered); err != nil {
			return server, err
		}
	}
	record.Schema = 1
	record.ID = sys.RandomHex(6)
	record.CreatedAt = time.Now()
	record.RCONPassword = sys.RandomHex(24)
	if record.Tags == nil {
		record.Tags = []string{}
	}

	root := sys.TempSibling(server.Dir())
	defer os.RemoveAll(root) // 置き換えに成功した後は、もう存在しない
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		return server, err
	}
	if err := prepare(data); err != nil {
		return server, err
	}
	if err := writeSettings(root, settings); err != nil {
		return server, err
	}
	err := WithRegistry(ctx, func() error {
		if err := CheckUnused(name); err != nil {
			return err
		}
		var err error
		if record.Ports, err = allocatePorts(cfg, port); err != nil {
			return err
		}
		if err := writeRecord(root, record); err != nil {
			return err
		}
		if err := WriteProperties(record, settings, data, nil); err != nil {
			return err
		}
		return os.Rename(root, server.Dir())
	})
	server.Record = record
	return server, err
}

func Create(ctx context.Context, spec Spec, cfg config.Config) (Server, error) {
	world := spec.Settings.Server.World
	record := Record{
		Tags: spec.Tags, Ports: Ports{Game: spec.Port}, Seed: world.Seed,
		PlayersPending: !spec.Settings.Server.Players.Empty(),
		Preset:         spec.Preset, LogOverride: spec.LogOverride, Overrides: spec.Overrides,
	}
	if world.Seed == "" && world.From == "" {
		record.Seed = randomSeed()
	}
	return Install(ctx, spec.Name, cfg, record, spec.Settings, func(data string) error {
		if err := InstallFiles(ctx, data, spec.Settings.Server); err != nil {
			return err
		}
		if world.From == "" {
			return nil
		}
		return importWorld(ctx, sys.ExpandHome(world.From), filepath.Join(data, worldName))
	})
}
