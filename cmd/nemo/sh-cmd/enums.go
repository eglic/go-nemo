package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".enums",
		Summary: "[prefix]    list enum types",
		Run:     runEnums,
	})
}

func runEnums(ctx context.Context, env *Env, args []string, out io.Writer) error {
	prefix := ""
	if len(args) > 0 {
		prefix = strings.ToLower(args[0])
	}
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, e := range cat.Enums {
		if strings.HasPrefix(strings.ToLower(e.Name), prefix) {
			line := e.Name
			if e.CaseMode != "" {
				line += "\t" + e.CaseMode
			}
			if e.Comment != "" {
				line += "\t" + e.Comment
			}
			fmt.Fprintln(out, line)
			for _, v := range e.Values {
				valueLine := "  " + v.Value
				if v.Comment != "" {
					valueLine += "\t" + v.Comment
				}
				fmt.Fprintln(out, valueLine)
			}
		}
	}
	return nil
}
