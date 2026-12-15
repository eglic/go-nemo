// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"git.ziima.cn/eglic/nss-nemo/engine"
	"github.com/chzyer/readline"
)

var errQuit = errors.New("quit")

type session struct {
	db     *engine.DB
	dbName string
	schema string
	tx     *engine.Tx
}

func (s *session) close() {
	if s.tx != nil {
		_ = s.tx.Rollback()
		s.tx = nil
	}
}

func runShell(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx = engine.WithSource(ctx, "shell")
	fs := flag.NewFlagSet(engine.ProductName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cmd := fs.String("c", "", "execute SQL and exit")
	file := fs.String("f", "", "execute SQL file and exit")
	bail := fs.Bool("bail", true, "stop a SQL script on the first error")
	create := fs.Bool("create", false, "create the database if it does not exist")
	if err := parseFlags(fs, args); err != nil {
		return exitUsage
	}
	dbArg := fs.Arg(0)
	if dbArg == "" {
		usage(stderr)
		return exitUsage
	}
	target, err := parseDBTarget(dbArg)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	dir := target.dir
	exists := databaseExists(dir)
	if !exists && (*cmd != "" || *file != "") {
		printError(stderr, missingDatabaseError(dir))
		return exitError
	}
	if !exists && !*create {
		printError(stderr, missingDatabaseError(dir))
		return exitError
	}
	db, err := engine.OpenWithOptions(dir, target.opts)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer db.Close()
	db.SetSecretsVisible(true)
	s := &session{db: db, dbName: filepath.Base(dir), schema: "main"}
	defer s.close()

	if *cmd != "" {
		return s.run(ctx, *cmd, *bail, stdout, stderr)
	}
	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		return s.run(ctx, string(b), *bail, stdout, stderr)
	}
	if !isTerminal(stdin) {
		b, err := io.ReadAll(stdin)
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		return s.run(ctx, string(b), *bail, stdout, stderr)
	}
	return s.interactive(ctx, stdin, stdout, stderr)
}

func (s *session) interactive(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	if s.schema == "" {
		s.schema = "main"
	}
	fmt.Fprintln(stdout, engine.ProductName+" "+engine.EngineVersion())
	fmt.Fprintln(stdout, "type .help for commands, .quit to exit")
	if f, ok := stdin.(*os.File); ok && isTerminal(f) {
		return s.interactiveLiner(ctx, stdout, stderr)
	}
	br := bufio.NewReader(stdin)
	for {
		prompt := fmt.Sprintf("%s[%s.%s]> ", engine.ProductName, s.dbName, s.schema)
		fmt.Fprint(stdout, prompt)
		raw, err := readInteractiveLine(br, stdout, prompt)
		if err == io.EOF {
			return exitOK
		}
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, ".") {
			if err := s.meta(ctx, line, stdout); err != nil {
				if errors.Is(err, errQuit) {
					return exitOK
				}
				printError(stderr, err)
			}
			continue
		}
		_ = s.run(ctx, line, false, stdout, stderr)
	}
}

func (s *session) interactiveLiner(ctx context.Context, stdout, stderr io.Writer) int {
	rl, err := readline.NewEx(&readline.Config{
		Prompt:          fmt.Sprintf("%s[%s.%s]> ", engine.ProductName, s.dbName, s.schema),
		Stdin:           os.Stdin,
		Stdout:          stdout,
		Stderr:          stderr,
		HistoryLimit:    500,
		InterruptPrompt: "^C",
		EOFPrompt:       "",
	})
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	defer rl.Close()
	for {
		rl.SetPrompt(fmt.Sprintf("%s[%s.%s]> ", engine.ProductName, s.dbName, s.schema))
		line, err := rl.Readline()
		if err == readline.ErrInterrupt {
			continue
		}
		if err == io.EOF {
			return exitOK
		}
		if err != nil {
			printError(stderr, err)
			return exitError
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, ".") {
			if err := s.meta(ctx, line, stdout); err != nil {
				if errors.Is(err, errQuit) {
					return exitOK
				}
				printError(stderr, err)
			}
			continue
		}
		_ = s.run(ctx, line, false, stdout, stderr)
	}
}

func (s *session) meta(ctx context.Context, line string, stdout io.Writer) error {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	cmd := strings.ToLower(fields[0])
	prefix := ""
	if len(fields) > 1 {
		prefix = strings.ToLower(fields[1])
	}
	cat, catErr := s.db.Catalog(ctx)
	switch cmd {
	case ".quit", ".exit":
		return errQuit
	case ".help":
		shellHelp(stdout)
		return nil
	case ".version":
		fmt.Fprintln(stdout, engine.EngineVersion())
		return nil
	case ".schemas":
		if catErr != nil {
			return catErr
		}
		seen := map[string]bool{}
		for _, name := range append(append([]string{}, cat.Schemas...), cat.ExternalSchemas...) {
			if !seen[name] {
				seen[name] = true
				fmt.Fprintln(stdout, name)
			}
		}
		if !seen["metadata"] {
			fmt.Fprintln(stdout, "metadata")
		}
		return nil
	case ".tables":
		if catErr != nil {
			return catErr
		}
		for _, t := range cat.Tables {
			schema, base := cliSplitQualified(t.Name)
			if schema == s.schema && strings.HasPrefix(strings.ToLower(base), prefix) {
				fmt.Fprintln(stdout, base)
			}
		}
		// JSON 集合/FIFO 队列都属于 main schema，虚拟表之外单独列出。
		if s.schema == "main" {
			jcols, err := s.db.JSONCollections()
			if err != nil {
				return err
			}
			for _, c := range jcols {
				if strings.HasPrefix(strings.ToLower(c.Name), prefix) {
					fmt.Fprintf(stdout, "%s (json)\n", c.Name)
				}
			}
			if fe := s.db.FIFOEngineIfAny(); fe != nil {
				for _, q := range fe.Queues() {
					if strings.HasPrefix(strings.ToLower(q), prefix) {
						fmt.Fprintf(stdout, "%s (fifo)\n", q)
					}
				}
			}
			logs, _ := s.db.LogTables()
			for _, lt := range logs {
				if strings.HasPrefix(strings.ToLower(lt.Name), prefix) {
					fmt.Fprintf(stdout, "%s (log)\n", lt.Name)
				}
			}
			for _, kt := range s.db.KVTableDefs() {
				if strings.HasPrefix(strings.ToLower(kt.Name), prefix) {
					fmt.Fprintf(stdout, "%s (kv)\n", kt.Name)
				}
			}
		}
		return nil
	case ".spaces":
		spaces := s.db.MasterSpaces()
		schemas := s.db.MasterSchemas()
		tables := s.db.MasterTables()
		fmt.Fprintln(stdout, "engine\tname\tpage\ttables\tbytes\tfile\tschemas\tstate")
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
			fmt.Fprintf(stdout, "%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n", sp.Engine, sp.Name, sp.PageSize, tableCount, s.db.SpaceFileSize(sp.Engine, sp.Name), sp.File, strings.Join(names, ","), sp.State)
		}
		return nil
	case ".archives":
		archives := s.db.LogArchives("")
		fmt.Fprintln(stdout, "source\tarchive\tspace\tfile\tcutoff")
		for _, a := range archives {
			fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%d\n", a.Source, a.Archive, a.Space, a.File, a.Cutoff)
		}
		return nil
	case ".enums":
		if catErr != nil {
			return catErr
		}
		for _, e := range cat.Enums {
			if strings.HasPrefix(strings.ToLower(e.Name), prefix) {
				fmt.Fprintln(stdout, e.Name)
			}
		}
		return nil
	case ".sequences":
		if catErr != nil {
			return catErr
		}
		for _, q := range cat.Sequences {
			if strings.HasPrefix(strings.ToLower(q.Name), prefix) {
				fmt.Fprintln(stdout, q.Name)
			}
		}
		return nil
	case ".views":
		if catErr != nil {
			return catErr
		}
		for name := range cat.Views {
			schema, base := cliSplitQualified(name)
			if schema == s.schema && strings.HasPrefix(strings.ToLower(base), prefix) {
				fmt.Fprintln(stdout, base)
			}
		}
		return nil
	case ".functions":
		for _, name := range engine.FunctionNames() {
			if strings.HasPrefix(strings.ToLower(name), prefix) {
				fmt.Fprintln(stdout, name)
			}
		}
		return nil
	case ".mounts":
		if catErr != nil {
			return catErr
		}
		for _, name := range cat.ExternalSchemas {
			fmt.Fprintf(stdout, "%s sqlite3\n", name)
		}
		return nil
	case ".use":
		if len(fields) < 2 {
			s.schema = "main"
			s.db.SetCurrentSchema("main")
			return nil
		}
		if catErr != nil {
			return catErr
		}
		target := strings.ToLower(fields[1])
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
		s.schema = target
		s.db.SetCurrentSchema(target)
		return nil
	default:
		return fmt.Errorf("unknown meta command %q", fields[0])
	}
}

func cliSplitQualified(name string) (string, string) {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "main", name
}

func (s *session) run(ctx context.Context, sqlText string, bail bool, stdout, stderr io.Writer) int {
	stmts, err := engine.SplitStatements(sqlText)
	if err != nil {
		printError(stderr, err)
		return exitError
	}
	for _, stmt := range stmts {
		if err := s.execute(ctx, stmt, stdout); err != nil {
			printError(stderr, err)
			if bail {
				return exitError
			}
		}
	}
	return exitOK
}

func (s *session) execute(ctx context.Context, stmt string, stdout io.Writer) error {
	upper := strings.ToUpper(strings.TrimSpace(stmt))
	// TODO(mainline): parseX does not consume BEGIN/START, so the CLI
	// intercepts transaction boundaries and drives engine.Tx directly.
	switch upper {
	case "BEGIN", "START TRANSACTION":
		if s.tx != nil {
			return errors.New("transaction already active")
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		s.tx = tx
		return nil
	case "COMMIT":
		if s.tx == nil {
			return errors.New("no active transaction")
		}
		err := s.tx.Commit()
		s.tx = nil
		return err
	case "ROLLBACK":
		if s.tx == nil {
			return errors.New("no active transaction")
		}
		err := s.tx.Rollback()
		s.tx = nil
		return err
	}
	if isQuerySQL(stmt) {
		var rs engine.ResultSet
		var err error
		if s.tx != nil {
			rs, err = s.tx.Query(ctx, stmt, nil)
		} else {
			rs, err = s.db.Query(ctx, stmt, nil)
		}
		if err != nil {
			return err
		}
		printResult(stdout, rs, s.db)
		return nil
	}
	if s.tx != nil {
		_, err := s.tx.Exec(ctx, stmt, nil)
		return err
	}
	_, err := s.db.Exec(ctx, stmt, nil)
	return err
}

func isQuerySQL(sqlText string) bool {
	s := strings.ToUpper(strings.TrimSpace(sqlText))
	if strings.HasPrefix(s, "SELECT") || strings.HasPrefix(s, "WITH") || strings.HasPrefix(s, "EXPLAIN") ||
		strings.HasPrefix(s, "SHOW") || strings.HasPrefix(s, "DESCRIBE") || strings.HasPrefix(s, "DESC ") ||
		strings.HasPrefix(s, "FIFO ") || strings.HasPrefix(s, "KV ") || strings.HasPrefix(s, "LOG SCAN ") {
		return true
	}
	return strings.Contains(s, " RETURNING")
}

func printResult(w io.Writer, rs engine.ResultSet, db *engine.DB) {
	if len(rs.Columns) == 0 {
		return
	}
	rows := make([][]string, 0, len(rs.Rows))
	widths := make([]int, len(rs.Columns))
	for i, c := range rs.Columns {
		widths[i] = runeLen(c)
	}
	for _, row := range rs.Rows {
		cells := make([]string, len(rs.Columns))
		for i := range rs.Columns {
			if i < len(row) {
				cells[i] = cellString(db, row[i])
			}
			if n := runeLen(cells[i]); n > widths[i] {
				widths[i] = n
			}
		}
		rows = append(rows, cells)
	}
	sep := make([]string, len(widths))
	for i, n := range widths {
		sep[i] = strings.Repeat("-", n)
	}
	fmt.Fprintln(w, tableLine(rs.Columns, widths))
	fmt.Fprintln(w, tableLine(sep, widths))
	for _, row := range rows {
		fmt.Fprintln(w, tableLine(row, widths))
	}
	fmt.Fprintf(w, "(%d rows)\n", len(rows))
}

func tableLine(cells []string, widths []int) string {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 {
			b.WriteString(" | ")
		}
		b.WriteString(c)
		for n := runeLen(c); n < widths[i]; n++ {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func cellString(db *engine.DB, v engine.Value) string {
	if v.IsNull() {
		return "NULL"
	}
	return db.DisplayString(v)
}

func runeLen(s string) int { return len([]rune(s)) }

func readInteractiveLine(br *bufio.Reader, out io.Writer, prompt string) (string, error) {
	var b strings.Builder
	for {
		c, err := br.ReadByte()
		if err != nil {
			if b.Len() > 0 {
				return b.String(), nil
			}
			return "", err
		}
		switch c {
		case 4, 26: // Ctrl+D / Windows Ctrl+Z
			if b.Len() == 0 {
				if out != nil {
					fmt.Fprint(out, "\r\x1b[2K")
				}
				return "", io.EOF
			}
			return b.String(), nil
		case 21: // Ctrl+U: erase the pending line
			b.Reset()
			if out != nil {
				fmt.Fprint(out, "\r\x1b[2K"+prompt)
			}
		case '\n':
			return b.String(), nil
		case '\r':
			continue
		case 8, 127:
			if b.Len() > 0 {
				s := b.String()
				_, n := utf8.DecodeLastRuneInString(s)
				b.Reset()
				b.WriteString(s[:len(s)-n])
			}
		default:
			b.WriteByte(c)
		}
	}
}

func shellHelp(w io.Writer) {
	fmt.Fprint(w, `SQL shell commands:
  .help               show this help
  .version            show engine version
  .quit / .exit       exit (also Ctrl+D)
  .schemas            list schemas
  .use [schema]       switch current schema (no arg: main)
  .tables [prefix]    list tables in current schema
  .spaces             list tablespaces (engine/name/page/file)
  .archives           list LOG archive records (source/archive/space/file)
  .enums [prefix]     list enum types
  .sequences [prefix] list sequences
  .views [prefix]     list views in current schema
  .functions [prefix] list built-in functions
  .mounts             list mounted external schemas

SQL:
  Enter SQL and press Return to execute.
  BEGIN / COMMIT / ROLLBACK manage transactions.
`)
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
