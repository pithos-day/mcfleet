package server

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/pithos-day/mcfleet/internal/preset"
	"github.com/pithos-day/mcfleet/internal/sys"
)

// escapeProperty は Java の Properties 形式にする。
// ASCII 以外は \uXXXX にして、読む側の文字コードに左右されないようにする。
func escapeProperty(value string) string {
	var text strings.Builder
	for i, r := range value {
		switch {
		case r == '\\':
			text.WriteString(`\\`)
		case r == '\n':
			text.WriteString(`\n`)
		case r == '\r':
			text.WriteString(`\r`)
		case r == '\t':
			text.WriteString(`\t`)
		case r == ' ' && i == 0:
			text.WriteString(`\ `)
		case r >= 0x20 && r <= 0x7e:
			text.WriteRune(r)
		default:
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&text, `\u%04x`, unit)
			}
		}
	}
	return text.String()
}

var propertyKey = regexp.MustCompile(`^\s*([^#!\s=:][^\s=:]*)`)

// updateProperties は、指定した項目だけを書き換え、残りの行はそのまま残す。
func updateProperties(path string, values map[string]string, remove []string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var text strings.Builder
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		if match := propertyKey.FindStringSubmatch(line); match != nil {
			if _, ok := values[match[1]]; ok || slices.Contains(remove, match[1]) {
				continue
			}
		}
		if line != "" {
			text.WriteString(line + "\n")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		text.WriteString(key + "=" + escapeProperty(values[key]) + "\n")
	}
	// RCON のパスワードを含むので、本人だけが読めるようにする
	return sys.WriteFileAtomic(path, []byte(text.String()), 0o600)
}

// WriteProperties は、プリセットの内容と、mcfleet が管理する項目を server.properties に書く。
func WriteProperties(record Record, settings preset.Server, data string, remove []string) error {
	values := map[string]string{}
	for key, value := range settings.Properties {
		values[key] = value.String()
	}
	maps.Copy(values, map[string]string{
		"server-ip":                 Host,
		"server-port":               strconv.Itoa(record.Ports.Game),
		"enable-rcon":               "true",
		"rcon.port":                 strconv.Itoa(record.Ports.RCON),
		"rcon.password":             record.RCONPassword,
		"broadcast-rcon-to-ops":     "false",
		"level-name":                worldName,
		"level-seed":                record.Seed,
		"enable-query":              "false",
		"management-server-enabled": "false",
	})
	return updateProperties(filepath.Join(data, "server.properties"), values, remove)
}
