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
	"strconv"
	"strings"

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
			key != "query.port" && !strings.HasPrefix(key, "management-server-") {
			kept[key] = propertyValue(value)
		}
	}
	profile.Layer = schema.Table{"description": filepath.Base(dir) + " から取り込んだ設定", "properties": kept}
	if seed := properties["level-seed"]; seed != "" {
		profile.Layer["world"] = schema.Table{"seed": seed}
		note("シード値 %s も取り込みました。別の地形にするときは、create に --set world.seed=<値> を付けてください（値を空にするとランダム）", seed)
	}

	if version, err := jarVersion(filepath.Join(dir, "server.jar")); err == nil {
		profile.Layer["version"] = version
	} else {
		note("版が分からないので、最新版（latest）を使います")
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

// jarVersion は、サーバー本体に入っている版の名前を返す。
func jarVersion(path string) (string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	file, err := archive.Open("version.json")
	if err != nil {
		return "", err
	}
	defer file.Close()
	var version struct{ ID string }
	if err := json.NewDecoder(file).Decode(&version); err != nil {
		return "", err
	}
	if version.ID == "" {
		return "", errors.New("版の名前がありません")
	}
	return version.ID, nil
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
