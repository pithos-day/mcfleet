package testutil

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// テスト用の実行ファイルは、この環境変数によって CLI か代役の Java として振る舞う。
const (
	EnvCLI  = "MCFLEET_TEST_CLI"
	envJava = "MCFLEET_TEST_JAVA"
	// envLog4mc は、代役の log4mc を配る場所。
	envLog4mc = "MCFLEET_TEST_LOG4MC_URL"
)

// Dispatch は TestMain の先頭で呼ぶ。別の役を演じたときは戻らない。
func Dispatch(cli func(args []string) int) {
	useFakeLog4mc()
	switch {
	case os.Getenv(envJava) != "":
		FakeJava(os.Args[1:])
		os.Exit(0)
	case os.Getenv(EnvCLI) != "":
		os.Exit(cli(os.Args[1:]))
	}
}

const fakeJar = "fake net/minecraft/bundler/Main.class"

// Fleet は、使い捨ての保存先、代役の Java、代役の配布サイトの組。
type Fleet struct {
	t    *testing.T
	Root string
	// PortMin は、このテストだけが使うポートの範囲の先頭。
	PortMin int

	mu  sync.Mutex
	jar string
	// log4mc は、配布サイトが返す log4mc の jar。
	log4mc []byte
}

// ServeJar は、配布サイトが返す本体の中身を差し替える。空なら元に戻す。
func (f *Fleet) ServeJar(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.jar = body; body == "" {
		f.jar = fakeJar
	}
}

// ServeLog4mc は、配布サイトが返す log4mc の jar を差し替える。nil なら元に戻す。
func (f *Fleet) ServeLog4mc(body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.log4mc = body; body == nil {
		f.log4mc = FakeLog4mc()
	}
}

const portsPerFleet = 40

// reservePorts は、同時に動くほかのパッケージのテストと重ならないポートの範囲を選ぶ。
func reservePorts(t *testing.T) int {
	t.Helper()
	for block := range 50 {
		path := filepath.Join(os.TempDir(), fmt.Sprintf("mcfleet-test-ports-%d", block))
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			t.Cleanup(func() { file.Close() })
			return 26100 + block*portsPerFleet
		}
		file.Close()
	}
	t.Fatal("テストに使えるポートの範囲が空いていない")
	return 0
}

// NewFleet は環境変数を書き換えるので、t.Parallel を使うテストからは呼べない。
func NewFleet(t *testing.T) *Fleet {
	t.Helper()
	// ソケットのパスには長さの上限があるので、長くなる t.TempDir は使わない
	root, err := os.MkdirTemp("", "mcf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	f := &Fleet{t: t, Root: root, jar: fakeJar, log4mc: FakeLog4mc(), PortMin: reservePorts(t)}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	// Cleanup は登録と逆の順に動く。環境変数が元に戻り、フォルダが消える前に止める必要があるので、ここで登録する
	t.Cleanup(func() { killAll(t, root) })

	// race detector は終了時に1秒待つ。何度も CLI を起動するので、待たせない
	t.Setenv("GORACE", "atexit_sleep_ms=0")

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "jdks", "fake")
	f.WriteFile(filepath.Join(home, "release"), "JAVA_VERSION=\"25.0.1\"\n")
	java := filepath.Join(home, "bin", "java")
	f.WriteFile(java, fmt.Sprintf("#!/bin/sh\nexport %s=1\nexec '%s' \"$@\"\n", envJava, self))
	if err := os.Chmod(java, 0o755); err != nil {
		t.Fatal(err)
	}
	f.WriteConfig("")

	site := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(site.Close)
	t.Setenv("MCFLEET_MANIFEST_URL", site.URL+"/manifest.json")
	t.Setenv("MCFLEET_PAPER_URL", site.URL+"/paper")
	t.Setenv(envLog4mc, site.URL+"/log4mc")
	return f
}

// killAll は、失敗したテストが残したプロセスを終わらせる。監視プロセスで見つかったデータ競合も報告する。
func killAll(t *testing.T, root string) {
	if !strings.HasPrefix(sys.DataDir(), root+"/") {
		t.Fatalf("保存先がテスト用ではない: %s", sys.DataDir()) // 利用者のサーバーを止めないための確認
	}
	servers, err := server.LoadAll()
	if err != nil {
		t.Error(err)
	}
	for _, srv := range servers {
		if run, err := srv.LatestRun(); err == nil && run != nil {
			run.Supervisor.Signal(syscall.SIGKILL)
			if run.Process != nil {
				run.Process.Signal(syscall.SIGKILL)
			}
		}
		log, _ := os.ReadFile(srv.SupervisorLog())
		if strings.Contains(string(log), "DATA RACE") || strings.Contains(string(log), "panic:") || t.Failed() {
			t.Errorf("%s の supervisor.log:\n%s", srv.Name, log)
		}
	}
}

func (f *Fleet) serve(w http.ResponseWriter, r *http.Request) {
	base := "http://" + r.Host
	switch {
	case r.URL.Path == "/manifest.json":
		var versions []map[string]string
		for _, id := range []string{"26.4.1", "26.4"} {
			versions = append(versions, map[string]string{
				"id": id, "type": "release", "url": base + "/" + id + ".json", "releaseTime": "2026-12-17T14:36:40+00:00",
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"latest": map[string]string{"release": "26.4.1"}, "versions": versions})
	case r.URL.Path == "/log4mc/v0.2.0/log4mc.jar":
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Write(f.log4mc)
	case strings.HasPrefix(r.URL.Path, "/paper/"):
		servePaper(w, r, base)
	case strings.HasSuffix(r.URL.Path, ".json"):
		sum := sha1.Sum([]byte(fakeJar))
		server := map[string]any{"url": base + "/server.jar", "sha1": hex.EncodeToString(sum[:]), "size": len(fakeJar)}
		json.NewEncoder(w).Encode(map[string]any{
			"downloads": map[string]any{"server": server}, "javaVersion": map[string]int{"majorVersion": 25},
		})
	default:
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprint(w, f.jar)
	}
}

// servePaper は、PaperMC の配布 API の代役。26.4.1 のビルド 89 と 90 だけを配る。
func servePaper(w http.ResponseWriter, r *http.Request, base string) {
	version := func(id string, builds ...int) map[string]any {
		return map[string]any{
			"version": map[string]any{
				"id": id, "support": map[string]string{"status": "SUPPORTED"},
				"java": map[string]any{"version": map[string]int{"minimum": 25}},
			},
			"builds": builds,
		}
	}
	path := strings.TrimPrefix(r.URL.Path, "/paper/versions")
	switch path {
	case "":
		json.NewEncoder(w).Encode(map[string]any{"versions": []any{version("26.5-rc-1", 1), version("26.4.1", 89, 90)}})
	case "/26.4.1":
		json.NewEncoder(w).Encode(version("26.4.1", 89, 90))
	case "/26.4.1/builds/89", "/26.4.1/builds/90":
		sum := sha256.Sum256([]byte(fakeJar))
		json.NewEncoder(w).Encode(map[string]any{"channel": "BETA", "downloads": map[string]any{"server:default": map[string]any{
			"url": base + "/paper.jar", "size": len(fakeJar), "checksums": map[string]string{"sha256": hex.EncodeToString(sum[:])},
		}}})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fleet) WriteFile(path, text string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// WriteConfig は、テスト用の config.toml に extra を足して書く。
func (f *Fleet) WriteConfig(extra string) {
	f.t.Helper()
	f.WriteFile(sys.ConfigFile(), fmt.Sprintf("eula = true\nports = { min = %d, max = %d }\njava = { search = [%q] }\n%s",
		f.PortMin, f.PortMin+portsPerFleet-1, filepath.Join(f.Root, "jdks"), extra))
}

// Result は CLI を1回実行した結果。
type Result struct {
	Code           int
	Stdout, Stderr string
}

// Run は CLI を別プロセスで実行する。複数の goroutine から呼べる。
func (f *Fleet) Run(args ...string) Result {
	self, err := os.Executable()
	if err != nil {
		return Result{Code: -1, Stderr: err.Error()}
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(os.Environ(), EnvCLI+"=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if cmd.ProcessState == nil {
		return Result{Code: -1, Stderr: err.Error()}
	}
	return Result{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
}

// Must は、成功を確かめて標準出力を返す。
func (f *Fleet) Must(args ...string) string {
	f.t.Helper()
	result := f.Run(args...)
	if result.Code != 0 {
		f.t.Fatalf("mcfleet %s が %d で終わった:\n%s%s", strings.Join(args, " "), result.Code, result.Stdout, result.Stderr)
	}
	return result.Stdout
}

// JSON は、--json を付けて実行し、成功を確かめて結果を value に読む。
func (f *Fleet) JSON(value any, args ...string) {
	f.t.Helper()
	at := slices.Index(args, "--")
	if at < 0 {
		at = len(args)
	}
	output := f.Must(slices.Insert(slices.Clone(args), at, "--json")...)
	if err := json.Unmarshal([]byte(output), value); err != nil {
		f.t.Fatalf("%v の出力を JSON として読めない: %v\n%s", args, err, output)
	}
}

// Misuse は、使い方の誤りとして終了コード 2 で終わることと、標準エラーに want が含まれることを確かめる。
func (f *Fleet) Misuse(want string, args ...string) {
	f.t.Helper()
	if result := f.Run(args...); result.Code != 2 || !strings.Contains(result.Stderr, want) {
		f.t.Errorf("mcfleet %s が %d で終わった。期待は 2 と %q:\n%s", strings.Join(args, " "), result.Code, want, result.Stderr)
	}
}

// Fails は、失敗することと、標準エラーに want が含まれることを確かめる。
func (f *Fleet) Fails(want string, args ...string) {
	f.t.Helper()
	result := f.Run(args...)
	if result.Code == 0 {
		f.t.Errorf("mcfleet %s が成功した:\n%s", strings.Join(args, " "), result.Stdout)
	}
	if !strings.Contains(result.Stderr, want) {
		f.t.Errorf("mcfleet %s のエラーに %q が含まれない:\n%s", strings.Join(args, " "), want, result.Stderr)
	}
}
