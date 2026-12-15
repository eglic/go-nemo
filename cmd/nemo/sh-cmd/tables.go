package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".tables",
		Summary: "[prefix]    list tables in current schema",
		Run:     runTables,
	})
}

func runTables(ctx context.Context, env *Env, args []string, out io.Writer) error {
	prefix := ""
	if len(args) > 0 {
		prefix = strings.ToLower(args[0])
	}
	cat, err := env.DB.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, t := range cat.Tables {
		schema, base := splitQualified(t.Name)
		if schema == env.Schema && strings.HasPrefix(strings.ToLower(base), prefix) {
			fmt.Fprintln(out, base)
		}
	}
	// JSON 集合/FIFO 队列都属于 main schema，虚拟表之外单独列出。
	if env.Schema == "main" {
		jcols, err := env.DB.JSONCollections()
		if err != nil {
			return err
		}
		for _, c := range jcols {
			if strings.HasPrefix(strings.ToLower(c.Name), prefix) {
				fmt.Fprintf(out, "%s (json)\n", c.Name)
			}
		}
		if fe := env.DB.FIFOEngineIfAny(); fe != nil {
			for _, q := range fe.Queues() {
				if strings.HasPrefix(strings.ToLower(q), prefix) {
					fmt.Fprintf(out, "%s (fifo)\n", q)
				}
			}
		}
		logs, _ := env.DB.LogTables()
		for _, lt := range logs {
			if strings.HasPrefix(strings.ToLower(lt.Name), prefix) {
				fmt.Fprintf(out, "%s (log)\n", lt.Name)
			}
		}
		for _, kt := range env.DB.KVTableDefs() {
			if strings.HasPrefix(strings.ToLower(kt.Name), prefix) {
				fmt.Fprintf(out, "%s (kv)\n", kt.Name)
			}
		}
	}
	return nil
}
