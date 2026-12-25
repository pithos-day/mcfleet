package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/pithos-day/mcfleet/internal/config"
	"github.com/pithos-day/mcfleet/internal/sys"
)

func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// ask は y / yes のときだけ true を返す。
func ask(ctx context.Context, question string) (bool, error) {
	fmt.Fprintf(os.Stderr, "%s [y/N]: ", question)
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		answer <- line
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr)
		return false, errors.New("中止しました")
	case line := <-answer:
		text := strings.ToLower(strings.TrimSpace(line))
		return text == "y" || text == "yes", nil
	}
}

// confirm は、取り消せない操作の前に確認する。端末がなく --yes もないときは、実行しない。
func confirm(ctx context.Context, question string, yes bool) error {
	if yes {
		return nil
	}
	if !interactive() {
		return errors.New("確認が必要な操作です。端末がないときは --yes を付けて実行してください")
	}
	ok, err := ask(ctx, question)
	if err == nil && !ok {
		err = errors.New("中止しました")
	}
	return err
}

// requireEULA は、EULA への同意が済んだ設定を返す。同意は、必ず利用者自身に答えてもらう。
func requireEULA(ctx context.Context) (config.Config, error) {
	cfg, err := config.Load()
	if err != nil || cfg.EULA {
		return cfg, err
	}
	const intro = "Minecraft サーバーを使うには、EULA への同意が必要です: https://aka.ms/MinecraftEULA"
	if !interactive() {
		return cfg, fmt.Errorf("%s\n  内容を確かめて同意する場合は、%s の先頭に eula = true と書いてください", intro, sys.ConfigFile())
	}
	progress("%s", intro)
	ok, err := ask(ctx, "EULA に同意しますか？")
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, errors.New("EULA に同意していないため、中止しました")
	}
	if err := config.RecordEULA(time.Now()); err != nil {
		return cfg, err
	}
	return config.Load()
}
