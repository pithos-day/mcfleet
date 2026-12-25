package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/rcon"
	"github.com/pithos-day/mcfleet/internal/server"
)

var manageCommands = []command{
	{"exec", targetUsage + " [--json] -- <コマンド>", "コマンドを送り、サーバーごとの返答を表示する", setupExec},
	{"rename", "<今の名前> <新しい名前>", "名前を変える。止まっているサーバーだけに使える", setupRename},
	{"port", "<名前> <番号>", "ゲームのポートを変える。止まっているサーバーだけに使える", setupPort},
	{"tag add", "<タグ> " + targetUsage, "タグを付ける", setupTag(true)},
	{"tag remove", "<タグ> " + targetUsage, "タグを外す", setupTag(false)},
	{"remove", targetUsage + " [--keep-records] [--yes] [--json]", "サーバーと、その記録を削除する。バックアップは残す。--keep-records は記録も残し、report や compare で使えるようにする", setupRemove},
}

type execResult struct {
	Reply string `json:"reply"`
}

func setupExec(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		separator := slices.Index(args, "--")
		if separator < 0 || separator == len(args)-1 {
			return usagef("コマンドは -- の後に書いてください（例: mcfleet exec survival -- time set day）")
		}
		command := strings.Join(args[separator+1:], " ")
		names, err := selected.names(args[:separator])
		if err != nil {
			return err
		}
		outcomes := runBatch(names, parallel, func(name string) (execResult, error) {
			srv, err := server.Load(name)
			if err != nil {
				return execResult{}, err
			}
			reply, err := fleet.Exec(ctx, srv, command)
			if err == nil && rcon.Failed(reply) {
				err = errors.New(reply)
			}
			return execResult{reply}, err
		})
		return reportOutcomes(outcomes, *asJSON, func(name string, result execResult) string {
			reply := rcon.StripColors(result.Reply)
			if len(names) == 1 {
				return reply
			}
			return name + ": " + reply
		})
	}
}

func setupRename(*flag.FlagSet) runFunc {
	return func(ctx context.Context, args []string) error {
		if len(args) != 2 {
			return usagef("今の名前と新しい名前を指定してください")
		}
		srv, err := server.Load(args[0])
		if err != nil {
			return err
		}
		if err := fleet.Rename(ctx, srv, args[1], progress); err != nil {
			return err
		}
		fmt.Printf("%s を %s に変えました\n", args[0], args[1])
		return nil
	}
}

func setupPort(*flag.FlagSet) runFunc {
	return func(ctx context.Context, args []string) error {
		if len(args) != 2 {
			return usagef("サーバー名とポートの番号を指定してください")
		}
		port, err := parsePort(args[1])
		if err != nil {
			return err
		}
		srv, err := server.Load(args[0])
		if err != nil {
			return err
		}
		if err := fleet.SetPort(ctx, srv, port, progress); err != nil {
			return err
		}
		fmt.Printf("%s のポートを %d にしました\n", srv.Name, port)
		return nil
	}
}

func setupTag(add bool) func(*flag.FlagSet) runFunc {
	return func(flags *flag.FlagSet) runFunc {
		selected := targetFlags(flags)
		return func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return usagef("タグを指定してください")
			}
			tag := args[0]
			if err := checkTags(args[:1]); err != nil {
				return err
			}
			names, err := selected.names(args[1:])
			if err != nil {
				return err
			}
			outcomes := runBatch(names, parallel, func(name string) (server.Server, error) {
				srv, err := server.Load(name)
				if err != nil {
					return srv, err
				}
				return srv.Update(ctx, func(record *server.Record) {
					record.Tags = slices.DeleteFunc(record.Tags, func(old string) bool { return old == tag })
					if add {
						record.Tags = append(record.Tags, tag)
						slices.Sort(record.Tags)
					}
				})
			})
			return reportOutcomes(outcomes, false, func(name string, srv server.Server) string {
				return fmt.Sprintf("%s: %s", name, strings.Join(srv.Tags, "、"))
			})
		}
	}
}

type removeResult struct {
	KeptRuns int `json:"keptRuns"` // 記録を残した起動回の数
}

func setupRemove(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	keepRecords := flags.Bool("keep-records", false, "")
	yes := flags.Bool("yes", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		question := "%s の、ワールド、設定、起動回の記録を削除しますか？ 元に戻せません"
		if *keepRecords {
			question = "%s の、ワールドと設定を削除しますか？ 起動回の記録は残します。元に戻せません"
		}
		question = fmt.Sprintf(question, strings.Join(names, "、"))
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		outcomes := runBatch(names, parallel, func(name string) (removeResult, error) {
			srv, err := server.Load(name)
			if err != nil {
				return removeResult{}, err
			}
			if !*keepRecords {
				return removeResult{}, fleet.Remove(ctx, srv, progress)
			}
			kept, err := fleet.RemoveKeepingRecords(ctx, srv, progress)
			return removeResult{kept}, err
		})
		return reportOutcomes(outcomes, *asJSON, func(name string, result removeResult) string {
			if *keepRecords {
				return fmt.Sprintf("%s: 削除しました（残した記録: 起動回 %d 件）", name, result.KeptRuns)
			}
			return name + ": 削除しました"
		})
	}
}
