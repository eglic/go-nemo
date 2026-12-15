package shcmd

import (
	"context"
	"io"
)

func init() {
	Register(Command{
		Name:    ".quit",
		Aliases: []string{".exit"},
		Summary: "exit (also Ctrl+D)",
		Run: func(context.Context, *Env, []string, io.Writer) error {
			return ErrQuit
		},
	})
}
