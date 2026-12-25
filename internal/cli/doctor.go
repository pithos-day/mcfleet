package cli

import (
	"context"
	"flag"

	"github.com/pithos-day/mcfleet/internal/fleet"
)

var doctorCommands = []command{
	{"doctor", "[--json]", "Java、ポート、メモリ、残ったプロセスやファイルを点検する。何も変更しない", setupDoctor},
}

func setupDoctor(flags *flag.FlagSet) runFunc {
	asJSON := flags.Bool("json", false, "")
	return func(ctx context.Context, args []string) error {
		if err := none(args); err != nil {
			return err
		}
		findings := fleet.Diagnose(ctx)
		var rows [][]string
		failed := false
		for _, finding := range findings {
			mark := map[fleet.Level]string{fleet.LevelOK: "OK", fleet.LevelWarn: "注意", fleet.LevelError: "異常"}[finding.Level]
			rows = append(rows, []string{mark, finding.Topic, finding.Message})
			failed = failed || finding.Level == fleet.LevelError
		}
		if *asJSON {
			if err := printJSON(findings); err != nil {
				return err
			}
		} else {
			printTable([]string{"結果", "対象", "内容"}, rows)
		}
		if failed {
			return errFailed
		}
		return nil
	}
}
