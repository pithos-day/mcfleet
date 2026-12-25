package server

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// opEntry は ops.json の1件。
type opEntry struct {
	Name                string `json:"name"`
	UUID                string `json:"uuid"`
	Level               *int   `json:"level"` // ないときは最高の権限になる
	BypassesPlayerLimit bool   `json:"bypassesPlayerLimit"`
}

const maxOpLevel = 4

func readList(path string, list any) error {
	err := sys.ReadJSON(path, list)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ReadPlayers は、サーバーの作業フォルダにある whitelist.json と ops.json を読む。
func ReadPlayers(data string) (preset.Players, error) {
	var players preset.Players
	if err := readList(filepath.Join(data, "whitelist.json"), &players.Whitelist); err != nil {
		return players, err
	}
	var ops []opEntry
	if err := readList(filepath.Join(data, "ops.json"), &ops); err != nil {
		return players, err
	}
	for _, op := range ops {
		level := maxOpLevel
		if op.Level != nil {
			level = *op.Level
		}
		players.Ops = append(players.Ops, preset.Operator{
			Name: op.Name, UUID: op.UUID, Level: level, BypassesPlayerLimit: op.BypassesPlayerLimit,
		})
	}
	return players, nil
}

// appendMissing は、base にいない人だけを extra から足す。
func appendMissing[T any](base, extra []T, uuid func(T) string) []T {
	seen := map[string]bool{}
	for _, entry := range base {
		seen[strings.ToLower(uuid(entry))] = true
	}
	for _, entry := range extra {
		if id := strings.ToLower(uuid(entry)); !seen[id] {
			seen[id] = true
			base = append(base, entry)
		}
	}
	return base
}

func mergePlayers(base, extra preset.Players) preset.Players {
	return preset.Players{
		Whitelist: appendMissing(base.Whitelist, extra.Whitelist, func(p preset.Player) string { return p.UUID }),
		Ops:       appendMissing(base.Ops, extra.Ops, func(o preset.Operator) string { return o.UUID }),
	}
}

// Players は、今登録されているプレイヤーを返す。まだファイルに書いていない、プリセットの人も含む。
func (s Server) Players(settings preset.Server) (preset.Players, error) {
	players, err := ReadPlayers(s.DataDir())
	if err == nil && s.PlayersPending {
		players = mergePlayers(players, settings.Players)
	}
	return players, err
}

// RegisterPlayers は、まだ登録されていない人を足す。既に登録されている人の権限は変えない。
// サーバーは起動するときにしかファイルを読まないので、止まっている間に呼ぶこと。
func (s Server) RegisterPlayers(players preset.Players) error {
	current, err := ReadPlayers(s.DataDir())
	if err != nil {
		return err
	}
	merged := mergePlayers(current, players)
	if len(merged.Whitelist) > len(current.Whitelist) {
		if err := sys.WriteJSON(filepath.Join(s.DataDir(), "whitelist.json"), merged.Whitelist, 0o644); err != nil {
			return err
		}
	}
	if len(merged.Ops) == len(current.Ops) {
		return nil
	}
	ops := make([]opEntry, len(merged.Ops))
	for i, op := range merged.Ops {
		ops[i] = opEntry{op.Name, op.UUID, &op.Level, op.BypassesPlayerLimit}
	}
	return sys.WriteJSON(filepath.Join(s.DataDir(), "ops.json"), ops, 0o644)
}

// NobodyCanJoin は、ホワイトリストが有効なのに、参加できる人が1人もいない状態かを返す。
// 既定値は版によって違うので、サーバーが起動時に書いた server.properties を見る。
func (s Server) NobodyCanJoin() (bool, error) {
	properties, err := ReadProperties(filepath.Join(s.DataDir(), "server.properties"))
	if err != nil || properties["white-list"] != "true" {
		return false, err
	}
	players, err := ReadPlayers(s.DataDir())
	return players.Empty(), err // op は、ホワイトリストにいなくても参加できる
}
