package supervisor

import (
	"regexp"

	"github.com/pithos-day/mcfleet/internal/preset"
)

const (
	hiddenIP   = "（IP）"
	hiddenText = "（記録していません）"
)

var (
	// 「/127.0.0.1:42872」や「/[::1]:42872」のような、接続元の表記。
	peerPattern = regexp.MustCompile(`/(?:\d{1,3}(?:\.\d{1,3}){3}|\[[0-9A-Fa-f:.%]+\])(?::\d+)?`)
	// 「Banned IP 203.0.113.5」のような、単独の IPv4 アドレス。自分自身を指すものは残す。
	ipPattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// チャット、/say、/me。発言した人の名前までを残す。
	chatPattern = regexp.MustCompile(`(` + prefix + `(?:\[Not Secure\] (?:<[^>]*>|\[[^\]]*\]|\* \S+)|<[^>]*>|\* \S+) ).*`)
	// Paper は、プレイヤーが打ったコマンドを全部ログに出す。/login のようなパスワードが入りうるので、引数を伏せる。
	commandPattern = regexp.MustCompile(`(` + prefix + `\S+ issued server command: /\S+ ).*`)
)

// masker は、コンソールの行から、記録しないと決めた部分を伏せる関数を返す。
func masker(log preset.Log) func(string) string {
	return func(line string) string {
		line = commandPattern.ReplaceAllString(line, "${1}"+hiddenText)
		if !log.Events["chat"] {
			line = chatPattern.ReplaceAllString(line, "${1}"+hiddenText)
		}
		if !log.Privacy.IP {
			line = peerPattern.ReplaceAllLiteralString(line, "/"+hiddenIP)
			line = ipPattern.ReplaceAllStringFunc(line, func(ip string) string {
				if ip == "127.0.0.1" || ip == "0.0.0.0" {
					return ip
				}
				return hiddenIP
			})
		}
		return line
	}
}
