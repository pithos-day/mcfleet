// Package e2e は、CLI を別プロセスで動かして全体を確かめるテストの、共通部分を持つ。
// テストはパッケージごとに並列で動くので、下のフォルダに分けて置く。
package e2e

import (
	"os"
	"testing"
	"time"

	"github.com/pithos-day/mcfleet/internal/cli"
	"github.com/pithos-day/mcfleet/internal/fleet"
	"github.com/pithos-day/mcfleet/internal/server"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

// Main は TestMain から呼ぶ。
func Main(m *testing.M) {
	testutil.Dispatch(cli.Main)
	os.Exit(m.Run())
}

func Load(t *testing.T, name string) server.Server {
	t.Helper()
	srv, err := server.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func ReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func EntryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func LatestRun(t *testing.T, name string) *server.Run {
	t.Helper()
	run, err := Load(t, name).LatestRun()
	if err != nil || run == nil {
		t.Fatalf("%s の起動回を読めない: %v", name, err)
	}
	return run
}

func State(t *testing.T, name string) fleet.State {
	t.Helper()
	status, err := fleet.Inspect(t.Context(), Load(t, name), false)
	if err != nil {
		t.Fatal(err)
	}
	return status.State
}

func WantState(t *testing.T, name string, want fleet.State) {
	t.Helper()
	if got := State(t, name); got != want {
		t.Errorf("%s の状態 = %s、期待は %s", name, got, want)
	}
}

func Eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !condition(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("時間内に満たされない: %s", what)
		}
	}
}

func Exec(t *testing.T, name, command string) string {
	t.Helper()
	reply, err := fleet.Exec(t.Context(), Load(t, name), command)
	if err != nil {
		t.Fatalf("%s: %s: %v", name, command, err)
	}
	return reply
}
