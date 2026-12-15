package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func init() {
	Register(Command{
		Name:    ".functions",
		Summary: "[prefix]    list built-in functions",
		Run: func(_ context.Context, _ *Env, args []string, out io.Writer) error {
			prefix := ""
			if len(args) > 0 {
				prefix = strings.ToLower(args[0])
			}
			for _, name := range engine.FunctionNames() {
				if strings.HasPrefix(strings.ToLower(name), prefix) {
					fmt.Fprintln(out, name)
				}
			}
			return nil
		},
	})
}
