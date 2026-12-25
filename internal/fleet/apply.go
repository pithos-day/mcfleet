package fleet

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/pithos-day/mcfleet/internal/server"
)

// Change は、サーバーの今の設定とプリセットの違い1件。
type Change struct {
	Key     string `json:"key"`
	Current string `json:"current"` // 項目がなければ空
	Desired string `json:"desired"`
	// Blocked は、作成後には適用できない理由。空なら適用できる。
	Blocked string `json:"blocked,omitempty"`
}

// settle は、作成後に変えられない項目を今の値に戻し、適用できる形にする。
func settle(srv server.Server, current, desired server.Settings) server.Settings {
	desired.Server.Version = current.Server.Version
	desired.Server.Loader = current.Server.Loader
	desired.Server.World = current.Server.World
	if srv.InitDone {
		desired.Server.Init = current.Server.Init
	}
	return desired
}

// flatten は、設定を「項目名 → 値」の1段の表にする。
func flatten(settings server.Settings) (map[string]string, error) {
	flat := map[string]string{"log_preset": settings.LogPreset}
	for prefix, value := range map[string]any{"": settings.Server, "log.": settings.Log} {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if err := flattenJSON(flat, prefix, data); err != nil {
			return nil, err
		}
	}
	return flat, nil
}

func flattenJSON(flat map[string]string, prefix string, data []byte) error {
	var table map[string]json.RawMessage
	if err := json.Unmarshal(data, &table); err != nil {
		return err
	}
	for key, value := range table {
		if value[0] == '{' {
			if err := flattenJSON(flat, prefix+key+".", value); err != nil {
				return err
			}
			continue
		}
		flat[prefix+key] = string(value)
	}
	return nil
}

// Diff は、今の設定と、プリセットから解決し直した設定の違いを返す。
func Diff(srv server.Server, current, desired server.Settings) ([]Change, error) {
	if desired.Server.Version == "latest" {
		desired.Server.Version = current.Server.Version // 作成時に固定した版は、latest を満たしている
	}
	var flats [3]map[string]string
	for i, settings := range []server.Settings{current, desired, settle(srv, current, desired)} {
		var err error
		if flats[i], err = flatten(settings); err != nil {
			return nil, err
		}
	}
	before, after, applied := flats[0], flats[1], flats[2]
	keys := maps.Clone(before)
	maps.Copy(keys, after)
	changes := []Change{}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if before[key] == after[key] {
			continue
		}
		change := Change{Key: key, Current: before[key], Desired: after[key]}
		if applied[key] != after[key] {
			change.Blocked = "作成後には変えられない"
			if key == "init.commands" {
				change.Blocked = "初回起動が済んでいる"
			}
		}
		changes = append(changes, change)
	}
	return changes, nil
}

// Apply は、適用できる項目だけを今の設定に反映する。次の起動から効く。
func Apply(ctx context.Context, srv server.Server, preset string, desired server.Settings, progress Progress) error {
	held, err := lock(ctx, srv, progress)
	if err != nil {
		return err
	}
	defer held.Release()
	current, err := srv.Settings()
	if err != nil {
		return err
	}
	applied := settle(srv, current, desired)
	var removed []string
	for key := range current.Server.Properties {
		if _, ok := applied.Server.Properties[key]; !ok {
			removed = append(removed, key) // 消した行には、サーバーが起動時に既定値を書く
		}
	}
	if err := srv.SaveSettings(applied); err != nil {
		return err
	}
	srv, err = srv.Update(ctx, func(record *server.Record) {
		record.Preset = preset
		// ゲーム内で登録した人は残し、プリセットにいる人を次の起動の前に足す
		record.PlayersPending = !applied.Server.Players.Empty()
	})
	if err != nil {
		return err
	}
	return server.WriteProperties(srv.Record, applied.Server, srv.DataDir(), removed)
}
