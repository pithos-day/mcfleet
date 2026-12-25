// mcfleet は、複数の Minecraft サーバーを一括で管理する。
package main

import (
	"os"

	"github.com/pithos-day/mcfleet/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:])) }
