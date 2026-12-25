// Package mcversion は、サーバー本体の取得と、それを動かす Java の選択を行う。
package mcversion

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/sys"
)

const manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

type Manifest struct {
	Latest struct {
		Release string `json:"release"`
	} `json:"latest"`
	Versions []ManifestEntry `json:"versions"`
}

type ManifestEntry struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	URL         string    `json:"url"`
	ReleaseTime time.Time `json:"releaseTime"`
}

type download struct {
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64  `json:"size"`
}

// Installed は jars/<版>/version.json に残す情報。
type Installed struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	JavaMajor   int       `json:"javaMajor"`
	SHA1        string    `json:"sha1"`
	Size        int64     `json:"size"`
	InstalledAt time.Time `json:"installedAt"`
}

// Progress は途中経過の表示先。
type Progress func(format string, args ...any)

func versionDir(id string) string      { return filepath.Join(sys.JarsDir(), id) }
func JarPath(id string) string         { return filepath.Join(versionDir(id), "server.jar") }
func extractedMarker(id string) string { return filepath.Join(sys.BundlerDir(), ".extracted", id) }

func get(ctx context.Context, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("接続できません: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("%s を取得できません（HTTP %d）", url, response.StatusCode)
	}
	return response, nil
}

func getJSON(ctx context.Context, url string, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := get(ctx, url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(value); err != nil {
		return fmt.Errorf("%s を読めません: %w", url, err)
	}
	return nil
}

func FetchManifest(ctx context.Context) (Manifest, error) {
	url := os.Getenv("MCFLEET_MANIFEST_URL") // 自動テストでは、手元の HTTP サーバーに差し替える
	if url == "" {
		url = manifestURL
	}
	var manifest Manifest
	err := getJSON(ctx, url, &manifest)
	return manifest, err
}

// Resolve は latest を、最新の正式版の名前に直す。
func Resolve(ctx context.Context, version string) (string, error) {
	if version != "latest" {
		return version, nil
	}
	manifest, err := FetchManifest(ctx)
	return manifest.Latest.Release, err
}

// Find は取得済みの版の情報を返す。
func Find(id string) (Installed, bool) {
	var installed Installed
	if !sys.Exists(JarPath(id)) {
		return installed, false
	}
	err := sys.ReadJSON(filepath.Join(versionDir(id), "version.json"), &installed)
	return installed, err == nil
}

// List は取得済みの版を、新しい順に返す。
func List() ([]Installed, error) {
	ids, err := sys.ListDirs(sys.JarsDir())
	if err != nil {
		return nil, err
	}
	var versions []Installed
	for _, id := range ids {
		if version, ok := Find(id); ok {
			versions = append(versions, version)
		}
	}
	slices.SortStableFunc(versions, func(a, b Installed) int {
		return slices.Compare(versionNumbers(b.ID), versionNumbers(a.ID))
	})
	return versions, nil
}

// fetchFile は、大きさと SHA-1 を確かめ終わるまで、path には何も置かない。
func fetchFile(ctx context.Context, source download, path string) (err error) {
	response, err := get(ctx, source.URL)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	temp := sys.TempSibling(path)
	file, err := os.Create(temp)
	if err != nil {
		return err
	}
	defer func() {
		file.Close()
		if err != nil {
			os.Remove(temp)
		}
	}()
	hash := sha1.New()
	size, err := io.Copy(io.MultiWriter(file, hash), response.Body)
	if err != nil {
		return fmt.Errorf("%s のダウンロードが途中で切れました: %w", source.URL, err)
	}
	if size != source.Size {
		return fmt.Errorf("%s の大きさが違います（期待 %d、実際 %d）", source.URL, source.Size, size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != source.SHA1 {
		return fmt.Errorf("%s の SHA-1 が違います（期待 %s、実際 %s）", source.URL, source.SHA1, sum)
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func install(ctx context.Context, id string, progress Progress) (Installed, error) {
	manifest, err := FetchManifest(ctx)
	if err != nil {
		return Installed{}, err
	}
	index := slices.IndexFunc(manifest.Versions, func(entry ManifestEntry) bool { return entry.ID == id })
	if index < 0 {
		return Installed{}, fmt.Errorf(`版 "%s" が見つかりません（version list --remote で一覧を表示）`, id)
	}
	var detail struct {
		Downloads   struct{ Server *download }
		JavaVersion struct{ MajorVersion int }
	}
	entry := manifest.Versions[index]
	if err := getJSON(ctx, entry.URL, &detail); err != nil {
		return Installed{}, err
	}
	server := detail.Downloads.Server
	if server == nil {
		return Installed{}, fmt.Errorf(`版 "%s" には、サーバー本体の配布がありません`, id)
	}
	progress("Minecraft %s のサーバー本体を取得しています（%s）", id, sys.FormatBytes(server.Size))
	if err := os.MkdirAll(versionDir(id), 0o755); err != nil {
		return Installed{}, err
	}
	if err := fetchFile(ctx, *server, JarPath(id)); err != nil {
		return Installed{}, err
	}
	installed := Installed{
		ID: id, Type: entry.Type, SHA1: server.SHA1, Size: server.Size, InstalledAt: time.Now(),
		JavaMajor: max(detail.JavaVersion.MajorVersion, 8), // 古い版には javaVersion がない
	}
	return installed, sys.WriteJSON(filepath.Join(versionDir(id), "version.json"), installed, 0o644)
}

// extract はライブラリを共有フォルダに展開する。
// bundlerMainClass を空にすると、展開だけをしてサーバーは起動せずに終わる。
func extract(ctx context.Context, version Installed, cfg config.Config, progress Progress) error {
	jar := JarPath(version.ID)
	data, err := os.ReadFile(jar)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(extractedMarker(version.ID)), 0o755); err != nil {
		return err
	}
	// 1.18 より前の本体は展開の仕組みを持たず、実行するとサーバーが起動してしまう
	if bytes.Contains(data, []byte("net/minecraft/bundler/Main.class")) {
		java, err := SelectJava(cfg, version.JavaMajor)
		if err != nil {
			return err
		}
		progress("Minecraft %s のライブラリを展開しています", version.ID)
		cmd := exec.CommandContext(ctx, java.Path,
			"-DbundlerMainClass=", "-DbundlerRepoDir="+sys.BundlerDir(), "-jar", jar)
		cmd.Dir = sys.BundlerDir()
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("サーバー本体 %s の展開に失敗しました: %w\n%s", version.ID, err, output)
		}
	}
	return sys.WriteFileAtomic(extractedMarker(version.ID), []byte(version.SHA1+"\n"), 0o644)
}

func ready(id string) (Installed, bool) {
	version, ok := Find(id)
	return version, ok && sys.Exists(extractedMarker(id))
}

// Ensure は、本体の取得とライブラリの展開を済ませる。済んでいれば何もしない。
// ライブラリは版をまたいで共有するので、版にかかわらず1つずつ行う。
func Ensure(ctx context.Context, id string, cfg config.Config, progress Progress) (Installed, error) {
	if version, ok := ready(id); ok {
		return version, nil
	}
	lock, err := sys.WaitLock(ctx, "versions", func() {
		progress("ほかの処理がサーバー本体を準備しています。終わるのを待っています")
	})
	if err != nil {
		return Installed{}, err
	}
	defer lock.Release()
	version, ok := Find(id)
	if !ok {
		if version, err = install(ctx, id, progress); err != nil {
			return version, err
		}
	}
	if sys.Exists(extractedMarker(id)) {
		return version, nil
	}
	return version, extract(ctx, version, cfg, progress)
}

// Remove は本体を消す。ほかの版と共有しているかもしれないライブラリは残す。
func Remove(ctx context.Context, id string) error {
	return sys.WithLock(ctx, "versions", func() error {
		for _, path := range []string{
			extractedMarker(id), filepath.Join(sys.BundlerDir(), "versions", id), versionDir(id),
		} {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
		return nil
	})
}
