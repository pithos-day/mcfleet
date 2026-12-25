package config

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/sys"
)

func write(t *testing.T, text string) {
	t.Helper()
	if err := os.MkdirAll(sys.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sys.ConfigFile(), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if config.EULA || config.Backup.Keep != 5 {
		t.Errorf("既定値が違う: %+v", config)
	}
	write(t, "[ports]\nmin = 25800\n")
	config, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if config.Ports.Min != 25800 || config.Ports.Max != 25999 {
		t.Errorf("書いていない項目に既定値を使っていない: %+v", config.Ports)
	}
}

func TestErrors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for text, want := range map[string]string{
		"[ports]\nmim = 1":       "config.toml: ports.mim: 未知の項目です",
		"[backup]\nkeep = \"5\"": "config.toml: backup.keep: 整数で指定してください",
		"[ports]\nmin = 26000":   "min は max 以下",
		"eula =":                 "config.toml: TOML として読めません",
	} {
		write(t, text)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q のエラー = %v、期待は %q", text, err, want)
		}
	}
}

func TestRecordEULA(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, before := range []string{"", "# メモ\neula = false\n[backup]\nkeep = 3 # 世代\n"} {
		if before != "" {
			write(t, before)
		}
		if err := RecordEULA(time.Now()); err != nil {
			t.Fatal(err)
		}
		if config, err := Load(); err != nil || !config.EULA {
			t.Fatalf("同意が記録されていない: %+v, %v", config, err)
		}
	}
	text, _ := os.ReadFile(sys.ConfigFile())
	for _, want := range []string{"# メモ", "keep = 3 # 世代"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("%q が消えた:\n%s", want, text)
		}
	}
}
