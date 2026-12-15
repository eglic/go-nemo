package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".use",
		Summary: "[schema]    switch current schema (no arg: main)",
		Run:     runUse,
	})
}

func runUse(ctx context.Context, env *Env, args []string, _ io.Writer) error {
	if len(args) == 0 {
		env.Schema = "main"
		env.DB.SetCurrentSchema("main")
		return nil
	}
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	target := strings.ToLower(args[0])
	ok := target == "metadata"
	if !ok {
		for _, name := range append(append([]string{}, cat.Schemas...), cat.ExternalSchemas...) {
			if name == target {
				ok = true
				break
			}
		}
	}
	if !ok {
		return fmt.Errorf("schema %q does not exist", target)
	}
	env.Schema = target
	env.DB.SetCurrentSchema(target)
	return nil
}
