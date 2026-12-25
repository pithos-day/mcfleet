package mcversion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/download"
)

const paperURL = "https://fill.papermc.io/v3/projects/paper"

func paperAPI(path string) string {
	// 自動テストでは、手元の HTTP サーバーに差し替える
	return cmp.Or(os.Getenv("MCFLEET_PAPER_URL"), paperURL) + path
}

// PaperVersion は、Paper が配布している Minecraft の版。
type PaperVersion struct {
	ID        string
	Supported bool
	JavaMajor int
	Builds    []int
}

type paperVersionJSON struct {
	Version struct {
		ID      string
		Support struct{ Status string }
		Java    struct {
			Version struct{ Minimum int }
		}
	}
	Builds []int
}

func (v paperVersionJSON) convert() PaperVersion {
	return PaperVersion{
		ID: v.Version.ID, Supported: v.Version.Support.Status == "SUPPORTED",
		JavaMajor: v.Version.Java.Version.Minimum, Builds: v.Builds,
	}
}

// PreRelease は、リリース候補など、正式版より前の版かどうかを返す。
func (v PaperVersion) PreRelease() bool { return strings.Contains(v.ID, "-") }

// FetchPaperVersions は、Paper が配布している版を新しい順に返す。
func FetchPaperVersions(ctx context.Context) ([]PaperVersion, error) {
	var answer struct{ Versions []paperVersionJSON }
	if err := download.JSON(ctx, paperAPI("/versions"), &answer); err != nil {
		return nil, err
	}
	versions := make([]PaperVersion, len(answer.Versions))
	for i, version := range answer.Versions {
		versions[i] = version.convert()
	}
	return versions, nil
}

func resolvePaper(ctx context.Context, target Target) (Target, error) {
	if target.Version != "latest" && target.Build != 0 {
		return target, nil
	}
	versions, err := FetchPaperVersions(ctx)
	if err != nil {
		return target, err
	}
	index := slices.IndexFunc(versions, func(version PaperVersion) bool {
		if len(version.Builds) == 0 {
			return false
		}
		return version.ID == target.Version || target.Version == "latest" && !version.PreRelease()
	})
	if index < 0 {
		return target, fmt.Errorf(`版 "%s" は Paper にありません（version list --remote --loader paper で一覧を表示）`, target.Version)
	}
	target.Version = versions[index].ID
	if target.Build == 0 {
		target.Build = slices.Max(versions[index].Builds)
	}
	return target, nil
}

// paperRelease は、Paper の本体の取得元を調べる。
func paperRelease(ctx context.Context, target Target) (Installed, download.File, error) {
	path := "/versions/" + target.Version
	var version paperVersionJSON
	var build struct {
		Channel   string
		Downloads map[string]struct {
			URL       string
			Size      int64
			Checksums struct{ SHA256 string }
		}
	}
	err := download.JSON(ctx, paperAPI(path), &version)
	if err == nil {
		err = download.JSON(ctx, paperAPI(fmt.Sprintf("%s/builds/%d", path, target.Build)), &build)
	}
	if errors.Is(err, download.ErrNotFound) {
		return Installed{}, download.File{}, fmt.Errorf("%s は配布されていません（version list --remote --loader paper で一覧を表示）", target)
	}
	if err != nil {
		return Installed{}, download.File{}, err
	}
	file, ok := build.Downloads["server:default"]
	if !ok || file.Checksums.SHA256 == "" {
		return Installed{}, download.File{}, fmt.Errorf("%s には、サーバー本体の配布がありません", target)
	}
	installed := Installed{Channel: build.Channel, JavaMajor: max(version.convert().JavaMajor, 8)}
	return installed, download.File{URL: file.URL, Size: file.Size, Hash: file.Checksums.SHA256, Algorithm: download.SHA256}, nil
}
