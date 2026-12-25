package cli

import (
	"flag"
	"fmt"
	"slices"

	"github.com/pithos-day/mcfleet/internal/server"
)

// target は <対象> の指定。サーバー名（複数可）、--tag、--all のどれか1つ。
type target struct {
	tag string
	all bool
}

const targetUsage = "<対象>"

func targetFlags(flags *flag.FlagSet) *target {
	var t target
	flags.StringVar(&t.tag, "tag", "", "")
	flags.BoolVar(&t.all, "all", false, "")
	return &t
}

// names は対象のサーバー名を返す。1台もなければエラーにする。
func (t *target) names(args []string) ([]string, error) {
	kinds := 0
	for _, given := range []bool{len(args) > 0, t.tag != "", t.all} {
		if given {
			kinds++
		}
	}
	if kinds != 1 {
		return nil, usagef("対象は、サーバー名、--tag、--all のどれか1つで指定してください")
	}
	if len(args) > 0 {
		var names []string
		for _, name := range args {
			if _, err := server.Load(name); err != nil {
				return nil, err
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return names, nil
	}
	servers, err := withTag(t.tag)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		if t.tag != "" {
			return nil, fmt.Errorf(`タグ "%s" の付いたサーバーはありません`, t.tag)
		}
		return nil, fmt.Errorf("サーバーがありません")
	}
	names := make([]string, len(servers))
	for i, srv := range servers {
		names[i] = srv.Name
	}
	return names, nil
}

// withTag は、タグの付いたサーバーを返す。tag が空なら全部。
func withTag(tag string) ([]server.Server, error) {
	servers, err := server.LoadAll()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(servers, func(srv server.Server) bool {
		return tag != "" && !slices.Contains(srv.Tags, tag)
	}), nil
}
