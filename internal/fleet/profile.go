package fleet

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/schema"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Profile は、mcfleet で作っていないサーバーから読み取った、プリセット1枚分の設定。
type Profile struct {
	Layer schema.Table
	// Notes は、取り込めなかったものなど、利用者に伝えること。
	Notes []string
}

// ReadProfile は、サーバーのフォルダから設定を読み取る。元のフォルダは変更しない。
func ReadProfile(dir string) (Profile, error) {
	var profile Profile
	properties, err := server.ReadProperties(filepath.Join(dir, "server.properties"))
	if errors.Is(err, fs.ErrNotExist) {
		return profile, fmt.Errorf("%s はサーバーのフォルダではありません（server.properties がありません）", dir)
	}
	if err != nil {
		return profile, err
	}
	note := func(format string, args ...any) { profile.Notes = append(profile.Notes, fmt.Sprintf(format, args...)) }

	kept := schema.Table{}
	for key, value := range properties {
		// 空の値は「指定なし」と同じ。ポートや管理用の項目は mcfleet が決めるか、使わない
		if (value != "" || key == "motd") && preset.CheckProperty(key) == nil &&
			key != "query.port" && key != "log-ips" && !strings.HasPrefix(key, "management-server-") {
			kept[key] = propertyValue(value)
		}
	}
	profile.Layer = schema.Table{"description": filepath.Base(dir) + " から取り込んだ設定", "properties": kept}
	if seed := properties["level-seed"]; seed != "" {
		profile.Layer["world"] = schema.Table{"seed": seed}
		note("シード値 %s も取り込みました。別の地形にするときは、create に --set world.seed=<値> を付けてください（値を空にするとランダム）", seed)
	}

	if jar, ok := findServerJar(dir); ok {
		profile.Layer["version"] = jar.version
		if jar.paper {
			readPaper(dir, profile.Layer, note)
		}
	} else {
		note("サーバー本体が見つからないか、種類が分からないので、バニラの最新版を使います。Paper なら --set loader=paper を付けてください")
	}
	if memory := scriptMemory(dir); memory != nil {
		profile.Layer["memory"] = memory
	} else {
		note("メモリの設定が見つからないので、既定値を使います")
	}
	players, err := server.ReadPlayers(dir)
	if err != nil {
		return profile, err
	}
	if !players.Empty() {
		table, err := playersTable(players)
		if err != nil {
			return profile, err
		}
		profile.Layer["players"] = table
	}
	note("ゲームルールはワールドの中にあるので、取り込んでいません")
	return profile, nil
}

func propertyValue(text string) any {
	if text == "true" || text == "false" {
		return text == "true"
	}
	if number, err := strconv.ParseInt(text, 10, 64); err == nil && strconv.FormatInt(number, 10) == text {
		return number
	}
	return text
}

// playersTable は、構造体を検証にかけられる表に直す。
func playersTable(players preset.Players) (schema.Table, error) {
	text, err := preset.ToTOML(players)
	if err != nil {
		return nil, err
	}
	return schema.Parse(text, "whitelist.json / ops.json")
}

type serverJar struct {
	version string
	paper   bool
}

// findServerJar は、フォルダの直下にあるサーバー本体を調べる。
// server.jar を優先し、なければ、本体と分かる jar が1つだけのときにそれを使う。
func findServerJar(dir string) (serverJar, bool) {
	if jar, err := inspectJar(filepath.Join(dir, "server.jar")); err == nil {
		return jar, true
	}
	var found []serverJar
	paths, _ := filepath.Glob(filepath.Join(dir, "*.jar")) // 誤りになるのは、パターンの形が悪いときだけ
	for _, path := range paths {
		if jar, err := inspectJar(path); err == nil {
			found = append(found, jar)
		}
	}
	if len(found) != 1 {
		return serverJar{}, false
	}
	return found[0], true
}

func inspectJar(path string) (serverJar, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return serverJar{}, err
	}
	defer archive.Close()
	file, err := archive.Open("version.json")
	if err != nil {
		return serverJar{}, err
	}
	defer file.Close()
	var version struct{ ID string }
	if err := json.NewDecoder(file).Decode(&version); err != nil {
		return serverJar{}, err
	}
	if version.ID == "" {
		return serverJar{}, errors.New("版の名前がありません")
	}
	paper := slices.ContainsFunc(archive.File, func(file *zip.File) bool {
		return file.Name == "io/papermc/paperclip/Main.class"
	})
	return serverJar{version.ID, paper}, nil
}

// paperBuild は「26.4.1-90-2f41c8a (MC: 26.4.1)」のような文字列から、ビルド番号を取り出す。
var paperBuild = regexp.MustCompile(`^[0-9.]+-([0-9]+)-`)

// paperConfigs は、サーバー全体の設定ファイルとフォルダ。
var paperConfigs = []string{"config", "bukkit.yml", "spigot.yml", "commands.yml", "permissions.yml"}

// readPaper は、Paper だけが持つ設定を layer に足す。
func readPaper(dir string, layer schema.Table, note func(string, ...any)) {
	layer["loader"] = mcversion.Paper
	var history struct{ CurrentVersion string }
	for _, path := range []string{".paper/version_history.json", "version_history.json"} {
		if sys.ReadJSON(filepath.Join(dir, path), &history) == nil {
			break
		}
	}
	if match := paperBuild.FindStringSubmatch(history.CurrentVersion); match != nil {
		build, _ := strconv.ParseInt(match[1], 10, 64)
		layer["build"] = build
	} else {
		note("Paper のビルド番号が分からないので、最新のビルドを使います")
	}

	var plugins []any
	jars, _ := filepath.Glob(filepath.Join(dir, "plugins", "*.jar"))
	for _, jar := range jars {
		if err := server.CheckPlugin(jar); err != nil {
			note("%s は取り込んでいません: %v", jar, err)
			continue
		}
		plugins = append(plugins, jar)
	}
	files := schema.Table{}
	for _, name := range paperConfigs {
		if path := filepath.Join(dir, name); sys.Exists(path) {
			files[name] = path
		}
	}
	if len(plugins) > 0 {
		layer["plugins"] = plugins
		note("プラグイン %d 個を取り込みました。プラグインごとの設定フォルダは入れていないので、必要なら [files] に足してください", len(plugins))
	}
	if len(files) > 0 {
		layer["files"] = files
	}
	if len(plugins)+len(files) > 0 {
		note("プラグインと設定ファイルは、元のフォルダの場所を記録しただけです。元を消すと、このプリセットからは作れなくなります")
	}
}

var heapOption = regexp.MustCompile(`-Xm([sx])([0-9]+[KMGkmg])\b`)

// scriptMemory は、起動用のシェルスクリプトから -Xms と -Xmx を探す。
// 上限の違うスクリプトが複数あれば、どれが正しいか分からないので使わない。
func scriptMemory(dir string) schema.Table {
	scripts, _ := filepath.Glob(filepath.Join(dir, "*.sh")) // 誤りになるのは、パターンの形が悪いときだけ
	found := map[string]string{}
	for _, script := range scripts {
		text, err := os.ReadFile(script)
		if err != nil {
			continue
		}
		for _, match := range heapOption.FindAllStringSubmatch(string(text), -1) {
			if old, ok := found[match[1]]; ok && old != match[2] {
				return nil
			}
			found[match[1]] = match[2]
		}
	}
	limit, ok := found["x"]
	if !ok {
		return nil
	}
	low, ok := found["s"]
	if !ok {
		low = limit
		if size, err := sys.ParseSize(limit); err == nil && size > 1<<30 {
			low = "1G"
		}
	}
	return schema.Table{"min": low, "max": limit}
}
