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
	"unicode/utf8"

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
func WriteProperties(record Record, settings Settings, data string, remove []string) error {
	values := map[string]string{}
	for key, value := range settings.Server.Properties {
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
		"log-ips":                   strconv.FormatBool(settings.Log.Privacy.IP), // プリセットの [properties] より優先する
	})
	return updateProperties(filepath.Join(data, "server.properties"), values, remove)
}

// ReadProperties は、サーバーが書いた server.properties を読む。
// サーバーは1項目を1行に書くので、行の継続には対応しない。
func ReadProperties(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	properties := map[string]string{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimLeft(strings.TrimRight(line, "\r\n"), " \t\f")
		if match := propertyKey.FindStringSubmatch(line); match != nil {
			value := strings.TrimLeft(line[len(match[0]):], " \t\f")
			if value != "" && (value[0] == '=' || value[0] == ':') {
				value = strings.TrimLeft(value[1:], " \t\f")
			}
			properties[match[1]] = unescapeProperty(value)
		}
	}
	return properties, nil
}

func unescapeProperty(text string) string {
	var units []uint16
	for i := 0; i < len(text); {
		if text[i] == '\\' && i+1 < len(text) {
			next := text[i+1]
			i += 2
			if next == 'u' && i+4 <= len(text) {
				if code, err := strconv.ParseUint(text[i:i+4], 16, 16); err == nil {
					units = append(units, uint16(code))
					i += 4
					continue
				}
			}
			if at := strings.IndexByte("ntrf", next); at >= 0 {
				next = "\n\t\r\f"[at]
			}
			units = append(units, uint16(next))
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		units = utf16.AppendRune(units, r)
		i += size
	}
	return string(utf16.Decode(units))
}
