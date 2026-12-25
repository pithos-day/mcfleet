// Package mcversion は、サーバー本体の取得と、それを動かす Java の選択を行う。
package mcversion

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

const (
	manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"
	userAgent   = "minecraft-server-manager/1.0"
)

var errNotFound = errors.New("見つかりません（HTTP 404）")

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

// download は、取得するファイルと、それを確かめるための値。
type download struct {
	url  string
	size int64
	hash string // 16進数
	// algorithm は hash の種類。バニラは SHA-1、Paper は SHA-256 で配られている。
	algorithm string
}

const (
	sha1Name   = "SHA-1"
	sha256Name = "SHA-256"
)

// 対応しているサーバーの種類。
const (
	Vanilla = "vanilla"
	Paper   = "paper"
)

// Target は、動かすサーバー本体を1つに決める値の組。
type Target struct {
	Loader  string
	Version string // Minecraft の版。Resolve の前は latest のことがある
	Build   int    // Paper のビルド番号。Resolve の前は 0（最新）のことがある
}

// ID は jars の下のフォルダ名になる。
func (t Target) ID() string {
	if t.Loader == Paper {
		return fmt.Sprintf("paper-%s-%d", t.Version, t.Build)
	}
	return t.Version
}

// String は表示用の名前を返す。
func (t Target) String() string {
	if t.Loader == Paper {
		return fmt.Sprintf("Paper %s ビルド %d", t.Version, t.Build)
	}
	return "Minecraft " + t.Version
}

// Installed は jars/<ID>/version.json に残す情報。
type Installed struct {
	ID          string    `json:"id"`
	Loader      string    `json:"loader"`
	Version     string    `json:"version"`
	Build       int       `json:"build,omitempty"`
	Channel     string    `json:"channel"` // バニラは release や snapshot、Paper は STABLE や BETA
	JavaMajor   int       `json:"javaMajor"`
	Hash        string    `json:"hash"`
	Size        int64     `json:"size"`
	InstalledAt time.Time `json:"installedAt"`
}

func (i Installed) Target() Target { return Target{i.Loader, i.Version, i.Build} }

// LibraryDir は、展開したライブラリの置き場所を返す。
// Paper はビルドごとに中身の違う本体を同じ名前で展開するので、ビルドごとに分ける。
func (i Installed) LibraryDir() string {
	if i.Loader == Paper {
		return filepath.Join(versionDir(i.ID), "bundler")
	}
	return sys.BundlerDir()
}

// marker は、展開が済んだことを示すファイル。
func (i Installed) marker() string {
	if i.Loader == Paper {
		return filepath.Join(i.LibraryDir(), ".extracted")
	}
	return extractedMarker(i.ID)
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
	request.Header.Set("User-Agent", userAgent)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("接続できません: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s: %w", url, errNotFound)
		}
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

// Resolve は、latest や省略されたビルドを、実際の版とビルドに直す。
func Resolve(ctx context.Context, target Target) (Target, error) {
	if target.Loader == Paper {
		return resolvePaper(ctx, target)
	}
	if target.Version != "latest" {
		return target, nil
	}
	manifest, err := FetchManifest(ctx)
	target.Version = manifest.Latest.Release
	return target, err
}

// Find は取得済みの版の情報を返す。
func Find(id string) (Installed, bool) {
	var installed Installed
	if !sys.Exists(JarPath(id)) {
		return installed, false
	}
	err := sys.ReadJSON(filepath.Join(versionDir(id), "version.json"), &installed)
	if installed.Loader == "" { // Paper に対応する前の記録
		installed.Loader, installed.Version = Vanilla, id
	}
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
		return cmp.Or(
			cmp.Compare(b.Loader, a.Loader), // vanilla を先に並べる
			slices.Compare(versionNumbers(b.Version), versionNumbers(a.Version)),
			cmp.Compare(b.Build, a.Build),
		)
	})
	return versions, nil
}

// fetchFile は、大きさとハッシュ値を確かめ終わるまで、path には何も置かない。
func fetchFile(ctx context.Context, source download, path string) (err error) {
	response, err := get(ctx, source.url)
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
	if source.algorithm == sha256Name {
		hash = sha256.New()
	}
	size, err := io.Copy(io.MultiWriter(file, hash), response.Body)
	if err != nil {
		return fmt.Errorf("%s のダウンロードが途中で切れました: %w", source.url, err)
	}
	if size != source.size {
		return fmt.Errorf("%s の大きさが違います（期待 %d、実際 %d）", source.url, source.size, size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != source.hash {
		return fmt.Errorf("%s の %s が違います（期待 %s、実際 %s）", source.url, source.algorithm, source.hash, sum)
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// vanillaRelease は、バニラの本体の取得元を調べる。
func vanillaRelease(ctx context.Context, target Target) (Installed, download, error) {
	manifest, err := FetchManifest(ctx)
	if err != nil {
		return Installed{}, download{}, err
	}
	index := slices.IndexFunc(manifest.Versions, func(entry ManifestEntry) bool { return entry.ID == target.Version })
	if index < 0 {
		return Installed{}, download{}, fmt.Errorf(`版 "%s" が見つかりません（version list --remote で一覧を表示）`, target.Version)
	}
	var detail struct {
		Downloads struct {
			Server *struct {
				URL, SHA1 string
				Size      int64
			}
		}
		JavaVersion struct{ MajorVersion int }
	}
	entry := manifest.Versions[index]
	if err := getJSON(ctx, entry.URL, &detail); err != nil {
		return Installed{}, download{}, err
	}
	server := detail.Downloads.Server
	if server == nil {
		return Installed{}, download{}, fmt.Errorf(`版 "%s" には、サーバー本体の配布がありません`, target.Version)
	}
	installed := Installed{Channel: entry.Type, JavaMajor: max(detail.JavaVersion.MajorVersion, 8)} // 古い版には javaVersion がない
	return installed, download{server.URL, server.Size, server.SHA1, sha1Name}, nil
}

func install(ctx context.Context, target Target, progress Progress) (Installed, error) {
	release := vanillaRelease
	if target.Loader == Paper {
		release = paperRelease
	}
	installed, source, err := release(ctx, target)
	if err != nil {
		return installed, err
	}
	id := target.ID()
	installed.ID, installed.Loader, installed.Version, installed.Build = id, target.Loader, target.Version, target.Build
	installed.Hash, installed.Size, installed.InstalledAt = source.hash, source.size, time.Now()
	progress("%s のサーバー本体を取得しています（%s）", target, sys.FormatBytes(source.size))
	if err := os.MkdirAll(versionDir(id), 0o755); err != nil {
		return installed, err
	}
	if err := fetchFile(ctx, source, JarPath(id)); err != nil {
		return installed, err
	}
	return installed, sys.WriteJSON(filepath.Join(versionDir(id), "version.json"), installed, 0o644)
}

// extractOption は、サーバーを起動せず、ライブラリの展開だけをして終わらせる指定を返す。
// 展開の仕組みを持たない本体では空を返す。
func extractOption(version Installed) (string, error) {
	if version.Loader == Paper {
		return "-Dpaperclip.patchonly=true", nil
	}
	data, err := os.ReadFile(JarPath(version.ID))
	// 1.18 より前の本体は展開の仕組みを持たず、実行するとサーバーが起動してしまう
	if err != nil || !bytes.Contains(data, []byte("net/minecraft/bundler/Main.class")) {
		return "", err
	}
	return "-DbundlerMainClass=", nil
}

// extract は、ライブラリを LibraryDir に展開する。Paper では、バニラの本体の取得と書き換えも行われる。
func extract(ctx context.Context, version Installed, cfg config.Config, progress Progress) error {
	option, err := extractOption(version)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(version.marker()), 0o755); err != nil {
		return err
	}
	if option != "" {
		java, err := SelectJava(cfg, version.JavaMajor)
		if err != nil {
			return err
		}
		progress("%s のライブラリを展開しています", version.Target())
		cmd := exec.CommandContext(ctx, java.Path, option, "-DbundlerRepoDir="+version.LibraryDir(), "-jar", JarPath(version.ID))
		cmd.Dir = version.LibraryDir()
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("サーバー本体 %s の展開に失敗しました: %w\n%s", version.ID, err, output)
		}
	}
	return sys.WriteFileAtomic(version.marker(), []byte(version.Hash+"\n"), 0o644)
}

// Ensure は、本体の取得とライブラリの展開を済ませる。済んでいれば何もしない。
// ライブラリは版をまたいで共有するので、版にかかわらず1つずつ行う。
func Ensure(ctx context.Context, target Target, cfg config.Config, progress Progress) (Installed, error) {
	version, ok := Find(target.ID())
	if ok && sys.Exists(version.marker()) {
		return version, nil
	}
	lock, err := sys.WaitLock(ctx, "versions", func() {
		progress("ほかの処理がサーバー本体を準備しています。終わるのを待っています")
	})
	if err != nil {
		return Installed{}, err
	}
	defer lock.Release()
	if version, ok = Find(target.ID()); !ok {
		if version, err = install(ctx, target, progress); err != nil {
			return version, err
		}
	}
	if sys.Exists(version.marker()) {
		return version, nil
	}
	return version, extract(ctx, version, cfg, progress)
}

// Remove は本体を消す。ほかの版と共有しているかもしれないライブラリは残す。
func Remove(ctx context.Context, id string) error {
	return sys.WithLock(ctx, "versions", func() error {
		for _, path := range []string{
			extractedMarker(id), filepath.Join(sys.BundlerDir(), "versions", id), versionDir(id), // Paper の分は最後の1つに含まれる
		} {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
		return nil
	})
}
