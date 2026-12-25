package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// diskParallel は、ディスクを大きく読み書きする操作を同時に行う台数。
const diskParallel = 2

var backupCommands = []command{
	{"backup create", targetUsage + " [--json]", "ワールドのバックアップを取る。サーバーは動かしたままでよい", setupBackupCreate},
	{"backup list", "[<サーバー名>...] [--json]", "バックアップの一覧を表示する。削除したサーバーのものも含む", setupBackupList},
	{"backup restore", "<サーバー名> [<日時>] [--force] [--yes] [--json]", "ワールドを戻す。日時を省くと最新のもの。今のワールドは先に退避する", setupBackupRestore},
	{"backup remove", "<サーバー名> <日時>... [--yes]", "バックアップを削除する", setupBackupRemove},
	{"clone", "<元> <先> [--count N | --port N] [--json]", "ワールドと設定を複製したサーバーを作る。元は動かしたままでよい", setupClone},
}

// backupJSON は、設定の写しを除いたバックアップの要約。
type backupJSON struct {
	Server    string           `json:"server"`
	ID        string           `json:"id"`
	CreatedAt time.Time        `json:"createdAt"`
	Kind      fleet.BackupKind `json:"kind"`
	Live      bool             `json:"live"`
	Size      int64            `json:"size"`
	Loader    string           `json:"loader"`
	Version   string           `json:"version"`
	World     string           `json:"world"`
}

func summarize(b fleet.Backup) backupJSON {
	return backupJSON{
		Server: b.ServerName, ID: b.ID, CreatedAt: b.CreatedAt, Kind: b.Kind, Live: b.Live, Size: b.Size,
		Loader: b.Settings.Server.Loader, Version: b.Version, World: b.WorldDir(),
	}
}

func setupBackupCreate(flags *flag.FlagSet) runFunc {
	selected := targetFlags(flags)
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		names, err := selected.names(args)
		if err != nil {
			return err
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		outcomes := runBatch(names, diskParallel, func(name string) (backupJSON, error) {
			srv, err := server.Load(name)
			if err != nil {
				return backupJSON{}, err
			}
			backup, err := fleet.CreateBackup(ctx, srv, cfg, progress)
			return summarize(backup), err
		})
		return reportOutcomes(outcomes, *asJSON, func(name string, backup backupJSON) string {
			return fmt.Sprintf("%s: %s（%s）", name, backup.ID, sys.FormatBytes(backup.Size))
		})
	}
}

func setupBackupList(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(_ context.Context, names []string) error {
		if len(names) == 0 {
			var err error
			if names, err = fleet.BackupOwners(); err != nil {
				return err
			}
		}
		entries := []backupJSON{}
		var rows [][]string
		for _, name := range names {
			if err := server.CheckName(name); err != nil {
				return err
			}
			backups, err := fleet.Backups(name)
			if err != nil {
				return err
			}
			for _, backup := range backups {
				kind := "手動"
				if backup.Kind == fleet.BackupPreRestore {
					kind = "復元前の退避"
				}
				entries = append(entries, summarize(backup))
				rows = append(rows, []string{name, backup.ID, kind, versionLabel(backup.Settings), sys.FormatBytes(backup.Size)})
			}
		}
		if *asJSON {
			return printJSON(entries)
		}
		printTable([]string{"サーバー", "日時", "種類", "版", "サイズ"}, rows)
		return nil
	}
}

func setupBackupRestore(flags *flag.FlagSet) runFunc {
	force := flags.Bool("force", false, "")
	yes := flags.Bool("yes", false, "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) != 1 && len(args) != 2 {
			return usagef("サーバー名を1つ指定してください")
		}
		srv, err := server.Load(args[0])
		if err != nil {
			return err
		}
		id := "" // 最新のもの
		if len(args) == 2 {
			id = args[1]
		}
		backup, err := fleet.FindBackup(srv.Name, id)
		if err != nil {
			return err
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		question := fmt.Sprintf("%s のワールドを、%s のバックアップに置き換えますか？", srv.Name, backup.ID)
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		result, err := fleet.Restore(ctx, srv, backup, cfg, *force, progress)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(result)
		}
		fmt.Printf("%s: %s から復元しました\n", srv.Name, result.Restored)
		if result.Saved != "" {
			fmt.Printf("復元前のワールドは %s に退避しました\n", result.Saved)
		}
		return nil
	}
}

func setupBackupRemove(flags *flag.FlagSet) runFunc {
	yes := flags.Bool("yes", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) < 2 {
			return usagef("サーバー名と、削除する日時を指定してください")
		}
		name, ids := args[0], args[1:]
		if err := server.CheckName(name); err != nil {
			return err
		}
		var backups []fleet.Backup
		for _, id := range ids {
			if id == "" {
				return usagef("日時が空です")
			}
			backup, err := fleet.FindBackup(name, id)
			if err != nil {
				return err
			}
			backups = append(backups, backup)
		}
		question := fmt.Sprintf("%s のバックアップ %s を削除しますか？ 元に戻せません", name, strings.Join(ids, "、"))
		if err := confirm(ctx, question, *yes); err != nil {
			return err
		}
		for _, backup := range backups {
			if err := fleet.RemoveBackup(backup); err != nil {
				return err
			}
			fmt.Printf("%s: %s を削除しました\n", name, backup.ID)
		}
		return nil
	}
}

func setupClone(flags *flag.FlagSet) runFunc {
	count := flags.String("count", "", "")
	portText := flags.String("port", "", "")
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		if len(args) != 2 {
			return usagef("元の名前と、先の名前を指定してください")
		}
		source, err := server.Load(args[0])
		if err != nil {
			return err
		}
		copies, err := parseCount(*count)
		if err != nil {
			return err
		}
		port, err := optionalPort(*portText, copies != 0)
		if err != nil {
			return err
		}
		names := numbered(args[1], copies)
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		outcomes := runBatch(names, 1, func(name string) (createResult, error) {
			created, err := fleet.Clone(ctx, source, name, port, cfg, progress)
			if err != nil {
				return createResult{}, err
			}
			settings, err := created.Settings()
			return newCreateResult(created, settings), err
		})
		return reportOutcomes(outcomes, *asJSON, func(name string, result createResult) string {
			return fmt.Sprintf("%s: %s を複製しました（ポート %d）", name, source.Name, result.Ports.Game)
		})
	}
}
