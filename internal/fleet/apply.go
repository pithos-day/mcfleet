package fleet

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/pithos-day/mcfleet/internal/log4mc"
	"github.com/pithos-day/mcfleet/internal/mcversion"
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

// pin は、latest を今の値に読み替える。作成時に固定した版とビルドは、latest を満たしている。
func pin(current, desired server.Settings) server.Settings {
	if desired.Server.Version == "latest" {
		desired.Server.Version = current.Server.Version
	}
	if desired.Server.Build == 0 && desired.Server.Version == current.Server.Version && desired.Server.Loader == current.Server.Loader {
		desired.Server.Build = current.Server.Build
	}
	return desired
}

// settle は、作成後に変えられない項目を今の値に戻し、適用できる形にする。
func settle(srv server.Server, current, desired server.Settings) server.Settings {
	desired = pin(current, desired)
	// 同じ版の中でなら、Paper のビルドは変えられる
	if desired.Server.Loader != current.Server.Loader || desired.Server.Version != current.Server.Version {
		desired.Server.Build = current.Server.Build
	}
	desired.Server.Version = current.Server.Version
	desired.Server.Loader = current.Server.Loader
	if current.Server.Loader != mcversion.Paper {
		desired.Server.Plugins, desired.Server.Log4mc = nil, ""
	}
	desired.Server.World = current.Server.World
	if srv.InitDone {
		desired.Server.Init = current.Server.Init
	}
	return desired
}

// Flatten は、設定を「項目名 → 値」の1段の表にする。
func Flatten(settings server.Settings) (map[string]string, error) {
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
	desired = pin(current, desired)
	var flats [3]map[string]string
	for i, settings := range []server.Settings{current, desired, settle(srv, current, desired)} {
		var err error
		if flats[i], err = Flatten(settings); err != nil {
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
func Apply(ctx context.Context, srv server.Server, presetName string, desired server.Settings, progress Progress) error {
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
	if version := applied.Server.Log4mc; version != "" {
		if err := log4mc.Ensure(ctx, version, progress); err != nil {
			return err
		}
	}
	// 元のファイルがなければここで失敗し、設定は変わらない。中身だけが新しくなったプラグインも、ここで入れ直す
	if err := server.InstallFiles(ctx, srv.DataDir(), applied.Server); err != nil {
		return err
	}
	if err := server.RemoveStalePlugins(srv.DataDir(), current.Server, applied.Server); err != nil {
		return err
	}
	if err := srv.SaveSettings(applied); err != nil {
		return err
	}
	srv, err = srv.Update(ctx, func(record *server.Record) {
		record.Preset = presetName
		// ゲーム内で登録した人は残し、プリセットにいる人を次の起動の前に足す
		record.PlayersPending = !applied.Server.Players.Empty()
	})
	if err != nil {
		return err
	}
	return server.WriteProperties(srv.Record, applied, srv.DataDir(), removed)
}
