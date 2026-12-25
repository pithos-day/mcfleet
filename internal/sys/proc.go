package sys

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ClockTicks は /proc の時間の単位（USER_HZ）。Linux では常に 100。
const ClockTicks = 100

// ProcessID はプロセスを一意に示す。
// PID は再利用されるので、開始時刻（起動からの tick 数）とマシンの起動ごとに変わる ID も合わせて持つ。
type ProcessID struct {
	PID       int    `json:"pid"`
	StartTime uint64 `json:"startTime"`
	BootID    string `json:"bootId"`
}

type procStat struct {
	state     byte
	cpuTicks  uint64
	startTime uint64
}

func readStat(pid int) (procStat, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return procStat{}, err
	}
	// 2番目の項目（コマンド名）は空白や括弧を含みうるので、最後の `)` の後から数える
	end := bytes.LastIndexByte(data, ')')
	fields := strings.Fields(string(data[end+1:]))
	if end < 0 || len(fields) < 20 {
		return procStat{}, fmt.Errorf("/proc/%d/stat の形式が想定と違います", pid)
	}
	number := func(field int) uint64 {
		value, _ := strconv.ParseUint(fields[field-3], 10, 64) // fields の先頭は3番目の項目
		return value
	}
	return procStat{
		state:     fields[0][0],
		cpuTicks:  number(14) + number(15),
		startTime: number(22),
	}, nil
}

func bootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func IdentifyProcess(pid int) (ProcessID, error) {
	stat, err := readStat(pid)
	if err != nil {
		return ProcessID{}, err
	}
	boot, err := bootID()
	return ProcessID{PID: pid, StartTime: stat.startTime, BootID: boot}, err
}

// Alive は、記録したときと同じプロセスがまだ動いているかを返す。
func (p ProcessID) Alive() bool {
	if p.PID <= 0 {
		return false
	}
	stat, err := readStat(p.PID)
	if err != nil || stat.startTime != p.StartTime || stat.state == 'Z' || stat.state == 'X' {
		return false
	}
	boot, err := bootID()
	return err == nil && boot == p.BootID
}

// Signal は、同じプロセスであることを確かめてからシグナルを送る。
func (p ProcessID) Signal(signal syscall.Signal) error {
	if !p.Alive() {
		return os.ErrProcessDone
	}
	err := syscall.Kill(p.PID, signal)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// Usage は使った CPU 時間（tick）と、常駐メモリ（バイト）を返す。
func (p ProcessID) Usage() (cpuTicks uint64, rss int64) {
	stat, err := readStat(p.PID)
	if err != nil || stat.startTime != p.StartTime {
		return 0, 0
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", p.PID))
	fields := strings.Fields(string(data))
	if err != nil || len(fields) < 2 {
		return stat.cpuTicks, 0
	}
	pages, _ := strconv.ParseInt(fields[1], 10, 64)
	return stat.cpuTicks, pages * int64(os.Getpagesize())
}

// MemAvailable は、スワップを使わずに確保できるメモリの見込み（バイト）を返す。
func MemAvailable() (int64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return kb << 10, err
		}
	}
	return 0, errors.New("/proc/meminfo に MemAvailable がありません")
}
