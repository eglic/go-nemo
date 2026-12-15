package shcmd

import (
	"context"
	"fmt"
	"io"
)

func init() {
	Register(Command{
		Name:    ".mounts",
		Summary: "list mounted external schemas",
		Run:     runMounts,
	})
}

func runMounts(ctx context.Context, env *Env, _ []string, out io.Writer) error {
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, name := range cat.ExternalSchemas {
		fmt.Fprintf(out, "%s sqlite3\n", name)
	}
	return nil
}
