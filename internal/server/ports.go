package server

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"

	"github.com/pithos-day/mcfleet/internal/config"
)

// Host は待ち受けるアドレス。外部には公開しない。
const Host = "127.0.0.1"

type Ports struct {
	Game int `json:"game"`
	RCON int `json:"rcon"`
}

func Address(port int) string { return net.JoinHostPort(Host, strconv.Itoa(port)) }

// PortFree は、実際に待ち受けできるかを確かめる。
func PortFree(port int) bool {
	listener, err := net.Listen("tcp", Address(port))
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

// registeredPorts は、登録済みのポートと、その持ち主の対応を返す。止まっているサーバーの分も含む。
func registeredPorts() (map[int]string, error) {
	servers, err := LoadAll()
	if err != nil {
		return nil, err
	}
	owners := map[int]string{}
	for _, server := range servers {
		owners[server.Ports.Game] = fmt.Sprintf(`サーバー "%s"`, server.Name)
		owners[server.Ports.RCON] = fmt.Sprintf(`サーバー "%s" の RCON`, server.Name)
	}
	return owners, nil
}

// checkPort は、利用者が指定したポートを使えるかを確かめる。
func checkPort(port int, registered map[int]string) error {
	if owner, ok := registered[port]; ok {
		return fmt.Errorf("ポート %d は、%s が使っています", port, owner)
	}
	if !PortFree(port) {
		return fmt.Errorf("ポート %d は、ほかのプロセスが使っています", port)
	}
	return nil
}

// allocatePorts は、空いているポートを2つ選ぶ。game が 0 でなければ、ゲームのポートにはその番号を使う。
// 設定の範囲と除外は、自動で選ぶポートだけに効く。
// 呼び出し側は、結果を server.json に書き終わるまで registry のロックを持ち続けること。
func allocatePorts(cfg config.Config, game int) (Ports, error) {
	registered, err := registeredPorts()
	if err != nil {
		return Ports{}, err
	}
	var chosen []int
	if game != 0 {
		if err := checkPort(game, registered); err != nil {
			return Ports{}, err
		}
		chosen = append(chosen, game)
	}
	excluded := slices.Concat(config.ReservedPorts, cfg.Ports.Exclude, chosen)
	for port := cfg.Ports.Min; port <= cfg.Ports.Max && len(chosen) < 2; port++ {
		if registered[port] == "" && !slices.Contains(excluded, port) && PortFree(port) {
			chosen = append(chosen, port)
		}
	}
	if len(chosen) < 2 {
		return Ports{}, fmt.Errorf("空いているポートが足りません（範囲 %d〜%d）。config.toml の [ports] で範囲を広げてください",
			cfg.Ports.Min, cfg.Ports.Max)
	}
	return Ports{Game: chosen[0], RCON: chosen[1]}, nil
}

// SetGamePort は、ゲームのポートを変える。server.properties には、次の起動のときに書かれる。
// 呼び出し側は、サーバーが止まっていることを確かめておくこと。
func (s Server) SetGamePort(ctx context.Context, port int) error {
	return WithRegistry(ctx, func() error {
		registered, err := registeredPorts()
		if err != nil {
			return err
		}
		if err := checkPort(port, registered); err != nil {
			return err
		}
		_, err = s.Update(ctx, func(record *Record) { record.Ports.Game = port })
		return err
	})
}
