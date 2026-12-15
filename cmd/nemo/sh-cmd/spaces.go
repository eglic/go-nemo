package shcmd

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	Register(Command{
		Name:    ".spaces",
		Summary: "list tablespaces (engine/name/page/file)",
		Run:     runSpaces,
	})
}

func runSpaces(_ context.Context, env *Env, _ []string, out io.Writer) error {
	spaces := env.DB.MasterSpaces()
	schemas := env.DB.MasterSchemas()
	tables := env.DB.MasterTables()
	fmt.Fprintln(out, "engine\tname\tpage\ttables\tbytes\tfile\tschemas\tstate")
	for _, sp := range spaces {
		var names []string
		for _, sc := range schemas {
			if sc.Defaults[sp.Engine] == sp.Name {
				names = append(names, sc.Name)
			}
		}
		tableCount := 0
		for _, mt := range tables {
			if mt.Engine == sp.Engine && mt.Space == sp.Name {
				tableCount++
			}
		}
		fmt.Fprintf(out, "%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n", sp.Engine, sp.Name, sp.PageSize, tableCount, env.DB.SpaceFileSize(sp.Engine, sp.Name), sp.File, strings.Join(names, ","), sp.State)
	}
	return nil
}
