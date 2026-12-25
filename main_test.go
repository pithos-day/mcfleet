package main

import (
	"os"
	"testing"

	"github.com/pithos-day/mcfleet/internal/cli"
	"github.com/pithos-day/mcfleet/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.Dispatch(cli.Main)
	os.Exit(m.Run())
}
