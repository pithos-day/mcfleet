// Package cli はコマンドラインの解釈と表示を受け持つ。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/supervisor"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// command は1つのコマンド。
type command struct {
	name    string // "backup create" のように、空白で区切った名前
	usage   string // 名前の後に続く引数
	summary string
	// setup はオプションを登録し、実行する関数を返す。
	setup func(flags *flag.FlagSet) runFunc
}

// runFunc の args は、オプションを除いた引数。
type runFunc func(ctx context.Context, args []string) error

// errFailed は、個々の失敗を表示し終えたので、終了コードだけを 1 にすることを示す。
var errFailed = errors.New("一部の処理に失敗しました")

// usageError は引数の誤り。終了コードは 2 になる。
type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

func commands() []command {
	return slices.Concat(
		createCommands, lifecycleCommands, listCommands, logsCommands, manageCommands, backupCommands,
		presetCommands, applyCommands, versionCommands, doctorCommands,
		runsCommands, eventsCommands, reportCommands, compareCommands, exportCommands, pruneCommands,
	)
}

func helpText() string {
	var text strings.Builder
	text.WriteString("使い方: mcfleet <コマンド> [オプション]\n\n")
	text.WriteString("<対象> は、サーバー名（複数可）、--tag <タグ>、--all のどれか。\n\n")
	for _, c := range commands() {
		fmt.Fprintf(&text, "  %s\n      %s\n", strings.TrimSpace(c.name+" "+c.usage), c.summary)
	}
	text.WriteString("  --version\n      mcfleet の版を表示する\n")
	return text.String()
}

// buildVersion は、mcfleet 自身の版を返す。リリースのタグ以外からビルドしたときは、コミットの日時と ID が付く。
// go がビルドのときに埋め込んだ値を使うので、リリースのたびに書き換える必要はない。
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "（版の情報なし）"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

// find は、単語数の多いコマンド名から照合する。
func find(argv []string) (found command, rest []string, ok bool) {
	for _, c := range commands() {
		words := strings.Fields(c.name)
		if len(argv) < len(words) || strings.Join(argv[:len(words)], " ") != c.name {
			continue
		}
		if !ok || len(c.name) > len(found.name) {
			found, rest, ok = c, argv[len(words):], true
		}
	}
	return found, rest, ok
}

// parseArgs は、引数の後ろに書かれたオプションも読む。`--` より後ろは、そのまま引数として扱う。
func parseArgs(flags *flag.FlagSet, argv []string) ([]string, error) {
	var args, tail []string
	for i, arg := range argv {
		if arg == "--" {
			argv, tail = argv[:i], argv[i:] // tail は `--` を含む。exec がコマンドの始まりを知るため
			break
		}
	}
	for {
		if err := flags.Parse(argv); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return append(args, tail...), nil
		}
		args = append(args, flags.Arg(0))
		argv = flags.Args()[1:]
	}
}

func translateFlagError(err error) string {
	message := err.Error()
	for english, japanese := range map[string]string{
		"flag provided but not defined: ": "未知のオプションです: ",
		"flag needs an argument: ":        "オプションに値がありません: ",
		"invalid value ":                  "オプションの値が正しくありません: ",
		"invalid boolean value ":          "オプションの値が正しくありません: ",
	} {
		if rest, ok := strings.CutPrefix(message, english); ok {
			return japanese + rest
		}
	}
	return message
}

// Main は CLI を実行し、終了コードを返す。
func Main(argv []string) int {
	if len(argv) > 0 && argv[0] == supervisor.Arg {
		return supervisor.Main(argv[1:])
	}
	if len(argv) == 0 {
		fmt.Fprint(os.Stderr, helpText())
		return exitUsage
	}
	if argv[0] == "help" || argv[0] == "--help" || argv[0] == "-h" {
		fmt.Print(helpText())
		return exitOK
	}
	if argv[0] == "--version" {
		fmt.Println("mcfleet " + buildVersion())
		return exitOK
	}
	c, rest, ok := find(argv)
	if !ok {
		return unknownCommand(argv[0])
	}
	usage := strings.TrimSpace("mcfleet " + c.name + " " + c.usage)

	flags := flag.NewFlagSet(c.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	run := c.setup(flags)
	args, err := parseArgs(flags, rest)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Printf("使い方: %s\n\n%s\n", usage, c.summary)
		return exitOK
	}
	if err != nil {
		progress("エラー: %s\n使い方: %s", translateFlagError(err), usage)
		return exitUsage
	}

	// Ctrl-C でも後片付け（作りかけのフォルダの削除など）をしてから終わる
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = run(ctx, args)
	var invalid usageError
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errFailed):
		return exitError
	case errors.As(err, &invalid):
		progress("エラー: %v\n使い方: %s", err, usage)
		return exitUsage
	default:
		progress("エラー: %v", err)
		return exitError
	}
}

func unknownCommand(name string) int {
	var group []string
	for _, c := range commands() {
		if strings.HasPrefix(c.name, name+" ") {
			group = append(group, "  mcfleet "+strings.TrimSpace(c.name+" "+c.usage))
		}
	}
	if len(group) > 0 {
		progress("使い方:\n%s", strings.Join(group, "\n"))
	} else {
		progress("エラー: 未知のコマンドです: %s（mcfleet help で一覧を表示）", name)
	}
	return exitUsage
}

// one は、引数がちょうど1つであることを確かめて返す。
func one(args []string, label string) (string, error) {
	if len(args) != 1 {
		return "", usagef("%sを1つ指定してください", label)
	}
	return args[0], nil
}

// none は、引数がないことを確かめる。
func none(args []string) error {
	if len(args) > 0 {
		return usagef("余分な引数があります: %s", strings.Join(args, " "))
	}
	return nil
}

// optionalPositive は、1 以上の整数を取るオプション --name の値を読む。省略されていれば 0 を返す。
func optionalPositive(name, text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(text)
	if err != nil || strconv.Itoa(number) != text || number < 1 {
		return 0, usagef("--%s には 1 以上の整数を指定してください", name)
	}
	return number, nil
}

// parsePort は、ポートの番号を読む。
func parsePort(text string) (int, error) {
	port, err := strconv.Atoi(text)
	if err != nil || strconv.Itoa(port) != text || port < config.MinPort || port > config.MaxPort {
		return 0, usagef("ポートには %d〜%d の整数を指定してください", config.MinPort, config.MaxPort)
	}
	return port, nil
}

// optionalPort は --port の値を読む。省略されていれば 0 を返す。
func optionalPort(text string, many bool) (int, error) {
	if text == "" {
		return 0, nil
	}
	if many {
		return 0, usagef("--port は、複数台を作るときには指定できません")
	}
	return parsePort(text)
}

// listFlag は、繰り返し指定できるオプション。
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(value string) error {
	*l = append(*l, value)
	return nil
}
