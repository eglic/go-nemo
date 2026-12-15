package shcmd

import (
	"context"
	"fmt"
	"io"
)

func init() {
	Register(Command{
		Name:    ".archives",
		Summary: "list LOG archive records (source/archive/space/file)",
		Run:     runArchives,
	})
}

func runArchives(_ context.Context, env *Env, _ []string, out io.Writer) error {
	archives := env.DB.LogArchives("")
	fmt.Fprintln(out, "source\tarchive\tspace\tfile\tcutoff")
	for _, a := range archives {
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%d\n", a.Source, a.Archive, a.Space, a.File, a.Cutoff)
	}
	return nil
}
