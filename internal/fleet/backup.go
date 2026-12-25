package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// BackupKind はバックアップを作ったきっかけ。世代数は種類ごとに数える。
type BackupKind string

const (
	BackupManual     BackupKind = "manual"
	BackupPreRestore BackupKind = "pre-restore" // 復元の前に、自動で退避したもの
)

// Backup は backups/<サーバー名>/<日時>/backup.json の中身。ワールドは隣の world/ にある。
type Backup struct {
	Schema     int             `json:"schema"`
	ID         string          `json:"id"`
	ServerID   string          `json:"serverId"`
	ServerName string          `json:"serverName"`
	CreatedAt  time.Time       `json:"createdAt"`
	Kind       BackupKind      `json:"kind"`
	Live       bool            `json:"live"` // サーバーを動かしたまま取ったかどうか
	Size       int64           `json:"size"`
	Version    string          `json:"version"`
	Seed       string          `json:"seed"`
	InitDone   bool            `json:"initDone"`
	Settings   server.Settings `json:"settings"`
}

func backupDir(name, id string) string { return filepath.Join(sys.BackupsDir(), name, id) }

func (b Backup) Dir() string      { return backupDir(b.ServerName, b.ID) }
func (b Backup) WorldDir() string { return filepath.Join(b.Dir(), "world") }

// BackupOwners は、バックアップのあるサーバー名を返す。削除したサーバーも含む。
func BackupOwners() ([]string, error) { return sys.ListDirs(sys.BackupsDir()) }

// Backups は、サーバー名ごとのバックアップを古い順に返す。
func Backups(name string) ([]Backup, error) {
	ids, err := sys.ListDirs(filepath.Join(sys.BackupsDir(), name))
	if err != nil {
		return nil, err
	}
	var backups []Backup
	for _, id := range ids {
		var backup Backup
		if err := sys.ReadJSON(filepath.Join(backupDir(name, id), "backup.json"), &backup); err != nil {
			return nil, err
		}
		backup.ID, backup.ServerName = id, name // 名前はフォルダが正
		backups = append(backups, backup)
	}
	slices.SortStableFunc(backups, func(a, b Backup) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return backups, nil
}

// FindBackup はバックアップを1つ選ぶ。id が空なら、手動で取ったもののうち最も新しいもの。
func FindBackup(name, id string) (Backup, error) {
	backups, err := Backups(name)
	if err != nil {
		return Backup{}, err
	}
	for _, backup := range slices.Backward(backups) {
		if backup.ID == id || id == "" && backup.Kind == BackupManual {
			return backup, nil
		}
	}
	if id == "" {
		return Backup{}, fmt.Errorf("%s のバックアップはありません", name)
	}
	return Backup{}, fmt.Errorf(`%s のバックアップ "%s" はありません（mcfleet backup list %s で確認）`, name, id, name)
}

// CreateBackup はバックアップを取る。動いているサーバーは止めずに取る。
func CreateBackup(ctx context.Context, srv server.Server, cfg config.Config, progress Progress) (Backup, error) {
	held, err := lock(ctx, srv, progress)
	if err != nil {
		return Backup{}, err
	}
	defer held.Release()
	var backup Backup
	err = withQuietWorld(ctx, srv, func(live bool) error {
		progress("%s: バックアップを取っています", srv.Name)
		var err error
		backup, err = copyToBackup(ctx, srv, BackupManual, live)
		return err
	})
	if err != nil {
		if backup.ID != "" { // コピーの間にサーバーが止まったなど、中身を信用できない
			err = errors.Join(err, os.RemoveAll(backup.Dir()))
		}
		return Backup{}, err
	}
	return backup, pruneBackups(srv, backup, cfg.Backup.Keep, "")
}

// withQuietWorld は、ワールドのファイルが変わらない状態にして action を行う。
// 動いているサーバーでは、その間だけ自動保存を止める。サーバーのロックを持って呼ぶこと。
func withQuietWorld(ctx context.Context, srv server.Server, action func(live bool) error) error {
	status, err := Inspect(ctx, srv, false)
	if err != nil {
		return err
	}
	switch status.State {
	case StateStopped, StateCrashed:
		if !sys.Exists(srv.WorldDir()) {
			return errors.New("ワールドがまだありません。1度起動すると作られます")
		}
		inUse, err := server.WorldInUse(srv.WorldDir())
		if err != nil {
			return err
		}
		if inUse {
			return errors.New("ワールドを、ほかのプロセスが開いています")
		}
		return action(false)
	case StateRunning:
	case StateOrphaned:
		return errors.New("監視プロセスが落ちています（orphaned）。先に mcfleet stop で止めてください")
	default:
		return fmt.Errorf("今の状態ではできません（%s）", status.State)
	}
	conn, err := connect(ctx, srv, status.Run)
	if err != nil {
		return err
	}
	// 途中で CLI が落ちて接続が切れたときも、監視プロセスが自動保存を再開する
	defer conn.Close()
	if err := conn.HoldSave(ctx); err != nil {
		return err
	}
	return errors.Join(action(true), release(ctx, conn))
}

// release は自動保存を再開する。Ctrl-C で中断したときも、再開は最後まで行う。
func release(ctx context.Context, conn *supervisor.Conn) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return conn.ReleaseSave(ctx)
}

func copyToBackup(ctx context.Context, srv server.Server, kind BackupKind, live bool) (Backup, error) {
	latest, err := server.Load(srv.Name)
	if err != nil {
		return Backup{}, err
	}
	settings, err := srv.Settings()
	if err != nil {
		return Backup{}, err
	}
	now := time.Now()
	id := now.Format("20060102-150405")
	for n := 2; sys.Exists(backupDir(srv.Name, id)); n++ {
		id = fmt.Sprintf("%s-%d", now.Format("20060102-150405"), n)
	}
	backup := Backup{
		Schema: 1, ID: id, ServerID: srv.ID, ServerName: srv.Name, CreatedAt: now, Kind: kind, Live: live,
		Version: settings.Server.Version, Seed: latest.Seed, InitDone: latest.InitDone, Settings: settings,
	}
	temp := sys.TempSibling(backup.Dir())
	defer os.RemoveAll(temp) // 置き換えに成功した後は、もう存在しない
	if backup.Size, err = server.CopyWorld(ctx, srv.WorldDir(), filepath.Join(temp, "world")); err != nil {
		return Backup{}, err
	}
	if err := sys.WriteJSON(filepath.Join(temp, "backup.json"), backup, 0o644); err != nil {
		return Backup{}, err
	}
	if err := os.Rename(temp, backup.Dir()); err != nil {
		return Backup{}, err
	}
	return backup, nil
}

// pruneBackups は、新しいバックアップが成功した後に、同じ種類の古いものから消して世代数を守る。
// 同じ名前の、削除した別のサーバーのバックアップと、protect は消さない。
func pruneBackups(srv server.Server, latest Backup, keep int, protect string) error {
	backups, err := Backups(srv.Name)
	if err != nil {
		return err
	}
	var own []Backup
	for _, backup := range backups {
		if backup.ServerID == srv.ID && backup.Kind == latest.Kind {
			own = append(own, backup)
		}
	}
	for _, backup := range own[:max(len(own)-keep, 0)] {
		if backup.ID == protect || backup.ID == latest.ID {
			continue
		}
		if err := RemoveBackup(backup); err != nil {
			return fmt.Errorf("バックアップは取れましたが、古いものを消せませんでした: %w", err)
		}
	}
	return nil
}

func RemoveBackup(backup Backup) error {
	doomed := sys.TempSibling(backup.Dir())
	if err := os.Rename(backup.Dir(), doomed); err != nil {
		return err
	}
	if err := os.RemoveAll(doomed); err != nil {
		return err
	}
	os.Remove(filepath.Dir(backup.Dir())) // 空になったときだけ消える
	return nil
}

// RestoreResult は復元の結果。
type RestoreResult struct {
	Restored string `json:"restored"`
	// Saved は、復元の前のワールドを退避したバックアップの ID。ワールドがなければ空。
	Saved string `json:"saved,omitempty"`
}

// Restore は、止まっているサーバーのワールドを、バックアップの内容に戻す。設定は変えない。
func Restore(
	ctx context.Context, srv server.Server, backup Backup, cfg config.Config, force bool, progress Progress,
) (RestoreResult, error) {
	result := RestoreResult{Restored: backup.ID}
	err := withStopped(ctx, srv, progress, func() error {
		settings, err := srv.Settings()
		if err != nil {
			return err
		}
		from, to := backup.Settings.Target(), settings.Target()
		if (from.Version != to.Version || from.Loader != to.Loader) && !force {
			return fmt.Errorf("版か種類が違います（バックアップ: %s、サーバー: %s）。古い版で新しいワールドを開くと壊れることがあります。それでも復元するときは --force を付けてください",
				from, to)
		}
		world := srv.WorldDir()
		if sys.Exists(world) {
			var saved Backup
			err := withQuietWorld(ctx, srv, func(bool) (err error) {
				progress("%s: 今のワールドを退避しています", srv.Name)
				saved, err = copyToBackup(ctx, srv, BackupPreRestore, false)
				return err
			})
			if err != nil {
				return fmt.Errorf("今のワールドを退避できないので、復元を中止しました: %w", err)
			}
			result.Saved = saved.ID
			if err := pruneBackups(srv, saved, cfg.Backup.Keep, backup.ID); err != nil {
				return err
			}
		}
		progress("%s: %s から復元しています", srv.Name, backup.ID)
		if err := replaceWorld(ctx, backup.WorldDir(), world); err != nil {
			return err
		}
		_, err = srv.Update(ctx, func(record *server.Record) {
			record.Seed, record.InitDone = backup.Seed, backup.InitDone
		})
		return err
	})
	return result, err
}

// replaceWorld は、コピーが終わってからワールドを入れ替える。失敗したら元に戻す。
func replaceWorld(ctx context.Context, source, world string) error {
	next, old := sys.TempSibling(world), sys.TempSibling(world)
	defer os.RemoveAll(next)
	if _, err := server.CopyWorld(ctx, source, next); err != nil {
		return err
	}
	if err := os.Rename(world, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(next, world); err != nil {
		return errors.Join(err, os.Rename(old, world))
	}
	return os.RemoveAll(old)
}

// moveBackups は、名前を変えたサーバーにバックアップを付いていかせる。
// 新しい名前に、削除した別のサーバーのバックアップが残っていれば、同じフォルダに並べる。
func moveBackups(from, to string) error {
	ids, err := sys.ListDirs(filepath.Join(sys.BackupsDir(), from))
	if err != nil || len(ids) == 0 {
		return err
	}
	if err := os.MkdirAll(filepath.Join(sys.BackupsDir(), to), 0o755); err != nil {
		return err
	}
	for _, id := range ids {
		target := id
		for n := 2; sys.Exists(backupDir(to, target)); n++ {
			target = fmt.Sprintf("%s-%d", id, n)
		}
		if err := os.Rename(backupDir(from, id), backupDir(to, target)); err != nil {
			return err
		}
	}
	os.Remove(filepath.Join(sys.BackupsDir(), from)) // 空になったときだけ消える
	return nil
}
