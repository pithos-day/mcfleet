package cli

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

var versionCommands = []command{
	{"version list", "[--remote [--loader vanilla|paper] [--snapshots]] [--json]", "取得済みのサーバー本体の一覧を表示する。--remote は配布中の版の一覧", setupVersionList},
	{"version install", "<版> [--loader vanilla|paper] [--build N] [--json]", "サーバー本体を取得する。版には latest も指定できる", setupVersionInstall},
	{"version remove", "<ID> [--yes]", "使っていないサーバー本体を削除する。ID は version list に出るもの（例: 26.4.1、paper-26.4.1-90）", setupVersionRemove},
}

// versionUsers は、本体の ID ごとに、それを使っているサーバーの名前を返す。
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
		id := settings.Target().ID()
		users[id] = append(users[id], s.Name)
	}
	return users, nil
}

func setupVersionList(flags *flag.FlagSet) runFunc {
	remote := flags.Bool("remote", false, "")
	loader := flags.String("loader", mcversion.Vanilla, "")
	snapshots := flags.Bool("snapshots", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		if err := none(args); err != nil {
			return err
		}
		if err := checkLoader(*loader); err != nil {
			return err
		}
		if *remote && *loader == mcversion.Paper {
			return listRemotePaper(ctx, *snapshots, *asJSON)
		}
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
			version.ID, version.Channel, fmt.Sprintf("%d 以上", version.JavaMajor), sys.FormatBytes(version.Size), strings.Join(names, "、"),
		}
	}
	if asJSON {
		return printJSON(entries)
	}
	printTable([]string{"ID", "種別", "Java", "サイズ", "使っているサーバー"}, rows)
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

func checkLoader(loader string) error {
	if loader != mcversion.Vanilla && loader != mcversion.Paper {
		return usagef(`--loader には "vanilla" か "paper" を指定してください`)
	}
	return nil
}

func listRemotePaper(ctx context.Context, preReleases, asJSON bool) error {
	versions, err := mcversion.FetchPaperVersions(ctx)
	if err != nil {
		return err
	}
	type entry struct {
		ID          string `json:"id"`
		LatestBuild int    `json:"latestBuild"`
		Builds      []int  `json:"builds"`
		Supported   bool   `json:"supported"`
	}
	entries := []entry{}
	var rows [][]string
	for _, version := range versions {
		if len(version.Builds) == 0 || version.PreRelease() && !preReleases {
			continue
		}
		latest, support := slices.Max(version.Builds), "終了"
		if version.Supported {
			support = "サポート中"
		}
		entries = append(entries, entry{version.ID, latest, version.Builds, version.Supported})
		rows = append(rows, []string{version.ID, fmt.Sprint(latest), support})
	}
	if asJSON {
		return printJSON(entries)
	}
	printTable([]string{"版", "最新のビルド", "サポート"}, rows)
	return nil
}

// noteChannel は、Paper が安定版としていないビルドを使うことを知らせる。
func noteChannel(version mcversion.Installed) {
	if version.Loader == mcversion.Paper && (version.Channel == "ALPHA" || version.Channel == "BETA") {
		warn(fmt.Sprintf("%s は %s 版で、Paper は安定版としていません", version.Target(), version.Channel))
	}
}

func setupVersionInstall(flags *flag.FlagSet) runFunc {
	loader := flags.String("loader", mcversion.Vanilla, "")
	build := flags.Int("build", 0, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		requested, err := one(args, "版")
		if err != nil {
			return err
		}
		if err := checkLoader(*loader); err != nil {
			return err
		}
		if *build < 0 || *build > 0 && *loader != mcversion.Paper {
			return usagef("--build は、--loader paper のときに 1 以上の整数で指定してください")
		}
		cfg, err := requireEULA(ctx)
		if err != nil {
			return err
		}
		target, err := mcversion.Resolve(ctx, mcversion.Target{Loader: *loader, Version: requested, Build: *build})
		if err != nil {
			return err
		}
		version, err := mcversion.Ensure(ctx, target, cfg, progress)
		if err != nil {
			return err
		}
		noteChannel(version)
		if *asJSON {
			return printJSON(version)
		}
		fmt.Printf("%s を使えます（Java %d 以上が必要）\n", target, version.JavaMajor)
		return nil
	}
}

func setupVersionRemove(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		id, err := one(args, "本体の ID")
		if err != nil {
			return err
		}
		if _, ok := mcversion.Find(id); !ok {
			return fmt.Errorf(`サーバー本体 "%s" は取得していません（version list で確認）`, id)
		}
		users, err := versionUsers()
		if err != nil {
			return err
		}
		if names := users[id]; len(names) > 0 {
			return fmt.Errorf(`サーバー本体 "%s" は使用中なので削除できません（%s）`, id, strings.Join(names, "、"))
		}
		if err := confirm(ctx, fmt.Sprintf("サーバー本体 %s を削除しますか？", id), *yes); err != nil {
			return err
		}
		if err := mcversion.Remove(ctx, id); err != nil {
			return err
		}
		fmt.Printf("サーバー本体 %s を削除しました\n", id)
		return nil
	}
}
