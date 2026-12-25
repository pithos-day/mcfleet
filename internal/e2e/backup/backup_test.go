package backup

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/pithos-day/mcfleet/internal/e2e"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/supervisor"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func backups(t *testing.T, name string) []fleet.Backup {
	t.Helper()
	list, err := fleet.Backups(name)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestLiveBackupAndRestore(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Fails("ワールドがまだありません", "backup", "create", "a")
	f.Must("start", "a")
	e2e.Exec(t, "a", "setblock gold")
	f.Must("backup", "create", "a")
	if e2e.Exec(t, "a", "issaving") != "true" {
		t.Error("バックアップの後に、自動保存が止まったまま")
	}
	backup := backups(t, "a")[0]
	if !backup.Live || sys.Exists(filepath.Join(backup.WorldDir(), "session.lock")) {
		t.Errorf("バックアップの内容が正しくない: %+v", backup)
	}
	e2e.Exec(t, "a", "setblock dirt")
	f.Fails("動いています", "backup", "restore", "a", "--yes")
	f.Must("stop", "a")
	f.Fails("--yes", "backup", "restore", "a")
	f.Must("backup", "restore", "a", "--yes")
	f.Must("start", "a")
	if block := e2e.Exec(t, "a", "getblock"); block != "gold" {
		t.Errorf("復元した後のブロック = %q", block)
	}
	f.Must("stop", "a")

	// 復元の前のワールドにも戻せる
	list := backups(t, "a")
	if len(list) != 2 || list[1].Kind != fleet.BackupPreRestore {
		t.Fatalf("復元の前のワールドを退避していない: %+v", list)
	}
	f.Must("backup", "restore", "a", list[1].ID, "--yes")
	f.Must("start", "a")
	if block := e2e.Exec(t, "a", "getblock"); block != "dirt" {
		t.Errorf("退避したワールドに戻した後のブロック = %q", block)
	}
}

func TestFailedBackupResumesSaving(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--set", `java_args=["-Dfake.failSave=1"]`)
	f.Must("create", "b")
	f.Must("start", "--all")
	f.Fails("ワールドを保存できません", "backup", "create", "a")
	if e2e.Exec(t, "a", "issaving") != "true" {
		t.Error("保存の失敗の後に、自動保存が止まったまま")
	}

	unreadable := filepath.Join(e2e.Load(t, "b").WorldDir(), "secret")
	f.WriteFile(unreadable, "x")
	os.Chmod(unreadable, 0)
	f.Fails("permission denied", "backup", "create", "b")
	if e2e.Exec(t, "b", "issaving") != "true" {
		t.Error("コピーの失敗の後に、自動保存が止まったまま")
	}
	if sys.Exists(sys.BackupsDir()) {
		for _, name := range e2e.EntryNames(t, sys.BackupsDir()) {
			if names := e2e.EntryNames(t, filepath.Join(sys.BackupsDir(), name)); len(names) != 0 {
				t.Errorf("作りかけのバックアップが残っている: %v", names)
			}
		}
	}
}

// バックアップの途中で CLI が落ちたときも、自動保存を再開する。
func TestSaveResumesWhenClientDies(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	conn, err := supervisor.Connect(sys.SocketPath(e2e.Load(t, "a").ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.HoldSave(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e2e.Exec(t, "a", "issaving") != "false" {
		t.Error("自動保存が止まっていない")
	}
	f.Fails("ほかの処理が自動保存を止めています", "backup", "create", "a")
	conn.Close()
	e2e.Eventually(t, "自動保存の再開", func() bool { return e2e.Exec(t, "a", "issaving") == "true" })
}

// コピーの間にサーバーが終わったら、信用できない中身を残さない。
func TestServerDiesDuringBackup(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	conn, err := supervisor.Connect(sys.SocketPath(e2e.Load(t, "a").ID))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.HoldSave(t.Context()); err != nil {
		t.Fatal(err)
	}
	e2e.LatestRun(t, "a").Process.Signal(syscall.SIGKILL)
	e2e.Eventually(t, "crashed", func() bool { return e2e.LatestRun(t, "a").EndedAt != nil })
	if err := conn.ReleaseSave(t.Context()); err == nil {
		t.Error("サーバーが終わったことを、バックアップの処理に伝えていない")
	}
}

func TestGenerations(t *testing.T) {
	f := testutil.NewFleet(t)
	f.WriteConfig("backup = { keep = 2 }\n")
	f.Must("create", "a")
	f.Must("start", "a")
	f.Must("stop", "a")
	for range 3 {
		f.Must("backup", "create", "a")
	}
	list := backups(t, "a")
	if len(list) != 2 {
		t.Fatalf("世代数の上限を守っていない: %d 件", len(list))
	}
	oldest := list[0].ID
	for range 3 {
		f.Must("backup", "restore", "a", oldest, "--yes")
	}
	kinds := map[fleet.BackupKind]int{}
	for _, backup := range backups(t, "a") {
		kinds[backup.Kind]++
	}
	if kinds[fleet.BackupManual] != 2 || kinds[fleet.BackupPreRestore] != 2 {
		t.Errorf("種類ごとの世代数 = %v", kinds)
	}

	// 削除したサーバーのバックアップは、同じ名前で作り直しても消えない
	f.Must("remove", "a", "--yes")
	f.Must("create", "a")
	f.Must("start", "a")
	f.Must("stop", "a")
	for range 3 {
		f.Must("backup", "create", "a")
	}
	if got := len(backups(t, "a")); got != 6 {
		t.Errorf("バックアップが %d 件。期待は、前のサーバーの4件と新しい2件", got)
	}
	f.Must("backup", "remove", "a", oldest, "--yes")
	f.Fails("はありません", "backup", "restore", "a", oldest, "--yes")
	f.Must("rename", "a", "b")
	if len(backups(t, "a")) != 0 || len(backups(t, "b")) != 5 {
		t.Error("名前を変えたサーバーに、バックアップが付いていかない")
	}
	f.Must("backup", "restore", "b", "--yes")
}

func TestClone(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a", "--tag", "x", "--set", `init.commands=["init once"]`, "--set", "gamerules.keep_inventory=true")
	f.Must("clone", "a", "fresh") // 起動前でも、設定だけを複製できる
	f.Must("start", "a")
	e2e.Exec(t, "a", "setblock gold")
	f.Must("clone", "a", "copy", "--count", "2")
	if e2e.Exec(t, "a", "issaving") != "true" {
		t.Error("複製の後に、自動保存が止まったまま")
	}
	source, one, two := e2e.Load(t, "a"), e2e.Load(t, "copy-1"), e2e.Load(t, "copy-2")
	for _, pair := range [][2]server.Server{{source, one}, {one, two}} {
		if pair[0].ID == pair[1].ID || pair[0].Ports == pair[1].Ports || pair[0].RCONPassword == pair[1].RCONPassword {
			t.Errorf("ID、ポート、パスワードが新しくなっていない: %+v", pair)
		}
	}
	if ids, _ := one.RunIDs(); len(ids) != 0 {
		t.Error("起動回の記録を引き継いだ")
	}
	if one.Seed != source.Seed || !slices.Equal(one.Tags, source.Tags) {
		t.Errorf("シード値かタグが違う: %+v", one)
	}
	f.Must("start", "copy-1", "fresh")
	if block := e2e.Exec(t, "copy-1", "getblock"); block != "gold" {
		t.Errorf("複製先のブロック = %q", block)
	}
	for _, name := range []string{"copy-1", "fresh"} {
		if history := e2e.Exec(t, name, "history"); history != "once" {
			t.Errorf("%s の初回コマンドの履歴 = %q", name, history)
		}
	}
	if properties := e2e.ReadFile(t, filepath.Join(one.DataDir(), "server.properties")); strings.Count(properties, "server-port=") != 1 {
		t.Errorf("server.properties の項目が重なっている:\n%s", properties)
	}
}

func TestRestoreVersionMismatch(t *testing.T) {
	f := testutil.NewFleet(t)
	f.Must("create", "a")
	f.Must("start", "a")
	f.Must("stop", "a")
	f.Must("backup", "create", "a")
	f.Must("remove", "a", "--yes")
	f.Must("create", "a", "--set", "version=26.4")
	f.Fails("版か種類が違います", "backup", "restore", "a", "--yes")
	f.Must("backup", "restore", "a", "--yes", "--force")
}
