package rcon

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/testutil"
)

// serve は、1回の読み取りに1パケットだけが入っている前提の、本物と同じ癖を持つサーバー。
func serve(t *testing.T, replies map[string]string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handle(conn, replies)
		}
	}()
	return listener.Addr().String()
}

func handle(conn net.Conn, replies map[string]string) {
	defer conn.Close()
	buffer := make([]byte, 1460)
	for {
		n, err := conn.Read(buffer)
		if err != nil || int(binary.LittleEndian.Uint32(buffer)) != n-4 {
			return
		}
		id := int32(binary.LittleEndian.Uint32(buffer[4:]))
		body := string(buffer[12 : n-2])
		switch binary.LittleEndian.Uint32(buffer[8:]) {
		case typeAuth:
			if body != "secret" {
				id = -1
			}
			testutil.SendSplit(conn, id, "")
		case typeCommand:
			switch body {
			case "close":
				return
			case "hang":
				continue
			}
			testutil.SendSplit(conn, id, replies[body])
		default:
			testutil.SendSplit(conn, id, "Unknown request 64")
		}
	}
}

func dial(t *testing.T, address string) *Client {
	t.Helper()
	client, err := Dial(t.Context(), address, "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestExec(t *testing.T) {
	replies := map[string]string{
		"empty":     "",
		"short":     "Seed: [1]",
		"4095":      strings.Repeat("a", 4095),
		"4096":      strings.Repeat("a", 4096),
		"4097":      strings.Repeat("a", 4097),
		"8192":      strings.Repeat("a", 8192),
		"日本語":       strings.Repeat("あ", 4096),
		"日本語の分割":    strings.Repeat("石", 10000),
		"絵文字":       strings.Repeat("😀", 3000),
		"目印と同じ文を含む": "Unknown request 64" + strings.Repeat("b", 5000),
	}
	client := dial(t, serve(t, replies))
	// 同じ接続で2周し、前の返答の残りが次に混ざらないことも確かめる
	for range 2 {
		for command, want := range replies {
			got, err := client.Exec(t.Context(), command)
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			if got != want {
				t.Errorf("%s: 返答が違う（%d バイト、期待は %d バイト）", command, len(got), len(want))
			}
		}
	}
}

func TestAuthFailure(t *testing.T) {
	if _, err := Dial(t.Context(), serve(t, nil), "wrong"); !errors.Is(err, ErrAuth) {
		t.Errorf("認証の失敗が %v になった", err)
	}
}

func TestDisconnect(t *testing.T) {
	client := dial(t, serve(t, nil))
	if _, err := client.Exec(t.Context(), "close"); err == nil {
		t.Error("切断されたのに成功した")
	}
}

func TestTimeout(t *testing.T) {
	client := dial(t, serve(t, nil))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := client.Exec(ctx, "hang"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("時間切れが %v になった", err)
	}
}

func TestCommandLength(t *testing.T) {
	client := dial(t, serve(t, nil))
	if _, err := client.Exec(t.Context(), strings.Repeat("a", maxCommand)); err != nil {
		t.Errorf("上限ちょうどのコマンドを送れない: %v", err)
	}
	var tooLong *CommandError
	if _, err := client.Exec(t.Context(), strings.Repeat("a", maxCommand+1)); !errors.As(err, &tooLong) {
		t.Errorf("上限を超えたコマンドのエラー = %v", err)
	}
}

func TestFailed(t *testing.T) {
	for reply, want := range map[string]bool{
		"That position is not loaded": true,
		"No entity was found":         true,
		"Incorrect argument for commandgamerule keepInventory<--[HERE]": true,
		"記録できません: 参加していないプレイヤーです: Kai":                                  true,
		"記録しました":                                                         false,
		"Changed the block at 0, 200, 0":                                 false,
		"Game rule pvp is currently set to true":                         false,
		"0, 64, 0 has the following block data: \"No entity was found\"": false,
		"": false,
	} {
		if got := Failed(reply); got != want {
			t.Errorf("Failed(%q) = %v", reply, got)
		}
	}
}
