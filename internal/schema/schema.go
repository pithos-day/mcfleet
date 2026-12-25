// Package schema は、TOML から読んだ値を検証し、合成する。
// 誤りがあれば、どのファイルのどの項目かを示すエラーを返す。
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type Table = map[string]any

// Rule は値を検証し、必要なら形をそろえた値を返す。
type Rule func(value any) (any, error)

// Shape は表の項目名と規則の対応。
type Shape map[string]Rule

// fieldError は、誤りのあった項目までの道筋を持つエラー。
type fieldError struct {
	path []string
	err  error
}

func (e *fieldError) Error() string { return strings.Join(e.path, ".") + ": " + e.err.Error() }
func (e *fieldError) Unwrap() error { return e.err }

// In は、エラーに項目名を付け足す。
func In(key string, err error) error {
	if err == nil {
		return nil
	}
	var field *fieldError
	if errors.As(err, &field) {
		return &fieldError{append([]string{key}, field.path...), field.err}
	}
	return &fieldError{[]string{key}, err}
}

// Parse は TOML を読む。source はエラーに示すファイル名。
func Parse(text, source string) (Table, error) {
	table := Table{}
	if _, err := toml.Decode(text, &table); err != nil {
		var parse toml.ParseError
		if errors.As(err, &parse) {
			return nil, fmt.Errorf("%s: TOML として読めません（%d行目）: %s", source, parse.Position.Line, parse.Message)
		}
		return nil, fmt.Errorf("%s: TOML として読めません: %w", source, err)
	}
	return table, nil
}

// Validate は表全体を検証する。source はエラーに示すファイル名。
func Validate(table Table, shape Shape, source string) (Table, error) {
	valid, err := shape.check(table)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	return valid, nil
}

func (s Shape) check(value any) (Table, error) {
	table, ok := value.(Table)
	if !ok {
		return nil, errors.New("表（[...]）で指定してください")
	}
	valid := Table{}
	// 誤りが複数あっても、いつも同じものを報告する
	for _, key := range slices.Sorted(maps.Keys(table)) {
		rule, ok := s[key]
		if !ok {
			return nil, In(key, errors.New("未知の項目です"))
		}
		checked, err := rule(table[key])
		if err != nil {
			return nil, In(key, err)
		}
		valid[key] = checked
	}
	return valid, nil
}

// Sub は入れ子の表の規則。
func Sub(shape Shape) Rule {
	return func(value any) (any, error) { return shape.check(value) }
}

func String(value any) (any, error) {
	if _, ok := value.(string); !ok {
		return nil, errors.New("文字列で指定してください")
	}
	return value, nil
}

func Bool(value any) (any, error) {
	if _, ok := value.(bool); !ok {
		return nil, errors.New("true か false で指定してください")
	}
	return value, nil
}

func Int(min, max int64) Rule {
	return func(value any) (any, error) {
		number, ok := value.(int64)
		if !ok {
			return nil, errors.New("整数で指定してください")
		}
		if number < min || number > max {
			limit := fmt.Sprintf("%d 以上 %d 以下", min, max)
			if max == math.MaxInt64 {
				limit = fmt.Sprintf("%d 以上", min)
			}
			return nil, fmt.Errorf("%sで指定してください（指定された値: %d）", limit, number)
		}
		return number, nil
	}
}

func AtLeast(min int64) Rule { return Int(min, math.MaxInt64) }

func OneOf(choices ...string) Rule {
	return func(value any) (any, error) {
		if text, ok := value.(string); ok && slices.Contains(choices, text) {
			return text, nil
		}
		return nil, fmt.Errorf(`"%s" のどれかで指定してください`, strings.Join(choices, `" / "`))
	}
}

// Match は、正規表現に合う文字列だけを通す。message は合わないときのエラー文。
func Match(pattern *regexp.Regexp, message string) Rule {
	return func(value any) (any, error) {
		if text, ok := value.(string); ok && pattern.MatchString(text) {
			return text, nil
		}
		return nil, errors.New(message)
	}
}

func List(item Rule) Rule {
	return func(value any) (any, error) {
		var items []any
		switch value := value.(type) {
		case []any:
			items = value
		case []Table: // [[...]] の形
			for _, table := range value {
				items = append(items, table)
			}
		default:
			return nil, errors.New("配列で指定してください")
		}
		valid := make([]any, len(items))
		for i, entry := range items {
			checked, err := item(entry)
			if err != nil {
				return nil, In(fmt.Sprint(i+1), err)
			}
			valid[i] = checked
		}
		return valid, nil
	}
}

// Map は、項目名を自由に決められる表の規則。
func Map(checkKey func(key string) error, item Rule) Rule {
	return func(value any) (any, error) {
		table, ok := value.(Table)
		if !ok {
			return nil, errors.New("表（[...]）で指定してください")
		}
		valid := Table{}
		for _, key := range slices.Sorted(maps.Keys(table)) {
			if err := checkKey(key); err != nil {
				return nil, In(key, err)
			}
			checked, err := item(table[key])
			if err != nil {
				return nil, In(key, err)
			}
			valid[key] = checked
		}
		return valid, nil
	}
}

// Merge は2つの表を合成した、新しい表を返す。
// 表は項目ごとに合成し、配列とそれ以外の値は override で丸ごと置き換える。
func Merge(base, override Table) Table {
	merged := Table{}
	for _, layer := range []Table{base, override} {
		for key, value := range layer {
			if table, ok := value.(Table); ok {
				current, _ := merged[key].(Table)
				value = Merge(current, table)
			}
			merged[key] = value
		}
	}
	return merged
}

// Decode は検証済みの表を構造体に写す。書かれていない項目は、target の元の値を残す。
func Decode(table Table, target any) error {
	data, err := json.Marshal(table)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}
