package shcmd

import (
	"context"
	"fmt"
	"io"
)

func init() {
	Register(Command{
		Name:    ".schemas",
		Summary: "list schemas",
		Run:     runSchemas,
	})
}

func runSchemas(ctx context.Context, env *Env, _ []string, out io.Writer) error {
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, name := range append(append([]string{}, cat.Schemas...), cat.ExternalSchemas...) {
		if !seen[name] {
			seen[name] = true
			fmt.Fprintln(out, name)
		}
	}
	if !seen["metadata"] {
		fmt.Fprintln(out, "metadata")
	}
	return nil
}
