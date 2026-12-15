package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".sequences",
		Summary: "[prefix]    list sequences",
		Run:     runSequences,
	})
}

func runSequences(ctx context.Context, env *Env, args []string, out io.Writer) error {
	prefix := ""
	if len(args) > 0 {
		prefix = strings.ToLower(args[0])
	}
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, q := range cat.Sequences {
		if strings.HasPrefix(strings.ToLower(q.Name), prefix) {
			fmt.Fprintln(out, q.Name)
		}
	}
	return nil
}
