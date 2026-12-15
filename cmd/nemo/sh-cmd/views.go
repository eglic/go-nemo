package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".views",
		Summary: "[prefix]    list views in current schema",
		Run:     runViews,
	})
}

func runViews(ctx context.Context, env *Env, args []string, out io.Writer) error {
	prefix := ""
	if len(args) > 0 {
		prefix = strings.ToLower(args[0])
	}
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	for name := range cat.Views {
		schema, base := splitQualified(name)
		if schema == env.Schema && strings.HasPrefix(strings.ToLower(base), prefix) {
			fmt.Fprintln(out, base)
		}
	}
	return nil
}
