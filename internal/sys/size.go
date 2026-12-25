package sys

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var sizePattern = regexp.MustCompile(`^([1-9][0-9]{0,9})([KMGkmg])$`)

// ParseSize は 512M や 3G のような、Java の -Xmx と同じ書き方をバイト数に直す。
func ParseSize(text string) (int64, error) {
	match := sizePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, fmt.Errorf(`"512M" や "3G" のような形式で指定してください（指定された値: %q）`, text)
	}
	number, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return 0, err
	}
	shift := map[string]uint{"K": 10, "M": 20, "G": 30}[strings.ToUpper(match[2])]
	return number << shift, nil
}

func FormatBytes(bytes int64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%dMB", bytes>>20)
	default:
		return fmt.Sprintf("%dKB", bytes>>10)
	}
}
