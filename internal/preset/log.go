package preset

import (
	"errors"
	"fmt"
	"maps"
	"regexp"

	"github.com/pithos-day/mcfleet/internal/schema"
)

// Log は、すべて解決した後のログ用の設定。記録そのものは、Paper のプラグイン log4mc が行う。
type Log struct {
	Description string `json:"description" toml:"description"`
	// Spectators は、スペクテイターの行動や動きも記録するかどうか。
	Spectators bool `json:"spectators" toml:"spectators"`
	// Events は、出来事の種類ごとに記録するかどうか。項目名は log4mc の設定と同じ。
	Events    map[string]bool `json:"events" toml:"events"`
	Privacy   Privacy         `json:"privacy" toml:"privacy"`
	Samples   Samples         `json:"samples" toml:"samples"`
	Tracks    Tracks          `json:"tracks" toml:"tracks"`
	Totals    Totals          `json:"totals" toml:"totals"`
	Load      Load            `json:"load" toml:"load"`
	Retention Retention       `json:"retention" toml:"retention"`
	Metrics   []Metric        `json:"metrics,omitempty" toml:"metrics,omitempty"`
}

type Privacy struct {
	IP bool `json:"ip" toml:"ip"`
}

type Samples struct {
	IntervalSec int      `json:"interval_sec" toml:"interval_sec"`
	Fields      []string `json:"fields" toml:"fields"`
}

type Tracks struct {
	IntervalTicks int `json:"interval_ticks" toml:"interval_ticks"`
}

type Totals struct {
	IntervalSec int `json:"interval_sec" toml:"interval_sec"`
}

// Load は、サーバーの負荷の記録。
type Load struct {
	IntervalSec int `json:"interval_sec" toml:"interval_sec"`
}

type Retention struct {
	KeepRuns int `json:"keep_runs" toml:"keep_runs"`
}

// 集計項目の元になる記録。
const (
	SourceEvents  = "events"
	SourceSamples = "samples"
	SourceTotals  = "totals"
)

// 集計のしかた。
const (
	AggCount = "count"
	AggSum   = "sum"
	AggAvg   = "avg"
	AggMin   = "min"
	AggMax   = "max"
)

// Metric は集計項目1つの定義。
type Metric struct {
	Name   string `json:"name" toml:"name"`
	Label  string `json:"label,omitempty" toml:"label,omitempty"`
	Source string `json:"source" toml:"source"`
	// Type は、数える出来事の種類。Source が events のときだけ使う。
	Type string `json:"type,omitempty" toml:"type,omitempty"`
	// Field は、合計や平均に使う項目。`block.type` のように . でたどる。
	Field string `json:"field,omitempty" toml:"field,omitempty"`
	// Where は、項目の値がどれかに一致する行だけを使う。Exclude は、一致する行を除く。
	Where   map[string][]Scalar `json:"where,omitempty" toml:"where,omitempty"`
	Exclude map[string][]Scalar `json:"exclude,omitempty" toml:"exclude,omitempty"`
	Agg     string              `json:"agg" toml:"agg"`
	// Unit は表示の単位。組み込みの項目だけが使う。
	Unit string `json:"-" toml:"-"`
}

// 表示の単位。
const (
	UnitTicks       = "ticks"
	UnitCentimeters = "cm"
)

// 名前を指して使う、組み込みの集計項目。
const (
	MetricPlayTime = "play_time" // 1時間あたりの値の計算にも使う
	MetricDeaths   = "deaths"
)

// BuiltinMetrics は、いつも使える集計項目。表示する順に並べる。
var BuiltinMetrics = []Metric{
	{Name: MetricPlayTime, Label: "プレイ時間", Source: SourceTotals, Field: "playTicks", Agg: AggSum, Unit: UnitTicks},
	{Name: MetricDeaths, Label: "死亡", Source: SourceEvents, Type: "death", Agg: AggCount},
	{Name: "blocks_broken", Label: "採掘", Source: SourceEvents, Type: "block_break", Agg: AggCount},
	{Name: "blocks_placed", Label: "設置", Source: SourceEvents, Type: "block_place", Agg: AggCount},
	// かまどの取り出しと取引も craft として記録されるので、作成だけを数える
	{Name: "crafted", Label: "作成", Source: SourceEvents, Type: "craft", Field: "count", Agg: AggSum,
		Exclude: map[string][]Scalar{"via": {{"furnace"}, {"blast_furnace"}, {"smoker"}, {"merchant"}}}},
	{Name: "mob_kills", Label: "モブ討伐", Source: SourceEvents, Type: "kill", Agg: AggCount,
		Exclude: map[string][]Scalar{"victim.type": {{"minecraft:player"}}}},
	{Name: "player_kills", Label: "プレイヤー討伐", Source: SourceEvents, Type: "kill", Agg: AggCount,
		Where: map[string][]Scalar{"victim.type": {{"minecraft:player"}}}},
	{Name: "distance", Label: "移動距離", Source: SourceTotals, Field: "distanceCm", Agg: AggSum, Unit: UnitCentimeters},
	{Name: "damage_taken", Label: "被ダメージ", Source: SourceTotals, Field: "damageTaken", Agg: AggSum},
	{Name: "damage_dealt", Label: "与ダメージ", Source: SourceTotals, Field: "damageDealt", Agg: AggSum},
	{Name: "advancements", Label: "進捗", Source: SourceEvents, Type: "advancement", Agg: AggCount,
		Where: map[string][]Scalar{"announced": {{true}}}}, // レシピの解放などは数えない
	{Name: "health_avg", Label: "体力の平均", Source: SourceSamples, Field: "health", Agg: AggAvg},
	{Name: "health_min", Label: "体力の最小", Source: SourceSamples, Field: "health", Agg: AggMin},
	{Name: "food_avg", Label: "満腹度の平均", Source: SourceSamples, Field: "food", Agg: AggAvg},
	{Name: "food_min", Label: "満腹度の最小", Source: SourceSamples, Field: "food", Agg: AggMin},
}

// eventDefaults は、出来事の種類と、記録するかどうかの既定値。
// 参加と退出（session）は集計に必ず要るので、選べる項目には含めない。
var eventDefaults = map[string]bool{
	"death": true, "advancement": true, "chat": false,
	"block_break": true, "block_break_abort": true, "block_place": true,
	"explosion": true, "block_burn": true, "entity_block_break": true,
	"craft": true, "consume": true, "kill": true,
	"damage": true, "mob_target": true, "effect": true,
	"gamemode_change": true, "teleport": true, "world_change": true, "respawn": true,
	"enchant": true, "anvil": true, "grindstone": true, "attack": true, "shoot": true, "interact": true,
	"item_pickup": true, "item_drop": true, "inventory_change": true, "container": true,
	"mark": true, "activity": true,
}

// SelectableEvent は、記録するかどうかを設定で選べる項目名かどうかを返す。
func SelectableEvent(name string) bool { _, ok := eventDefaults[name]; return ok }

// EventSetting は、出来事の種類（container_open など）が、どの設定で記録されるかを返す。
func EventSetting(eventType string) string {
	switch eventType {
	case "container_open", "container_close", "container_change":
		return "container"
	case "mob_target_end":
		return "mob_target"
	case "effect_end":
		return "effect"
	}
	return eventType
}

func defaultLog() Log {
	return Log{
		Events:  maps.Clone(eventDefaults),
		Samples: Samples{IntervalSec: 10, Fields: []string{"position", "health", "food", "xp", "environment"}},
		Tracks:  Tracks{IntervalTicks: 4},
		Totals:  Totals{IntervalSec: 60},
		Load:    Load{IntervalSec: 10},
	}
}

var logShape = schema.Shape{
	"description": schema.String,
	"extends":     presetName,
	"spectators":  schema.Bool,
	"events":      schema.Sub(eventShape()),
	"privacy":     schema.Sub(schema.Shape{"ip": schema.Bool}),
	"samples": schema.Sub(schema.Shape{
		"interval_sec": schema.Int(0, 86400),
		"fields":       schema.List(schema.OneOf("position", "health", "food", "xp", "environment", "inventory")),
	}),
	"tracks":    schema.Sub(schema.Shape{"interval_ticks": schema.Int(0, 72000)}),
	"totals":    schema.Sub(schema.Shape{"interval_sec": schema.Int(0, 86400)}),
	"load":      schema.Sub(schema.Shape{"interval_sec": schema.Int(0, 86400)}),
	"retention": schema.Sub(schema.Shape{"keep_runs": schema.AtLeast(0)}),
	"metrics":   schema.List(metric),
}

func eventShape() schema.Shape {
	shape := schema.Shape{}
	for name := range eventDefaults {
		shape[name] = schema.Bool
	}
	return shape
}

var (
	metricPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	fieldPattern  = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)
)

const fieldMessage = "block.type のように、英数字と _ を . でつないで指定してください"

var metricShape = schema.Shape{
	"name":    schema.Match(metricPattern, "英字で始まる英数字と _ で指定してください"),
	"label":   schema.String,
	"source":  schema.OneOf(SourceEvents, SourceSamples, SourceTotals),
	"type":    schema.Match(metricPattern, "block_break のような、出来事の種類を指定してください"),
	"field":   schema.Match(fieldPattern, fieldMessage),
	"where":   schema.Map(checkField, conditionValues),
	"exclude": schema.Map(checkField, conditionValues),
	"agg":     schema.OneOf(AggCount, AggSum, AggAvg, AggMin, AggMax),
}

func checkField(field string) error {
	if !fieldPattern.MatchString(field) {
		return errors.New(fieldMessage)
	}
	return nil
}

// conditionValues は、値1つでも配列でも書けるようにし、配列にそろえる。
func conditionValues(value any) (any, error) {
	if _, ok := value.([]any); !ok {
		value = []any{value}
	}
	return schema.List(scalar)(value)
}

func metric(value any) (any, error) {
	checked, err := withRequired(metricShape, value, "name", "source", "agg")
	if err != nil {
		return nil, err
	}
	m := checked.(schema.Table)
	for _, builtin := range BuiltinMetrics {
		if m["name"] == builtin.Name {
			return nil, schema.In("name", fmt.Errorf(`"%s" は組み込みの項目なので、別の名前にしてください`, builtin.Name))
		}
	}
	switch {
	case m["source"] == SourceEvents && m["type"] == nil:
		return nil, schema.In("type", errors.New("必須の項目です（source が events のとき）"))
	case m["source"] != SourceEvents && m["type"] != nil:
		return nil, schema.In("type", errors.New("source が events のときだけ使えます"))
	case m["agg"] != AggCount && m["field"] == nil:
		return nil, schema.In("field", errors.New("agg が count でないときは必須です"))
	case m["source"] == SourceTotals && m["agg"] == AggCount:
		return nil, schema.In("agg", errors.New("source が totals のときは count を使えません"))
	case m["source"] == SourceTotals && (m["where"] != nil || m["exclude"] != nil):
		return nil, errors.New("source が totals のときは where と exclude を使えません")
	}
	return m, nil
}
