package mcversion

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/sys"
)

type Java struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Major   int    `json:"major"`
}

var (
	releasePattern = regexp.MustCompile(`(?m)^JAVA_VERSION="([^"]+)"`)
	outputPattern  = regexp.MustCompile(`version "([^"]+)"`)
	numberPattern  = regexp.MustCompile(`[0-9]+`)
)

func versionNumbers(version string) []int {
	var numbers []int
	for _, text := range numberPattern.FindAllString(version, -1) {
		number, _ := strconv.Atoi(text)
		numbers = append(numbers, number)
	}
	// 8 までは 1.8.0 のような形をしている
	if len(numbers) > 1 && numbers[0] == 1 {
		return numbers[1:]
	}
	return numbers
}

func inspectJava(home string) (Java, bool) {
	path := filepath.Join(home, "bin", "java")
	if !sys.Exists(path) {
		return Java{}, false
	}
	release, _ := os.ReadFile(filepath.Join(home, "release"))
	match := releasePattern.FindSubmatch(release)
	if match == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		output, _ := exec.CommandContext(ctx, path, "-version").CombinedOutput()
		match = outputPattern.FindSubmatch(output)
	}
	if match == nil {
		return Java{}, false
	}
	java := Java{Path: path, Version: string(match[1])}
	numbers := versionNumbers(java.Version)
	if len(numbers) == 0 {
		return Java{}, false
	}
	java.Major = numbers[0]
	return java, true
}

func javaHomes(cfg config.Config) []string {
	var homes []string
	for _, dir := range cfg.Java.Search {
		dir = sys.ExpandHome(dir)
		homes = append(homes, dir)
		entries, _ := os.ReadDir(dir) // 既定の探索先は、存在しないことも多い
		for _, entry := range entries {
			homes = append(homes, filepath.Join(dir, entry.Name()))
		}
	}
	if home := os.Getenv("JAVA_HOME"); home != "" {
		homes = append(homes, home)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if java, err := filepath.EvalSymlinks(filepath.Join(dir, "java")); err == nil {
			homes = append(homes, filepath.Dir(filepath.Dir(java)))
		}
	}
	var unique []string
	for _, home := range homes {
		if real, err := filepath.EvalSymlinks(home); err == nil && !slices.Contains(unique, real) {
			unique = append(unique, real)
		}
	}
	return unique
}

// FindJavas は、見つかった Java を古い版から順に返す。同じメジャーバージョンの中では新しい順。
func FindJavas(cfg config.Config) []Java {
	var javas []Java
	for _, home := range javaHomes(cfg) {
		if java, ok := inspectJava(home); ok {
			javas = append(javas, java)
		}
	}
	slices.SortStableFunc(javas, func(a, b Java) int {
		return cmp.Or(
			cmp.Compare(a.Major, b.Major),
			slices.Compare(versionNumbers(b.Version), versionNumbers(a.Version)),
		)
	})
	return javas
}

// SelectJava は、必要な版以上のうち、いちばん近い版を選ぶ。
func SelectJava(cfg config.Config, major int) (Java, error) {
	javas := FindJavas(cfg)
	found := "なし"
	for i, java := range javas {
		if java.Major >= major {
			return java, nil
		}
		if i == 0 {
			found = ""
		}
		found += fmt.Sprintf("\n    %s（%s）", java.Version, java.Path)
	}
	return Java{}, fmt.Errorf(`Java %d 以上が見つかりません
  見つかった Java: %s
  探した場所: %s
  config.toml の [java] search で、探す場所を追加できます`,
		major, found, strings.Join(append(slices.Clone(cfg.Java.Search), "JAVA_HOME", "PATH"), "、"))
}
