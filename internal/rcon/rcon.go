// Package rcon は、Minecraft の RCON クライアント。
//
// サーバーは1回の読み取りに1パケットだけが入っている前提で動くので、
// 必ず返答を読み終えてから、次のパケットを送る。
package rcon

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	typeCommand = 2
	typeAuth    = 3
	// typeEnd はサーバーが知らない type。"Unknown request" の返答を、分割された返答の終わりの目印にする。
	typeEnd = 100

	headerSize = 12 // 長さ、ID、type
	// maxCommand は1パケット 1460 バイトから、ヘッダーと末尾の2バイトを除いた値。
	maxCommand = 1460 - headerSize - 2
	// fragmentLength は返答を分割する単位。バイト数ではなく、UTF-16 での文字数。
	fragmentLength = 4096
	maxPacket      = fragmentLength*3 + 10
)

var ErrAuth = errors.New("RCON の認証に失敗しました")

type packet struct {
	id   int32
	body string
}

// Client は1本の接続。同時に複数の goroutine から使ってはいけない。
type Client struct {
	conn   net.Conn
	reader *bufio.Reader
	lastID int32
}

func Dial(ctx context.Context, address, password string) (*Client, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("RCON に接続できません: %w", err)
	}
	client := &Client{conn: conn, reader: bufio.NewReader(conn)}
	stop := client.watch(ctx)
	defer stop()
	id, err := client.send(typeAuth, password)
	if err == nil {
		var reply packet
		if reply, err = client.receive(); err == nil && reply.id != id {
			err = ErrAuth
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return client, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// watch は、ctx が終わったら読み書きを中断させる。
func (c *Client) watch(ctx context.Context) func() bool {
	return context.AfterFunc(ctx, func() { c.conn.SetDeadline(time.Unix(1, 0)) })
}

func (c *Client) send(kind int32, body string) (int32, error) {
	c.lastID = c.lastID%0x7fffffff + 1
	data := make([]byte, 0, headerSize+len(body)+2)
	data = binary.LittleEndian.AppendUint32(data, uint32(len(body)+10))
	data = binary.LittleEndian.AppendUint32(data, uint32(c.lastID))
	data = binary.LittleEndian.AppendUint32(data, uint32(kind))
	data = append(append(data, body...), 0, 0)
	_, err := c.conn.Write(data)
	return c.lastID, err
}

func (c *Client) receive() (packet, error) {
	var header [4]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return packet{}, err
	}
	length := binary.LittleEndian.Uint32(header[:])
	if length < 10 || length > maxPacket {
		return packet{}, fmt.Errorf("RCON の返答の長さが正しくありません（%d バイト）", length)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(c.reader, data); err != nil {
		return packet{}, err
	}
	return packet{int32(binary.LittleEndian.Uint32(data)), string(data[8 : length-2])}, nil
}

func utf16Length(text string) int {
	length := 0
	for _, r := range text {
		length++
		if r > 0xffff {
			length++
		}
	}
	return length
}

// Exec はコマンドを送り、返答を最後まで読む。
// エラーを返した後は、返答がどこまで届いたか分からないので、この接続を使い続けてはいけない。
func (c *Client) Exec(ctx context.Context, command string) (string, error) {
	if len(command) > maxCommand {
		return "", &CommandError{fmt.Sprintf("コマンドが長すぎます（%d バイト。上限は %d バイト）", len(command), maxCommand)}
	}
	stop := c.watch(ctx)
	defer stop()
	reply, err := c.exec(command)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("RCON の通信に失敗しました: %w", err)
	}
	return reply, nil
}

// CommandError は、送る前に見つかった誤り。接続はそのまま使える。
type CommandError struct{ message string }

func (e *CommandError) Error() string { return e.message }

func (c *Client) exec(command string) (string, error) {
	id, err := c.send(typeCommand, command)
	if err != nil {
		return "", err
	}
	var reply strings.Builder
	var endID int32
	for {
		part, err := c.receive()
		if err != nil {
			return "", err
		}
		switch {
		case endID != 0 && part.id == endID:
			return reply.String(), nil
		case part.id == -1:
			return "", ErrAuth
		case part.id != id:
			return "", fmt.Errorf("RCON の返答の ID が違います（期待 %d、実際 %d）", id, part.id)
		}
		reply.WriteString(part.body)
		if endID != 0 {
			continue
		}
		if utf16Length(part.body) < fragmentLength {
			return reply.String(), nil
		}
		// 続きがあるかどうか分からないので、目印を1つだけ送る
		if endID, err = c.send(typeEnd, ""); err != nil {
			return "", err
		}
	}
}

var colorPattern = regexp.MustCompile(`§[0-9A-FK-ORXa-fk-orx]`)

// StripColors は、Paper やプラグインの返答に付く、色と書体の指定（§a など）を取り除く。
func StripColors(reply string) string { return colorPattern.ReplaceAllLiteralString(reply, "") }

// failures は、失敗したときの返答の始まり。成功と失敗は、本文でしか見分けられない。
// 途中に含まれるかどうかで見ると、data get などが返す文字列（看板の文など）と取り違える。
var failures = []string{
	"No entity was found",
	"No player was found",
	"That player does not exist",
	"That position is ", // 読み込まれていない、ワールドの外
	"Could not set the block",
	"No blocks were ",
	"Unable to ",
	"An unexpected error occurred while trying to execute that command",
	"Error executing: ",
	"Unknown or incomplete command",
	"Incorrect argument for command",
	"記録できません: ", // log4mc の mark と activity
}

// Failed は、返答がコマンドの失敗を示しているかを返す。
// すべての失敗を見分けられるわけではない。「Nothing changed.」のように、既に望んだ状態だった場合は失敗とみなさない。
func Failed(reply string) bool {
	reply = StripColors(reply)
	return strings.HasSuffix(reply, "<--[HERE]") ||
		slices.ContainsFunc(failures, func(text string) bool { return strings.HasPrefix(reply, text) })
}
