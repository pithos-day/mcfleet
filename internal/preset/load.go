package preset

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pithos-day/mcfleet/internal/log4mc"
	"github.com/pithos-day/mcfleet/internal/mcversion"
	"github.com/pithos-day/mcfleet/internal/schema"
	"github.com/pithos-day/mcfleet/internal/sys"
	"github.com/pithos-day/mcfleet/presets"
)

const (
	DefaultServer = "default"
	DefaultLog    = "standard"
)

// Entry は一覧に出すプリセット1枚。
type Entry struct {
	Kind    Kind   `json:"kind"`
	Name    string `json:"name"`
	Builtin bool   `json:"builtin"`
	Path    string `json:"path"`
}

// UserDir は利用者のプリセットを置くフォルダ。
func UserDir(kind Kind) string { return filepath.Join(sys.ConfigDir(), "presets", string(kind)) }

func CheckName(name string) error {
	_, err := presetName(name)
	return schema.In(name, err)
}

// List は種類ごとの一覧を返す。同じ名前なら、利用者のプリセットを組み込みより優先する。
func List(kind Kind) ([]Entry, error) {
	entries := map[string]Entry{}
	builtin, err := fs.Glob(presets.FS, string(kind)+"/*.toml")
	if err != nil {
		return nil, err
	}
	user, err := filepath.Glob(filepath.Join(UserDir(kind), "*.toml"))
	if err != nil {
		return nil, err
	}
	for i, path := range append(builtin, user...) {
		name := strings.TrimSuffix(filepath.Base(path), ".toml")
		isBuiltin := i < len(builtin)
		if isBuiltin {
			path = "組み込み:" + path
		}
		entries[name] = Entry{Kind: kind, Name: name, Builtin: isBuiltin, Path: path}
	}
	return slices.SortedFunc(maps.Values(entries), func(a, b Entry) int { return cmp.Compare(a.Name, b.Name) }), nil
}

// read はプリセット1枚の中身と、エラーに示すパスを返す。
func read(kind Kind, name string) (text, path string, err error) {
	if err := CheckName(name); err != nil {
		return "", "", err
	}
	path = filepath.Join(UserDir(kind), name+".toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		builtin := string(kind) + "/" + name + ".toml"
		if data, err = presets.FS.ReadFile(builtin); err == nil {
			return string(data), "組み込み:" + builtin, nil
		}
		return "", "", fmt.Errorf(`%sプリセット "%s" がありません（探した場所: %s）`, kind.Label(), name, UserDir(kind))
	}
	return string(data), path, err
}

// checkLayer は、プリセット1枚か --set の1組を検証する。ここでは継承や既定値を考えない。
func checkLayer(kind Kind, table schema.Table, source string) (schema.Table, error) {
	shape := serverShape
	if kind == KindLog {
		shape = logShape
	}
	valid, err := schema.Validate(table, shape, source)
	if err != nil {
		return nil, err
	}
	world, _ := valid["world"].(schema.Table)
	if world["seed"] != nil && world["from"] != nil {
		return nil, fmt.Errorf("%s: world: seed と from は同時に指定できません", source)
	}
	return valid, nil
}

// mergeLayers は、優先順位の低い層から順に合成する。
// seed と from は排他なので、上の層がどちらかを指定したら、下の層のもう一方は消す。
func mergeLayers(layers ...schema.Table) schema.Table {
	merged := schema.Table{}
	for _, layer := range layers {
		merged = schema.Merge(merged, layer)
		over, _ := layer["world"].(schema.Table)
		world, _ := merged["world"].(schema.Table)
		if over["seed"] != nil {
			delete(world, "from")
		}
		if over["from"] != nil {
			delete(world, "seed")
		}
	}
	return merged
}

// loadLayer は継承元まで合成した層を返す。既定値はまだ入っていない。
func loadLayer(kind Kind, name string) (merged schema.Table, path string, err error) {
	var chain []string
	var layers []schema.Table
	referrer := ""
	for next := name; next != ""; {
		if slices.Contains(chain, next) {
			return nil, "", fmt.Errorf("%s継承が循環しています（%s）", referrer, strings.Join(append(chain, next), " → "))
		}
		chain = append(chain, next)
		text, file, err := read(kind, next)
		if err != nil {
			return nil, "", fmt.Errorf("%s%w", referrer, err)
		}
		table, err := schema.Parse(text, file)
		if err != nil {
			return nil, "", err
		}
		layer, err := checkLayer(kind, table, file)
		if err != nil {
			return nil, "", err
		}
		if path == "" {
			path = file
		}
		layers = append(layers, layer)
		referrer = file + ": extends: "
		next, _ = layer["extends"].(string)
	}
	description := layers[0]["description"]
	slices.Reverse(layers)
	merged = mergeLayers(layers...)
	delete(merged, "extends")
	// 説明は継承しない。継承元の説明が、差分だけを書いたプリセットの説明に見えてしまうため
	delete(merged, "description")
	if description != nil {
		merged["description"] = description
	}
	return merged, path, nil
}

// LoadServer はサーバー用プリセットを解決し、使うべきログ用プリセットの名前も返す。
func LoadServer(name string, overrides schema.Table) (Server, string, error) {
	layer, path, err := loadLayer(KindServer, name)
	if err != nil {
		return Server{}, "", err
	}
	return resolveServer(mergeLayers(layer, overrides), path)
}

// resolveServer は、合成が済んだ層に既定値を足す。
func resolveServer(layer schema.Table, path string) (Server, string, error) {
	settings := defaultServer()
	layer = schema.Merge(layer, nil) // 呼び出し元の表を書き換えない
	logPreset, ok := layer["log_preset"].(string)
	if !ok {
		logPreset = DefaultLog
	}
	delete(layer, "log_preset")
	if err := schema.Decode(layer, &settings); err != nil {
		return settings, "", fmt.Errorf("%s: %w", path, err)
	}
	if settings.HeapMin() > settings.HeapMax() {
		return settings, "", fmt.Errorf("%s: memory: min（%s）は max（%s）以下で指定してください", path, settings.Memory.Min, settings.Memory.Max)
	}
	if settings.Loader != mcversion.Paper && (settings.Build != 0 || len(settings.Plugins) > 0 || settings.Log4mc != "") {
		return settings, "", fmt.Errorf(`%s: loader: build、plugins、log4mc は、loader が "paper" のときだけ使えます`, path)
	}
	jars := map[string]string{}
	for _, plugin := range settings.Plugins {
		name := filepath.Base(plugin)
		if other, ok := jars[name]; ok {
			return settings, "", fmt.Errorf("%s: plugins: 同じファイル名の jar は入れられません（%s と %s）", path, other, plugin)
		}
		jars[name] = plugin
		if settings.Log4mc != "" && log4mc.IsJar(name) {
			return settings, "", fmt.Errorf("%s: plugins: %s: log4mc は二重に入れられません。自分で用意した jar を使うなら、log4mc = false も指定してください", path, plugin)
		}
	}
	switch {
	case settings.Restart.Policy == RestartNo:
		settings.Restart.MaxRetries = 0
	case settings.Restart.MaxRetries == 0:
		return settings, "", fmt.Errorf(`%s: restart.max_retries: policy が "on-failure" のときは必須です`, path)
	}
	return settings, logPreset, nil
}

// HeapMin と HeapMax は検証済みの値を読むので、失敗しない。
func (s Server) HeapMin() int64 { bytes, _ := sys.ParseSize(s.Memory.Min); return bytes }
func (s Server) HeapMax() int64 { bytes, _ := sys.ParseSize(s.Memory.Max); return bytes }

func LoadLog(name string) (Log, error) {
	settings := defaultLog()
	layer, path, err := loadLayer(KindLog, name)
	if err != nil {
		return settings, err
	}
	if err := schema.Decode(layer, &settings); err != nil {
		return settings, fmt.Errorf("%s: %w", path, err)
	}
	return settings, nil
}

// textKeys は、数字に見えても文字列として扱う項目（version=26.4 など）。
var textKeys = []string{"description", "version", "log_preset", "loader", "world.seed"}

// ParseOverrides は `--set キー=値` を1つの層にまとめる。
func ParseOverrides(entries []string) (schema.Table, error) {
	merged := schema.Table{}
	for _, entry := range entries {
		key, text, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--set %s: キー=値 の形で指定してください", entry)
		}
		if key == "extends" {
			return nil, fmt.Errorf("--set %s: extends は指定できません", entry)
		}
		var layer schema.Table
		// server.properties の項目名には . が入りうるので、最初の . だけで区切る
		if group, item, nested := strings.Cut(key, "."); nested {
			layer = schema.Table{group: schema.Table{item: overrideValue(key, text)}}
		} else {
			layer = schema.Table{key: overrideValue(key, text)}
		}
		layer, err := checkLayer(KindServer, layer, "--set "+entry)
		if err != nil {
			return nil, err
		}
		merged = schema.Merge(merged, layer)
	}
	// seed と from のような、組み合わせの誤りもここで見つける
	return checkLayer(KindServer, merged, "--set")
}

func overrideValue(key, text string) any {
	if slices.Contains(textKeys, key) {
		return text
	}
	table, err := schema.Parse("v = "+text, "--set")
	if err != nil || len(table) != 1 {
		return text // TOML の値として読めないものは、引用符を省いた文字列とみなす
	}
	switch value := table["v"].(type) {
	case string, bool, int64, float64, []any, schema.Table:
		return value
	}
	return text // 日付など、プリセットでは使わない型
}

// Compose は、読み取った設定に上書きを重ねて検証し、プリセットとして書き出す TOML を返す。
func Compose(layer, overrides schema.Table, source string) (string, error) {
	layer, err := checkLayer(KindServer, layer, source)
	if err != nil {
		return "", err
	}
	layer = mergeLayers(layer, overrides)
	if _, _, err := resolveServer(layer, source); err != nil {
		return "", err
	}
	return ToTOML(layer)
}
