package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/pithos-day/mcfleet/internal/preset"
)

var presetCommands = []command{
	{"preset list", "[--json]", "プリセットの一覧を表示する", setupPresetList},
	{"preset show", "<名前> [--log] [--json]", "継承と既定値を解決した後の設定を表示する。--log はログ用プリセット", setupPresetShow},
	{"preset validate", "[<名前>...] [--log] [--json]", "プリセットの誤りを調べる。名前を省略するとすべて調べる", setupPresetValidate},
}

// inspection は、プリセット1枚を読んでみた結果。
type inspection struct {
	preset.Entry
	Default     bool     `json:"default"` // create で --preset を省いたときに使うもの
	OK          bool     `json:"ok"`
	Description string   `json:"description"`
	Error       string   `json:"error,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

func inspect(entry preset.Entry) inspection {
	result := inspection{Entry: entry}
	description, warnings, err := tryLoad(entry)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK, result.Description, result.Warnings = true, description, warnings
	return result
}

func tryLoad(entry preset.Entry) (description string, warnings []string, err error) {
	if entry.Kind == preset.KindLog {
		log, err := preset.LoadLog(entry.Name)
		return log.Description, nil, err
	}
	server, logName, err := preset.LoadServer(entry.Name, nil)
	if err != nil {
		return "", nil, err
	}
	log, err := preset.LoadLog(logName)
	return server.Description, preset.RecordingWarnings(server, log), err
}

func allPresets() ([]preset.Entry, error) {
	server, err := preset.List(preset.KindServer)
	if err != nil {
		return nil, err
	}
	log, err := preset.List(preset.KindLog)
	return append(server, log...), err
}

func setupPresetList(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(context.Context, []string) error {
		entries, err := allPresets()
		if err != nil {
			return err
		}
		chosen, err := defaultPreset()
		if err != nil {
			return err
		}
		results := make([]inspection, len(entries))
		rows := make([][]string, len(entries))
		for i, entry := range entries {
			result := inspect(entry)
			place, description := "ユーザー", result.Description
			if entry.Builtin {
				place = "組み込み"
			}
			if !result.OK {
				description = "（誤りあり。preset validate で確認）"
			}
			mark := ""
			if result.Default = entry.Kind == preset.KindServer && entry.Name == chosen; result.Default {
				mark = "既定"
			}
			results[i] = result
			rows[i] = []string{entry.Kind.Label(), entry.Name, place, mark, description}
		}
		if *asJSON {
			return printJSON(results)
		}
		printTable([]string{"種類", "名前", "場所", "", "説明"}, rows)
		return nil
	}
}

// resolvedServer は、ログ用プリセットの名前も含めて表示するための形。
type resolvedServer struct {
	LogPreset string `json:"log_preset" toml:"log_preset"`
	preset.Server
}

func setupPresetShow(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	isLog := flags.Bool("log", false, "")
	return func(_ context.Context, args []string) error {
		name, err := one(args, "プリセット名")
		if err != nil {
			return err
		}
		var resolved any
		if *isLog {
			resolved, err = preset.LoadLog(name)
		} else {
			server, logName, loadErr := preset.LoadServer(name, nil)
			resolved, err = resolvedServer{logName, server}, loadErr
		}
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(resolved)
		}
		text, err := preset.ToTOML(resolved)
		if err != nil {
			return err
		}
		fmt.Printf("# 継承と既定値を解決した後の設定\n%s", text)
		return nil
	}
}

func setupPresetValidate(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	isLog := flags.Bool("log", false, "")
	return func(_ context.Context, args []string) error {
		entries, err := allPresets()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			kind := preset.KindServer
			if *isLog {
				kind = preset.KindLog
			}
			if entries, err = pick(entries, kind, args); err != nil {
				return err
			}
		}
		results := make([]inspection, len(entries))
		failed := false
		for i, entry := range entries {
			results[i] = inspect(entry)
			failed = failed || !results[i].OK
		}
		if *asJSON {
			err = printJSON(results)
		} else {
			printInspections(results)
		}
		if err == nil && failed {
			return errFailed
		}
		return err
	}
}

func pick(entries []preset.Entry, kind preset.Kind, names []string) ([]preset.Entry, error) {
	byName := map[string]preset.Entry{}
	for _, entry := range entries {
		if entry.Kind == kind {
			byName[entry.Name] = entry
		}
	}
	var picked []preset.Entry
	for _, name := range names {
		entry, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf(`%sプリセット "%s" がありません`, kind.Label(), name)
		}
		picked = append(picked, entry)
	}
	return picked, nil
}

func printInspections(results []inspection) {
	for _, result := range results {
		mark := "OK"
		if !result.OK {
			mark = "NG"
		}
		fmt.Printf("%s  %s  %s\n", mark, result.Kind.Label(), result.Name)
		if result.Error != "" {
			fmt.Printf("    %s\n", result.Error)
		}
		for _, warning := range result.Warnings {
			fmt.Printf("    警告: %s\n", warning)
		}
	}
}
