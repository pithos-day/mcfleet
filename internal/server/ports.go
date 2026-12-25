package server

import (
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

// allocatePorts は、空いているポートを2つ選ぶ。
// 呼び出し側は、結果を server.json に書き終わるまで registry のロックを持ち続けること。
func allocatePorts(cfg config.Config, registered []int) (Ports, error) {
	taken := slices.Concat(config.ReservedPorts, cfg.Ports.Exclude, registered)
	var free []int
	for port := cfg.Ports.Min; port <= cfg.Ports.Max && len(free) < 2; port++ {
		if !slices.Contains(taken, port) && PortFree(port) {
			free = append(free, port)
		}
	}
	if len(free) < 2 {
		return Ports{}, fmt.Errorf("空いているポートが足りません（範囲 %d〜%d）。config.toml の [ports] で範囲を広げてください",
			cfg.Ports.Min, cfg.Ports.Max)
	}
	return Ports{Game: free[0], RCON: free[1]}, nil
}
