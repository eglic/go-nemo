package shcmd

import (
	"context"
	"fmt"
	"io"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func init() {
	Register(Command{
		Name:    ".version",
		Summary: "show engine version",
		Run: func(_ context.Context, _ *Env, _ []string, out io.Writer) error {
			fmt.Fprintln(out, engine.EngineVersion())
			return nil
		},
	})
}
