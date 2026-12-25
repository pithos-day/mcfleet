package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// outcome は、複数台への操作の1台分の結果。
type outcome[T any] struct {
	Name   string
	Err    error
	Result T
}

// MarshalJSON は、Result の項目を name と ok に並べて出す。
func (o outcome[T]) MarshalJSON() ([]byte, error) {
	fields := map[string]any{}
	if o.Err != nil {
		fields["error"] = o.Err.Error()
	} else {
		data, err := json.Marshal(o.Result)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &fields); err != nil {
			return nil, err
		}
	}
	fields["name"], fields["ok"] = o.Name, o.Err == nil
	return json.Marshal(fields)
}

// runBatch は、1台が失敗しても残りを続ける。結果は names の順に返す。
func runBatch[T any](names []string, concurrency int, action func(name string) (T, error)) []outcome[T] {
	outcomes := make([]outcome[T], len(names))
	slots := make(chan struct{}, concurrency)
	var group sync.WaitGroup
	for i, name := range names {
		slots <- struct{}{}
		group.Go(func() {
			defer func() { <-slots }()
			result, err := action(name)
			outcomes[i] = outcome[T]{name, err, result}
			if err != nil {
				progress("%s: 失敗しました: %v", name, err)
			}
		})
	}
	group.Wait()
	return outcomes
}

// reportOutcomes は結果を表示し、1台でも失敗していれば errFailed を返す。
func reportOutcomes[T any](outcomes []outcome[T], asJSON bool, describe func(name string, result T) string) error {
	var failed []string
	for _, o := range outcomes {
		if o.Err != nil {
			failed = append(failed, o.Name)
		} else if !asJSON {
			fmt.Println(describe(o.Name, o.Result))
		}
	}
	if asJSON {
		if err := printJSON(outcomes); err != nil {
			return err
		}
	}
	if len(outcomes) > 1 {
		summary := fmt.Sprintf("成功 %d 台、失敗 %d 台", len(outcomes)-len(failed), len(failed))
		if len(failed) > 0 {
			summary += "（" + strings.Join(failed, "、") + "）"
		}
		progress("%s", summary)
	}
	if len(failed) > 0 {
		return errFailed
	}
	return nil
}
