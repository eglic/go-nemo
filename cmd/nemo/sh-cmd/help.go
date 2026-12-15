package shcmd

import (
	"context"
	"io"
)

func init() {
	Register(Command{
		Name:    ".help",
		Summary: "show this help",
		Run: func(_ context.Context, _ *Env, _ []string, out io.Writer) error {
			Help(out)
			return nil
		},
	})
}
