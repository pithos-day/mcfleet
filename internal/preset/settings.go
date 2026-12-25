// Package preset は、プリセットの検証、継承の解決、読み込みを行う。
package preset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/pithos-day/mcfleet/internal/schema"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// Kind はプリセットの種類。フォルダ名も兼ねる。
type Kind string

const (
	KindServer Kind = "server"
	KindLog    Kind = "log"
)

func (k Kind) Label() string {
	if k == KindServer {
		return "サーバー用"
	}
	return "ログ用"
}

// Scalar は server.properties やゲームルールの値。文字列、整数、小数、真偽値のどれか。
type Scalar struct{ value any }

func (s Scalar) String() string {
	if number, ok := s.value.(float64); ok {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	return fmt.Sprint(s.value)
}

func (s Scalar) MarshalJSON() ([]byte, error) { return json.Marshal(s.value) }

func (s *Scalar) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&s.value); err != nil {
		return err
	}
	number, ok := s.value.(json.Number)
	if !ok {
		return nil
	}
	if integer, err := number.Int64(); err == nil {
		s.value = integer
		return nil
	}
	float, err := number.Float64()
	s.value = float
	return err
}

func (s Scalar) MarshalTOML() ([]byte, error) {
	// 単独の値は書き出せないので、表に包んで書き出し、値の部分だけを取り出す
	var buffer bytes.Buffer
	if err := toml.NewEncoder(&buffer).Encode(map[string]any{"v": s.value}); err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(bytes.TrimSpace(buffer.Bytes()), []byte("v = ")), nil
}

// Server は、継承・既定値・上書きをすべて解決した後の、サーバー用の設定。
type Server struct {
	Description string `json:"description" toml:"description"`
	Version     string `json:"version" toml:"version"`
	Loader      string `json:"loader" toml:"loader"`
	// Build は Paper のビルド番号。0 は最新を表し、作成時に実際の番号へ固定する。
	Build int `json:"build,omitempty" toml:"build,omitzero"`
	// Plugins は、plugins/ に入れる jar の場所。
	Plugins        []string          `json:"plugins,omitempty" toml:"plugins,omitempty"`
	JavaArgs       []string          `json:"java_args" toml:"java_args"`
	StopTimeoutSec int               `json:"stop_timeout_sec" toml:"stop_timeout_sec"`
	Memory         Memory            `json:"memory" toml:"memory"`
	Restart        Restart           `json:"restart" toml:"restart"`
	World          World             `json:"world" toml:"world,omitempty"`
	Properties     map[string]Scalar `json:"properties" toml:"properties"`
	GameRules      map[string]Scalar `json:"gamerules" toml:"gamerules"`
	// Files は、サーバーの作業フォルダに入れるファイル。「入れる場所 → 元のファイルかフォルダ」の対応。
	Files   map[string]string `json:"files,omitempty" toml:"files,omitempty"`
	Players Players           `json:"players" toml:"players,omitempty"`
	Init    Init              `json:"init" toml:"init"`
}

type Memory struct {
	Min string `json:"min" toml:"min"`
	Max string `json:"max" toml:"max"`
}

const (
	LoaderVanilla = "vanilla"
	LoaderPaper   = "paper"
)

const (
	RestartNo        = "no"
	RestartOnFailure = "on-failure"
)

type Restart struct {
	Policy     string `json:"policy" toml:"policy"`
	MaxRetries int    `json:"max_retries,omitempty" toml:"max_retries,omitzero"`
}

// World の Seed と From は、どちらか一方だけを指定できる。
type World struct {
	Seed string `json:"seed,omitempty" toml:"seed,omitempty"`
	From string `json:"from,omitempty" toml:"from,omitempty"`
}

// Players は、サーバーに最初から登録しておくプレイヤー。
type Players struct {
	Whitelist []Player   `json:"whitelist,omitempty" toml:"whitelist,omitempty"`
	Ops       []Operator `json:"ops,omitempty" toml:"ops,omitempty"`
}

func (p Players) Empty() bool { return len(p.Whitelist) == 0 && len(p.Ops) == 0 }

type Player struct {
	Name string `json:"name" toml:"name"`
	UUID string `json:"uuid" toml:"uuid"`
}

type Operator struct {
	Name                string `json:"name" toml:"name"`
	UUID                string `json:"uuid" toml:"uuid"`
	Level               int    `json:"level" toml:"level"`
	BypassesPlayerLimit bool   `json:"bypasses_player_limit" toml:"bypasses_player_limit"`
}

type Init struct {
	Commands []string `json:"commands" toml:"commands"`
}

// Log は、すべて解決した後のログ用の設定。
type Log struct {
	Description string    `json:"description" toml:"description"`
	Events      Events    `json:"events" toml:"events"`
	Privacy     Privacy   `json:"privacy" toml:"privacy"`
	Samples     Samples   `json:"samples" toml:"samples"`
	Stats       Stats     `json:"stats" toml:"stats"`
	Retention   Retention `json:"retention" toml:"retention"`
	Metrics     []Metric  `json:"metrics,omitempty" toml:"metrics,omitempty"`
}

type Events struct {
	JoinLeave    bool `json:"join_leave" toml:"join_leave"`
	Deaths       bool `json:"deaths" toml:"deaths"`
	Advancements bool `json:"advancements" toml:"advancements"`
	Chat         bool `json:"chat" toml:"chat"`
}

type Privacy struct {
	IP bool `json:"ip" toml:"ip"`
}

type Samples struct {
	IntervalSec int      `json:"interval_sec" toml:"interval_sec"`
	Fields      []string `json:"fields" toml:"fields"`
}

type Stats struct {
	Enabled bool `json:"enabled" toml:"enabled"`
}

type Retention struct {
	KeepRuns int `json:"keep_runs" toml:"keep_runs"`
}

type Metric struct {
	Name   string   `json:"name" toml:"name"`
	Label  string   `json:"label,omitempty" toml:"label,omitempty"`
	Source string   `json:"source" toml:"source"`
	Keys   []string `json:"keys" toml:"keys"`
	Agg    string   `json:"agg" toml:"agg"`
}

func defaultServer() Server {
	return Server{
		Version:        "latest",
		Loader:         LoaderVanilla,
		JavaArgs:       []string{},
		StopTimeoutSec: 60,
		Memory:         Memory{Min: "1G", Max: "3G"},
		Restart:        Restart{Policy: RestartNo},
		Properties:     map[string]Scalar{},
		GameRules:      map[string]Scalar{},
		Init:           Init{Commands: []string{}},
	}
}

func defaultLog() Log {
	return Log{
		Events:  Events{JoinLeave: true, Deaths: true, Advancements: true},
		Samples: Samples{IntervalSec: 10, Fields: []string{"position", "health", "food", "xp"}},
		Stats:   Stats{Enabled: true},
	}
}

// managedProperties は mcfleet が値を決めるので、プリセットには書けない項目。
var managedProperties = map[string]bool{
	"server-ip":                 true,
	"server-port":               true,
	"enable-rcon":               true,
	"broadcast-rcon-to-ops":     true,
	"level-name":                true,
	"level-seed":                true,
	"enable-query":              true,
	"management-server-enabled": true,
}

var (
	namePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	versionPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]*$`)
	propertyPattern = regexp.MustCompile(`^[a-z0-9.-]+$`)
	secretPattern   = regexp.MustCompile(`password|secret`)
	gameRulePattern = regexp.MustCompile(`^([a-z0-9_.-]+:)?[a-z0-9_]+$`)
	playerPattern   = regexp.MustCompile(`^\S{1,64}$`)
	uuidPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	metricPattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	heapPattern     = regexp.MustCompile(`^-Xm[sx]`)
)

var presetName = schema.Match(namePattern, "英数字で始まる、英数字と - _ だけの64文字以内で指定してください")

var serverShape = schema.Shape{
	"description": schema.String,
	"extends":     presetName,
	"log_preset":  presetName,
	"version":     schema.Match(versionPattern, `"26.4.1" のような版の名前で指定してください`),
	"loader":      schema.OneOf(LoaderVanilla, LoaderPaper),
	"build":       build,
	"plugins":     schema.List(pluginPath),
	"files":       schema.Map(checkFileTarget, sourcePath),
	"memory":      schema.Sub(schema.Shape{"min": size, "max": size}),
	"java_args": schema.List(func(value any) (any, error) {
		text, ok := value.(string)
		if !ok {
			return nil, errors.New("文字列で指定してください")
		}
		if heapPattern.MatchString(text) {
			return nil, errors.New("メモリは memory で指定してください")
		}
		return text, nil
	}),
	"stop_timeout_sec": schema.Int(1, 86400),
	"restart": schema.Sub(schema.Shape{
		"policy":      schema.OneOf(RestartNo, RestartOnFailure),
		"max_retries": schema.Int(1, 100),
	}),
	"world":      schema.Sub(schema.Shape{"seed": seed, "from": sourcePath}),
	"properties": schema.Map(CheckProperty, scalar),
	"gamerules":  schema.Map(checkGameRule, gameRuleValue),
	"players":    schema.Sub(schema.Shape{"whitelist": schema.List(player), "ops": schema.List(operator)}),
	"init":       schema.Sub(schema.Shape{"commands": schema.List(command)}),
}

var logShape = schema.Shape{
	"description": schema.String,
	"extends":     presetName,
	"events": schema.Sub(schema.Shape{
		"join_leave": schema.Bool, "deaths": schema.Bool, "advancements": schema.Bool, "chat": schema.Bool,
	}),
	"privacy": schema.Sub(schema.Shape{"ip": schema.Bool}),
	"samples": schema.Sub(schema.Shape{
		"interval_sec": schema.Int(0, 86400),
		"fields":       schema.List(schema.OneOf("position", "health", "food", "xp", "inventory")),
	}),
	"stats":     schema.Sub(schema.Shape{"enabled": schema.Bool}),
	"retention": schema.Sub(schema.Shape{"keep_runs": schema.AtLeast(0)}),
	"metrics":   schema.List(metric),
}

func size(value any) (any, error) {
	text, _ := value.(string)
	_, err := sys.ParseSize(text)
	return text, err
}

// seed は、server.properties の level-seed と同じく、空ならランダムを表す。
// 継承元のシード値を打ち消すときにも使う。
func seed(value any) (any, error) {
	switch value := value.(type) {
	case int64:
		return strconv.FormatInt(value, 10), nil
	case string:
		text := strings.TrimSpace(value)
		if !strings.ContainsAny(text, "\r\n") {
			return text, nil
		}
	}
	return nil, errors.New("1行の文字列か整数で指定してください（空ならランダム）")
}

func build(value any) (any, error) {
	if value == "latest" {
		return int64(0), nil
	}
	if number, ok := value.(int64); ok && number >= 1 {
		return number, nil
	}
	return nil, errors.New(`1 以上の整数か "latest" で指定してください`)
}

func pluginPath(value any) (any, error) {
	path, err := sourcePath(value)
	if err == nil && !strings.HasSuffix(path.(string), ".jar") {
		err = errors.New("プラグインの .jar ファイルを指定してください")
	}
	return path, err
}

// reservedFiles は、mcfleet かほかの項目が中身を決めるので、files では入れられない場所。
var reservedFiles = map[string]string{
	"server.properties": "[properties] で指定してください",
	"whitelist.json":    "[players] で指定してください",
	"ops.json":          "[players] で指定してください",
	"world":             "world.from で指定してください",
	"eula.txt":          "mcfleet が管理するファイルです",
	"logs":              "サーバーが書き込むフォルダです",
}

func checkFileTarget(target string) error {
	if !filepath.IsLocal(target) || filepath.Clean(target) != target || target == "." {
		return errors.New("サーバーの作業フォルダからの相対パスで指定してください（例: config/paper-global.yml）")
	}
	top, _, _ := strings.Cut(target, "/")
	if reason, ok := reservedFiles[top]; ok {
		return errors.New(reason)
	}
	return nil
}

// sourcePath は、取り込む元のファイルやフォルダの場所。どこから実行しても同じ意味になる書き方だけを許す。
func sourcePath(value any) (any, error) {
	text, _ := value.(string)
	if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "~/") {
		return nil, errors.New("絶対パスか ~/ で始まるパスで指定してください")
	}
	return text, nil
}

func scalar(value any) (any, error) {
	switch value := value.(type) {
	case string, bool, int64:
		return value, nil
	case float64:
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			return value, nil
		}
	}
	return nil, errors.New("文字列、数値、true / false のどれかで指定してください")
}

// CheckProperty は、プリセットに書ける server.properties の項目かどうかを確かめる。
func CheckProperty(key string) error {
	switch {
	case managedProperties[key] || strings.HasPrefix(key, "rcon."):
		return errors.New("mcfleet が管理する項目なので指定できません")
	case secretPattern.MatchString(key):
		return errors.New("パスワード類はプリセットに書けません")
	case !propertyPattern.MatchString(key):
		return errors.New("server.properties の項目名として正しくありません")
	}
	return nil
}

func checkGameRule(key string) error {
	if !gameRulePattern.MatchString(key) {
		return errors.New("keep_inventory のような、小文字と _ の形式で指定してください")
	}
	return nil
}

func gameRuleValue(value any) (any, error) {
	switch value.(type) {
	case bool, int64:
		return value, nil
	}
	return nil, errors.New("true / false か整数で指定してください")
}

func command(value any) (any, error) {
	text, _ := value.(string)
	if strings.TrimSpace(text) == "" || strings.ContainsAny(text, "\r\n") {
		return nil, errors.New("1行の空でない文字列で指定してください")
	}
	return text, nil
}

var metricShape = schema.Shape{
	"name":   schema.Match(metricPattern, "英字で始まる英数字と _ で指定してください"),
	"label":  schema.String,
	"source": schema.OneOf("stats", "events", "samples"),
	"keys":   schema.List(schema.String),
	"agg":    schema.OneOf("sum", "count", "avg", "min", "max"),
}

func metric(value any) (any, error) {
	return withRequired(metricShape, value, "name", "source", "keys", "agg")
}

var playerShape = schema.Shape{
	"name": schema.Match(playerPattern, "プレイヤー名を指定してください"),
	"uuid": schema.Match(uuidPattern, "069a79f4-44e9-4726-a5be-fca90e38aaf5 のような形式で指定してください"),
}

func player(value any) (any, error) { return withRequired(playerShape, value, "name", "uuid") }

var operatorShape = schema.Shape{
	"name":                  playerShape["name"],
	"uuid":                  playerShape["uuid"],
	"level":                 schema.Int(0, 4),
	"bypasses_player_limit": schema.Bool,
}

func operator(value any) (any, error) {
	checked, err := withRequired(operatorShape, value, "name", "uuid")
	if err != nil {
		return nil, err
	}
	// level がない ops.json の項目を、サーバーは最高の権限とみなす
	return schema.Merge(schema.Table{"level": int64(4)}, checked.(schema.Table)), nil
}

func withRequired(shape schema.Shape, value any, required ...string) (any, error) {
	checked, err := schema.Sub(shape)(value)
	if err != nil {
		return nil, err
	}
	for _, key := range required {
		if _, ok := checked.(schema.Table)[key]; !ok {
			return nil, schema.In(key, errors.New("必須の項目です"))
		}
	}
	return checked, nil
}

// RecordingWarnings は、ゲーム側の設定が原因で、ログ用プリセットが求める記録を取れない組み合わせを返す。
func RecordingWarnings(server Server, log Log) []string {
	off := func(rule string) bool {
		return server.GameRules[rule].value == false || server.GameRules["minecraft:"+rule].value == false
	}
	var warnings []string
	if log.Events.Deaths && off("show_death_messages") {
		warnings = append(warnings, "ゲームルール show_death_messages が false なので、死亡（deaths）を記録できません")
	}
	if log.Events.Advancements && off("show_advancement_messages") {
		warnings = append(warnings, "ゲームルール show_advancement_messages が false なので、進捗（advancements）を記録できません")
	}
	return warnings
}

// ToTOML は設定を TOML で書き出す。
func ToTOML(value any) (string, error) {
	var buffer bytes.Buffer
	encoder := toml.NewEncoder(&buffer)
	encoder.Indent = ""
	err := encoder.Encode(value)
	return buffer.String(), err
}
