package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var versionCommands = []command{
	{"version list", "[--remote [--snapshots]] [--json]", "取得済みのサーバー本体の一覧を表示する。--remote は配布中の版の一覧", setupVersionList},
	{"version install", "<版> [--json]", "サーバー本体を取得する。版には latest も指定できる", setupVersionInstall},
	{"version remove", "<版> [--yes]", "使っていないサーバー本体を削除する", setupVersionRemove},
}

// versionUsers は、版ごとに、それを使っているサーバーの名前を返す。
func versionUsers() (map[string][]string, error) {
	servers, err := server.LoadAll()
	if err != nil {
		return nil, err
	}
	users := map[string][]string{}
	for _, s := range servers {
		settings, err := s.Settings()
		if err != nil {
			return nil, err
		}
		users[settings.Server.Version] = append(users[settings.Server.Version], s.Name)
	}
	return users, nil
}

func setupVersionList(flags *flag.FlagSet) runFunc {
	remote := flags.Bool("remote", false, "")
	snapshots := flags.Bool("snapshots", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, _ []string) error {
		if *remote {
			return listRemote(ctx, *snapshots, *asJSON)
		}
		return listInstalled(*asJSON)
	}
}

func listInstalled(asJSON bool) error {
	versions, err := mcversion.List()
	if err != nil {
		return err
	}
	users, err := versionUsers()
	if err != nil {
		return err
	}
	type entry struct {
		mcversion.Installed
		Servers []string `json:"servers"`
	}
	entries := make([]entry, len(versions))
	rows := make([][]string, len(versions))
	for i, version := range versions {
		names := append([]string{}, users[version.ID]...)
		entries[i] = entry{version, names}
		rows[i] = []string{
			version.ID, fmt.Sprintf("%d 以上", version.JavaMajor), sys.FormatBytes(version.Size), strings.Join(names, "、"),
		}
	}
	if asJSON {
		return printJSON(entries)
	}
	printTable([]string{"版", "Java", "サイズ", "使っているサーバー"}, rows)
	return nil
}

func listRemote(ctx context.Context, snapshots, asJSON bool) error {
	manifest, err := mcversion.FetchManifest(ctx)
	if err != nil {
		return err
	}
	type entry struct {
		mcversion.ManifestEntry
		Installed bool `json:"installed"`
	}
	entries := []entry{}
	var rows [][]string
	for _, version := range manifest.Versions {
		if version.Type != "release" && !snapshots {
			continue
		}
		_, installed := mcversion.Find(version.ID)
		mark := ""
		if installed {
			mark = "取得済み"
		}
		entries = append(entries, entry{version, installed})
		rows = append(rows, []string{version.ID, version.Type, version.ReleaseTime.Format("2006-01-02"), mark})
	}
	if asJSON {
		return printJSON(entries)
	}
	printTable([]string{"版", "種類", "公開日", "状態"}, rows)
	return nil
}

func setupVersionInstall(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		requested, err := one(args, "版")
		if err != nil {
			return err
		}
		cfg, err := requireEULA(ctx)
		if err != nil {
			return err
		}
		id, err := mcversion.Resolve(ctx, requested)
		if err != nil {
			return err
		}
		version, err := mcversion.Ensure(ctx, id, cfg, progress)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(version)
		}
		fmt.Printf("Minecraft %s を使えます（Java %d 以上が必要）\n", version.ID, version.JavaMajor)
		return nil
	}
}

func setupVersionRemove(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		id, err := one(args, "版")
		if err != nil {
			return err
		}
		if _, ok := mcversion.Find(id); !ok {
			return fmt.Errorf(`版 "%s" は取得していません`, id)
		}
		users, err := versionUsers()
		if err != nil {
			return err
		}
		if names := users[id]; len(names) > 0 {
			return fmt.Errorf(`版 "%s" は使用中なので削除できません（%s）`, id, strings.Join(names, "、"))
		}
		if err := confirm(ctx, fmt.Sprintf("Minecraft %s のサーバー本体を削除しますか？", id), *yes); err != nil {
			return err
		}
		if err := mcversion.Remove(ctx, id); err != nil {
			return err
		}
		fmt.Printf("Minecraft %s を削除しました\n", id)
		return nil
	}
}
