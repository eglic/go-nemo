// SPDX-License-Identifier: MIT

package engine

// Extended SQL parser. It follows the legacy engine's binder/planner naming but
// keeps the AST compact: one expression interface and one statement interface.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type xexpr interface{ xexprNode() }

type (
	litExpr   struct{ V Value }
	paramExpr struct{ I int }
	colExpr   struct {
		Table string
		Name  string
	}
	funcExpr struct {
		Name     string
		Args     []xexpr
		Star     bool
		Over     *overClause
		Distinct bool
	}
	binaryExpr struct {
		Op string
		L  xexpr
		R  xexpr
	}
	unaryExpr struct {
		Op string
		E  xexpr
	}
	castExpr struct {
		E xexpr
		T Type
	}
	arrayExpr struct {
		Items []xexpr
	}
	caseExpr struct {
		Whens [][2]xexpr
		Else  xexpr
	}
	inExpr struct {
		E    xexpr
		List []xexpr
		Not  bool
	}
	betweenExpr struct {
		E, Lo, Hi xexpr
		Not       bool
	}
	isNullExpr struct {
		E   xexpr
		Not bool
	}
	isBoolExpr struct {
		E     xexpr
		Value bool
		Not   bool
	}
	likeExpr struct {
		E, Pattern xexpr
		Not        bool
		I          bool // ILIKE: case-insensitive matching
	}
	matchExpr struct {
		E       xexpr
		Pattern string
		Re      *regexp.Regexp
		Not     bool
	}
	prefixExpr struct {
		E, Pattern xexpr
		Not        bool
		Suffix     bool
	}
)

func (*litExpr) xexprNode()     {}
func (*paramExpr) xexprNode()   {}
func (*colExpr) xexprNode()     {}
func (*funcExpr) xexprNode()    {}
func (*binaryExpr) xexprNode()  {}
func (*unaryExpr) xexprNode()   {}
func (*castExpr) xexprNode()    {}
func (*arrayExpr) xexprNode()   {}
func (*caseExpr) xexprNode()    {}
func (*inExpr) xexprNode()      {}
func (*betweenExpr) xexprNode() {}
func (*isNullExpr) xexprNode()  {}
func (*isBoolExpr) xexprNode()  {}
func (*likeExpr) xexprNode()    {}
func (*matchExpr) xexprNode()   {}
func (*prefixExpr) xexprNode()  {}

type overClause struct {
	OrderBy   []xorder
	Partition []xexpr
	Frame     *windowFrame
}

type windowFrame struct {
	Unit  string // ROWS or RANGE
	Start frameBound
	End   frameBound
}

type frameBound struct {
	Kind   string // unbounded preceding/following, current row, preceding, following
	Offset xexpr
}

type xorder struct {
	E          xexpr
	Desc       bool
	NullsFirst *bool
}

type xproj struct {
	E     xexpr
	Alias string
	Star  bool
	Table string
}

type xtable struct {
	Name  string
	Alias string
	Join  string // "", INNER, LEFT, RIGHT, FULL, CROSS
	On    xexpr
	Using []string
	Sub   *xselect
	JSON  *xjsonTable
}

// xjsonTable is the JSON_TABLE table function: source JSON + path + columns.
type xjsonTable struct {
	Source xexpr
	Path   string
	Cols   []xjsonTableCol
}

type xjsonTableCol struct {
	Name string
	Type Type
	Path string
}

type xcte struct {
	Name  string
	Cols  []string
	Query *xselect
}

type xselect struct {
	CTEs     []xcte
	Distinct bool
	Proj     []xproj
	From     []xtable
	Where    xexpr
	GroupBy  []xexpr
	Having   xexpr
	OrderBy  []xorder
	Limit    xexpr
	Offset   xexpr
	Fetch    xexpr
	SetOp    string
	SetAll   bool
	SetRight *xselect
}

type xinsert struct {
	Table        string
	Cols         []string
	Values       [][]xexpr
	Select       *xselect
	Returning    []xproj
	Conflict     string
	ConflictCols []string
	ConflictSets []xset
}

type xupdate struct {
	Table     string
	Sets      []xset
	Where     xexpr
	Returning []xproj
}

type xset struct {
	Col string
	E   xexpr
}

type xdelete struct {
	Table     string
	Where     xexpr
	Returning []xproj
}

type xddl struct {
	Kind               string // CREATE_TABLE, DROP_TABLE, ALTER_TABLE, CREATE_INDEX, ...
	Name               string
	NewName            string
	IfNotExists        bool
	IfExists           bool
	Columns            []Column
	UniqueCols         []string
	IndexCols          []string
	Unique             bool
	TableComment       string
	HasTableComment    bool
	TableUniques       [][]string
	TablePrimaryKey    []string
	Actions            []xalterAction
	ViewSQL            string
	Seq                *Sequence
	EnumValues         []string
	EnumComments       []string
	EnumCaseMode       string
	EnumComment        string
	EnumAction         string // ADD_CASE, RENAME_CASE, DROP_CASE
	EnumCase           string
	EnumNewCase        string
	EnumCaseComment    string
	EnumCaseCommentSet bool
	EnumReplaceWith    string // DROP_CASE target label, or VARCHAR for DROP_TYPE
	JSONKey            string
	JSONFields         []JSONFieldDef
	JSONAddField       *JSONFieldDef
	JSONFieldOp        string // ADD/MODIFY/DROP for ALTER JSON TABLE
	JSONDropField      string
	AllowExtra         bool
	Extra              string
	FIFOCapacity       int
	FIFODelay          int
	FIFODelaySet       bool
	FIFOLease          int
	FIFORetry          int
	FIFORetrySet       bool
	FIFOFailAction     uint8
	Space              string
	SpaceEngine        string
	Log                bool
	LogSegment         int
	LogIndexes         [][]string
	SchemaSpace        string
	SchemaEngine       string
	SchemaAttach       bool
	FunctionSig        string
	FunctionBody       string
}

type xalterAction struct {
	Op          string // ADD, DROP, RENAME_COL, RENAME_TABLE, ALTER_COL
	Col         string
	NewName     string
	Column      Column
	SetNullable bool // ALTER COLUMN: whether the nullable flag was specified
}

type xstmt interface{ xstmtNode() }

func (*xselect) xstmtNode()  {}
func (*xinsert) xstmtNode()  {}
func (*xupdate) xstmtNode()  {}
func (*xdelete) xstmtNode()  {}
func (*xddl) xstmtNode()     {}
func (*xcontrol) xstmtNode() {}
func (*xspace) xstmtNode()   {}
func (*xrotate) xstmtNode()  {}
func (*xlogscan) xstmtNode() {}
func (*xexplain) xstmtNode() {}
func (*xshow) xstmtNode()    {}
func (*xfifo) xstmtNode()    {}

type xcontrol struct{ Kind, Name, Value string }

// xspace is CREATE/DROP/ALTER/FORMAT SPACE (TABLESPACE alias).
type xspace struct {
	Kind        string
	Engine      string
	Name        string
	Page        int
	As          string
	IfNotExists bool
	Comment     string
}

type xrotate struct {
	Name   string
	Before string
	Engine string
	Space  string
}

// xlogscan is a segment-pruned LOG table scan. SELECT still materialises;
// LOG SCAN is the explicit pagination/range path while streaming SELECT lands.
type xlogscan struct {
	Name   string
	From   int64
	To     int64
	Limit  int
	Offset int
}

type xshow struct{ Kind, Schema, Name string }

// xfifo is FIFO POP / FIFO STAT. POP is the only destructive dequeue path;
// SELECT on a queue is read-only management.
type xfifo struct {
	Kind    string // POP/PEEK/STAT/CLAIM/ACK/FAIL/FAILED/FAILED_DROP/RETRY
	Name    string
	Limit   int
	Timeout int
	MsgID   uint64
	Token   uint64
	Action  uint8 // 0=queue default, 1=drop, 2=failed
}

// xexplain wraps a statement so the executor can report a plan instead of
// executing it. EXPLAIN used to be a control statement with no operand, which
// made the trailing-token check reject "EXPLAIN SELECT ...".
type xexplain struct{ Stmt xstmt }

type xparser struct {
	toks         []token
	pos          int
	params       int
	pendingJoins []xtable
	kvTable      bool
	inCheck      bool
}

func (p *xparser) cur() token {
	if p.pos >= len(p.toks) {
		return token{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *xparser) next() token {
	t := p.cur()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *xparser) sym(s string) bool {
	t := p.cur()
	return t.kind == tokSymbol && strings.EqualFold(t.text, s)
}

func (p *xparser) acceptSym(s string) bool {
	if p.sym(s) {
		p.next()
		return true
	}
	return false
}

func (p *xparser) expectSym(s string) error {
	if !p.acceptSym(s) {
		return fmt.Errorf("expected %q, got %q", s, p.cur().text)
	}
	return nil
}

func (p *xparser) kw(s string) bool {
	t := p.cur()
	return t.kind == tokIdent && strings.EqualFold(t.text, s)
}

func (p *xparser) acceptKw(s string) bool {
	if p.kw(s) {
		p.next()
		return true
	}
	return false
}

func (p *xparser) anyKw(names ...string) bool {
	for _, n := range names {
		if p.kw(n) {
			return true
		}
	}
	return false
}

func (p *xparser) expectKw(s string) error {
	if !p.acceptKw(s) {
		return fmt.Errorf("expected %s, got %q", s, p.cur().text)
	}
	return nil
}

func (p *xparser) ident() (string, error) {
	t := p.next()
	if t.kind != tokIdent && t.kind != tokString {
		return "", fmt.Errorf("expected identifier, got %q", t.text)
	}
	return t.text, nil
}

func (p *xparser) qualifiedName() (string, string, error) {
	first, err := p.ident()
	if err != nil {
		return "", "", err
	}
	if p.acceptSym(".") {
		second, err := p.ident()
		if err != nil {
			return "", "", err
		}
		return first, second, nil
	}
	return "", first, nil
}

// schemaName folds a possibly-qualified identifier into the internal table
// key. Unqualified names stay unchanged for backward compatibility.
func schemaName(qualifier, name string) string {
	q, n := strings.ToLower(qualifier), strings.ToLower(name)
	// main is the default namespace; "main.t" and "t" are the same table.
	if q == "" || q == "main" {
		return n
	}
	return q + "." + n
}

func (p *xparser) parseCreateSpace(engine string) (xstmt, bool, error) {
	if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
		return nil, false, nil
	}
	ifNotExists := false
	if p.acceptKw("IF") {
		if err := p.expectKw("NOT"); err != nil {
			return nil, true, err
		}
		if err := p.expectKw("EXISTS"); err != nil {
			return nil, true, err
		}
		ifNotExists = true
	}
	name, err := p.ident()
	if err != nil {
		return nil, true, err
	}
	s := &xspace{Kind: "CREATE", Engine: engine, Name: strings.ToLower(name), IfNotExists: ifNotExists}
	for {
		if p.acceptKw("PAGE") {
			n, err := strconv.Atoi(p.next().text)
			if err != nil {
				return nil, true, fmt.Errorf("PAGE expects a number")
			}
			s.Page = n
			continue
		}
		if p.acceptKw("COMMENT") {
			t := p.next()
			if t.kind != tokString {
				return nil, true, fmt.Errorf("SPACE COMMENT expects a string")
			}
			s.Comment = t.text
			continue
		}
		break
	}
	return s, true, nil
}

func (p *xparser) parseDropSpace(engine string) (xstmt, bool, error) {
	if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
		return nil, false, nil
	}
	name, err := p.ident()
	if err != nil {
		return nil, true, err
	}
	return &xspace{Kind: "DROP", Engine: engine, Name: strings.ToLower(name)}, true, nil
}

func (p *xparser) parseLogScan() (xstmt, error) {
	if err := p.expectKw("SCAN"); err != nil {
		return nil, err
	}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s := &xlogscan{Name: strings.ToLower(name)}
	for p.cur().kind != tokEOF && !p.sym(";") {
		switch {
		case p.acceptKw("FROM"):
			n, err := strconv.ParseInt(p.next().text, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("LOG SCAN FROM expects an integer timestamp")
			}
			s.From = n
		case p.acceptKw("TO"):
			n, err := strconv.ParseInt(p.next().text, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("LOG SCAN TO expects an integer timestamp")
			}
			s.To = n
		case p.acceptKw("LIMIT"):
			n, err := strconv.Atoi(p.next().text)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("LOG SCAN LIMIT expects a positive number")
			}
			s.Limit = n
		case p.acceptKw("OFFSET"):
			n, err := strconv.Atoi(p.next().text)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("LOG SCAN OFFSET expects a non-negative number")
			}
			s.Offset = n
		default:
			return nil, fmt.Errorf("unexpected LOG SCAN option %q", p.cur().text)
		}
	}
	return s, nil
}

func (p *xparser) parseRotate() (xstmt, error) {
	p.acceptKw("LOG")
	if err := p.expectKw("TABLE"); err != nil {
		return nil, err
	}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	if !p.acceptKw("BEFORE") {
		return nil, fmt.Errorf("ROTATE LOG TABLE expects BEFORE 'YYYY-MM-DD'")
	}
	t := p.next()
	if t.kind != tokString {
		return nil, fmt.Errorf("BEFORE expects a date string")
	}
	s := &xrotate{Name: strings.ToLower(name), Before: t.text}
	if p.acceptKw("IN") {
		s.Engine = "log"
		if p.anyKw("NEMO", "JSON", "FIFO", "LOG") {
			s.Engine = strings.ToLower(p.next().text)
		}
		if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
			return nil, fmt.Errorf("ROTATE expects SPACE after IN")
		}
		sp, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.Space = strings.ToLower(sp)
	}
	return s, nil
}

func (p *xparser) parseFormat() (xstmt, error) {
	engine := "nemo"
	if p.anyKw("NEMO", "JSON", "FIFO", "LOG") {
		engine = strings.ToLower(p.next().text)
	}
	if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
		return nil, fmt.Errorf("FORMAT expects SPACE")
	}
	name, err := p.ident()
	if err != nil {
		return nil, err
	}
	if err := p.expectKw("AS"); err != nil {
		return nil, err
	}
	as, err := p.ident()
	if err != nil {
		return nil, err
	}
	s := &xspace{Kind: "FORMAT", Engine: engine, Name: strings.ToLower(name), As: strings.ToLower(as)}
	if p.acceptKw("PAGE") {
		n, err := strconv.Atoi(p.next().text)
		if err != nil {
			return nil, fmt.Errorf("PAGE expects a number")
		}
		s.Page = n
	}
	return s, nil
}

func (p *xparser) parseAlterSpace(engine string) (xstmt, bool, error) {
	if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
		return nil, false, nil
	}
	name, err := p.ident()
	if err != nil {
		return nil, true, err
	}
	if !p.acceptKw("PAGE") {
		return nil, true, fmt.Errorf("ALTER SPACE expects PAGE")
	}
	n, err := strconv.Atoi(p.next().text)
	if err != nil {
		return nil, true, fmt.Errorf("PAGE expects a number")
	}
	return &xspace{Kind: "ALTER", Engine: engine, Name: strings.ToLower(name), Page: n}, true, nil
}

func (p *xparser) qualifiedTableName() (string, error) {
	qualifier, name, err := p.qualifiedName()
	if err != nil {
		return "", err
	}
	return schemaName(qualifier, name), nil
}

// tokenizeX extends the original tokenizer with multi-character operators.
func tokenizeX(s string) ([]token, error) {
	runes := []rune(s)
	out := make([]token, 0, len(runes)/3)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '@' && i+1 < len(runes) && runes[i+1] == '@':
			i += 2
			start := i
			for i < len(runes) && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			out = append(out, token{kind: tokIdent, text: "@@" + string(runes[start:i])})
		case r == '-' && i+1 < len(runes) && runes[i+1] == '-':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
		case r == '/' && i+1 < len(runes) && runes[i+1] == '*':
			i += 2
			for i+1 < len(runes) && !(runes[i] == '*' && runes[i+1] == '/') {
				i++
			}
			i += 2
		case r == '\'' || r == '"' || r == '`':
			quote := r
			i++
			var b strings.Builder
			closed := false
			for i < len(runes) {
				if runes[i] == quote {
					if i+1 < len(runes) && runes[i+1] == quote {
						b.WriteRune(quote)
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				b.WriteRune(runes[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string literal")
			}
			if quote == '\'' {
				out = append(out, token{kind: tokString, text: b.String()})
			} else {
				out = append(out, token{kind: tokIdent, text: b.String()})
			}
		case unicode.IsDigit(r):
			start := i
			i++
			for i < len(runes) {
				c := runes[i]
				if unicode.IsDigit(c) || c == '.' || c == 'e' || c == 'E' {
					i++
					continue
				}
				if (c == '+' || c == '-') && (runes[i-1] == 'e' || runes[i-1] == 'E') {
					i++
					continue
				}
				break
			}
			out = append(out, token{kind: tokNumber, text: string(runes[start:i])})
		case unicode.IsLetter(r) || r == '_' || r == '$':
			start := i
			i++
			for i < len(runes) && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_' || runes[i] == '$') {
				i++
			}
			out = append(out, token{kind: tokIdent, text: string(runes[start:i])})
		default:
			two := ""
			if i+1 < len(runes) {
				two = string(runes[i : i+2])
			}
			switch two {
			case ">=", "<=", "<>", "!=", "||", "::":
				out = append(out, token{kind: tokSymbol, text: two})
				i += 2
			default:
				out = append(out, token{kind: tokSymbol, text: string(r)})
				i++
			}
		}
	}
	out = append(out, token{kind: tokEOF})
	return out, nil
}

func parseX(sql string) (xstmt, error) {
	toks, err := tokenizeX(sql)
	if err != nil {
		return nil, err
	}
	p := &xparser{toks: toks}
	if p.cur().kind == tokEOF {
		return nil, fmt.Errorf("empty SQL statement")
	}
	st, err := p.parseStatement()
	if err != nil {
		return nil, err
	}
	// Reject trailing tokens. Without this, "DELETE FROM t LIMIT 1" silently
	// became "DELETE FROM t" and destroyed whole tables. A single trailing
	// semicolon is accepted because the CLI and drivers pass statements with
	// one (e.g. "SAVEPOINT sp1;").
	p.acceptSym(";")
	if p.cur().kind != tokEOF {
		return nil, fmt.Errorf("unexpected trailing token %q", p.cur().text)
	}
	return st, nil
}

// parseStatement parses one statement without consuming a trailing semicolon
// or requiring EOF, so EXPLAIN can recursively parse its operand.
func (p *xparser) parseStatement() (xstmt, error) {
	var st xstmt
	var err error
	if p.acceptKw("COMMENT") {
		if err := p.expectKw("ON"); err != nil {
			return nil, err
		}
		kind := ""
		if p.acceptKw("TABLE") {
			kind = "TABLE"
		} else if p.acceptKw("COLUMN") {
			kind = "COLUMN"
		} else {
			return nil, fmt.Errorf("COMMENT ON expects TABLE or COLUMN")
		}
		var name string
		if kind == "COLUMN" {
			first, err := p.ident()
			if err != nil {
				return nil, err
			}
			parts := []string{strings.ToLower(first)}
			for p.acceptSym(".") {
				part, err := p.ident()
				if err != nil {
					return nil, err
				}
				parts = append(parts, strings.ToLower(part))
			}
			if len(parts) < 2 {
				return nil, fmt.Errorf("COMMENT ON COLUMN expects table.column")
			}
			name = strings.Join(parts, ".")
		} else {
			var err error
			name, err = p.qualifiedTableName()
			if err != nil {
				return nil, err
			}
		}
		if err := p.expectKw("IS"); err != nil {
			return nil, err
		}
		t := p.next()
		value := ""
		if t.kind == tokString {
			value = t.text
		} else if !strings.EqualFold(t.text, "NULL") {
			return nil, fmt.Errorf("COMMENT expects a string or NULL")
		}
		return &xcontrol{Kind: "COMMENT", Name: kind + ":" + name, Value: value}, nil
	}
	switch {
	case p.acceptKw("SHOW"):
		if err := p.expectKw("TABLES"); err != nil {
			return nil, err
		}
		schema := ""
		if p.acceptKw("FROM") || p.acceptKw("IN") {
			schema, err = p.ident()
			if err != nil {
				return nil, err
			}
		}
		return &xshow{Kind: "TABLES", Schema: strings.ToLower(schema)}, nil
	case p.acceptKw("DESCRIBE") || p.acceptKw("DESC"):
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		return &xshow{Kind: "DESCRIBE", Name: strings.ToLower(name)}, nil
	case p.kw("SELECT") || p.kw("WITH"):
		var ctes []xcte
		if p.acceptKw("WITH") {
			if p.acceptKw("RECURSIVE") {
				return nil, fmt.Errorf("recursive CTE is not supported")
			}
			for {
				name, err := p.ident()
				if err != nil {
					return nil, err
				}
				var names []string
				if p.acceptSym("(") {
					for !p.sym(")") && p.cur().kind != tokEOF {
						n, err := p.ident()
						if err != nil {
							return nil, err
						}
						names = append(names, strings.ToLower(n))
						if !p.acceptSym(",") {
							break
						}
					}
					if err := p.expectSym(")"); err != nil {
						return nil, err
					}
				}
				if err := p.expectKw("AS"); err != nil {
					return nil, err
				}
				if err := p.expectSym("("); err != nil {
					return nil, err
				}
				query, err := p.parseSelect()
				if err != nil {
					return nil, err
				}
				if err := p.expectSym(")"); err != nil {
					return nil, err
				}
				ctes = append(ctes, xcte{Name: strings.ToLower(name), Cols: names, Query: query})
				if !p.acceptSym(",") {
					break
				}
			}
		}
		if !p.kw("SELECT") {
			return nil, fmt.Errorf("WITH must be followed by SELECT")
		}
		st, err = p.parseSelect()
		if err == nil {
			if sel, ok := st.(*xselect); ok {
				sel.CTEs = ctes
			}
		}
	case p.acceptKw("INSERT"):
		st, err = p.parseInsert()
	case p.acceptKw("UPDATE"):
		st, err = p.parseUpdate()
	case p.acceptKw("DELETE"):
		st, err = p.parseDelete()
	case p.acceptKw("CREATE"):
		st, err = p.parseCreate()
	case p.acceptKw("DROP"):
		st, err = p.parseDrop()
	case p.acceptKw("ALTER"):
		st, err = p.parseAlter()
	case p.acceptKw("FORMAT"):
		st, err = p.parseFormat()
	case p.acceptKw("ROTATE"):
		st, err = p.parseRotate()
	case p.acceptKw("LOG"):
		st, err = p.parseLogScan()
	case p.anyKw("BEGIN", "START"):
		st = &xcontrol{Kind: "BEGIN"}
	case p.acceptKw("COMMIT"):
		st = &xcontrol{Kind: "COMMIT"}
	case p.acceptKw("ROLLBACK"):
		if p.acceptKw("TO") {
			p.acceptKw("SAVEPOINT")
			name, _ := p.ident()
			st = &xcontrol{Kind: "ROLLBACK_TO", Name: name}
		} else {
			st = &xcontrol{Kind: "ROLLBACK"}
		}
	case p.acceptKw("SAVEPOINT"):
		name, _ := p.ident()
		st = &xcontrol{Kind: "SAVEPOINT", Name: name}
	case p.acceptKw("RELEASE"):
		p.acceptKw("SAVEPOINT")
		name, _ := p.ident()
		st = &xcontrol{Kind: "RELEASE", Name: name}
	case p.acceptKw("EXPLAIN"):
		inner, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		st = &xexplain{Stmt: inner}
	case p.acceptKw("REMOUNT"):
		p.acceptKw("SCHEMA")
		if p.acceptKw("ALL") {
			st = &xcontrol{Kind: "REMOUNT_EXTERNAL"}
			break
		}
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		st = &xcontrol{Kind: "REMOUNT_EXTERNAL", Name: strings.ToLower(name)}
	case p.acceptKw("ANALYZE"):
		p.ident()
		st = &xcontrol{Kind: "ANALYZE"}
	case p.acceptKw("TRUNCATE"):
		logTable := p.acceptKw("LOG")
		p.acceptKw("TABLE")
		name, _ := p.qualifiedTableName()
		kind := "TRUNCATE_TABLE"
		if logTable {
			kind = "TRUNCATE_LOG_TABLE"
		}
		st = &xddl{Kind: kind, Name: name, Log: logTable}
	case p.acceptKw("FIFO"):
		kind := ""
		switch {
		case p.acceptKw("POP"):
			kind = "POP"
		case p.acceptKw("PEEK"):
			kind = "PEEK"
		case p.acceptKw("STAT"):
			kind = "STAT"
		case p.acceptKw("CLAIM"):
			kind = "CLAIM"
		case p.acceptKw("ACK"):
			kind = "ACK"
		case p.acceptKw("FAIL"):
			kind = "FAIL"
		case p.acceptKw("FAILED"):
			if p.acceptKw("DROP") {
				kind = "FAILED_DROP"
			} else {
				kind = "FAILED"
			}
		case p.acceptKw("RETRY"):
			kind = "RETRY"
		default:
			return nil, fmt.Errorf("FIFO expects POP/PEEK/STAT/CLAIM/ACK/FAIL/FAILED/RETRY")
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s := &xfifo{Kind: kind, Name: strings.ToLower(name), Limit: 1}
		switch kind {
		case "POP", "PEEK", "CLAIM":
			if p.acceptKw("LIMIT") {
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 {
					return nil, fmt.Errorf("invalid FIFO %s LIMIT", kind)
				}
				s.Limit = n
			}
			if kind == "CLAIM" && p.acceptKw("TIMEOUT") {
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 || n > fifoMaxLease {
					return nil, fmt.Errorf("FIFO TIMEOUT expects 1..%d", fifoMaxLease)
				}
				s.Timeout = n
			}
		case "ACK", "FAIL", "FAILED_DROP", "RETRY":
			msgID, err := p.parseMsgID()
			if err != nil {
				return nil, err
			}
			s.MsgID = msgID
			if kind == "ACK" || kind == "FAIL" {
				if err := p.expectKw("TOKEN"); err != nil {
					return nil, err
				}
				t := p.next()
				token, err := strconv.ParseUint(t.text, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("invalid FIFO TOKEN %q", t.text)
				}
				s.Token = token
			}
			if kind == "FAIL" {
				switch {
				case p.acceptKw("DROP"):
					s.Action = 1
				case p.acceptKw("FAILED"):
					s.Action = 2
				case p.acceptKw("REQUEUE"):
					s.Action = 3
				}
			}
		case "FAILED":
			s.Limit = 0 // 默认返回全部失败消息
			if p.acceptKw("LIMIT") {
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 {
					return nil, fmt.Errorf("invalid FIFO FAILED LIMIT")
				}
				s.Limit = n
			}
		}
		st = s
	case p.acceptKw("VACUUM"):
		v := &xcontrol{Kind: "VACUUM"}
		if p.acceptKw("FULL") {
			v.Value = "full"
		}
		if p.cur().kind == tokIdent {
			v.Name = strings.ToLower(p.next().text)
		}
		st = v
	case p.acceptKw("CHECKPOINT"):
		st = &xcontrol{Kind: "CHECKPOINT"}
	case p.acceptKw("SET"):
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(strings.ToLower(name), "@@") {
			return nil, fmt.Errorf("SET only supports @@system variables")
		}
		p.acceptSym("=")
		t := p.next()
		if t.kind != tokIdent && t.kind != tokNumber && t.kind != tokString {
			return nil, fmt.Errorf("SET @@%s expects ON/OFF/1/0", strings.TrimPrefix(name, "@@"))
		}
		st = &xcontrol{Kind: "SET_VAR", Name: strings.ToLower(strings.TrimPrefix(name, "@@")), Value: t.text}
	default:
		return nil, fmt.Errorf("unsupported SQL statement %q", p.cur().text)
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

func (p *xparser) parseSelect() (*xselect, error) {
	p.acceptKw("SELECT")
	s := &xselect{}
	if p.acceptKw("DISTINCT") {
		s.Distinct = true
	}
	for {
		proj, err := p.parseProjection()
		if err != nil {
			return nil, err
		}
		s.Proj = append(s.Proj, proj)
		if !p.acceptSym(",") {
			break
		}
	}
	if p.acceptKw("FROM") {
		for {
			ref, err := p.parseTableRef()
			if err != nil {
				return nil, err
			}
			s.From = append(s.From, ref)
			s.From = append(s.From, p.pendingJoins...)
			p.pendingJoins = nil
			if !p.acceptSym(",") {
				break
			}
		}
	}
	if p.acceptKw("WHERE") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Where = e
	}
	if p.acceptKw("GROUP") {
		if err := p.expectKw("BY"); err != nil {
			return nil, err
		}
		for {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			s.GroupBy = append(s.GroupBy, e)
			if !p.acceptSym(",") {
				break
			}
		}
	}
	if p.acceptKw("HAVING") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Having = e
	}
	if p.acceptSym(")") {
		p.pos--
	}
	if p.acceptKw("ORDER") {
		if err := p.expectKw("BY"); err != nil {
			return nil, err
		}
		for {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			o := xorder{E: e}
			if p.acceptKw("DESC") {
				o.Desc = true
			} else {
				p.acceptKw("ASC")
			}
			if p.acceptKw("NULLS") {
				first := p.acceptKw("FIRST")
				if !first {
					p.acceptKw("LAST")
				}
				o.NullsFirst = &first
			}
			s.OrderBy = append(s.OrderBy, o)
			if !p.acceptSym(",") {
				break
			}
		}
	}
	if p.acceptKw("LIMIT") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Limit = e
		if p.acceptSym(",") {
			e2, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			s.Offset, s.Limit = s.Limit, e2
		}
	}
	if p.acceptKw("OFFSET") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Offset = e
		p.acceptKw("ROWS")
		p.acceptKw("ROW")
	}
	if p.acceptKw("FETCH") {
		p.acceptKw("FIRST")
		p.acceptKw("NEXT")
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.acceptKw("ROWS")
		p.acceptKw("ROW")
		p.acceptKw("ONLY")
		s.Fetch = e
	}
	for _, op := range []string{"UNION", "INTERSECT", "EXCEPT"} {
		if p.acceptKw(op) {
			s.SetOp = op
			s.SetAll = p.acceptKw("ALL")
			if p.acceptKw("DISTINCT") {
				s.SetAll = false
			}
			right, err := p.parseSelect()
			if err != nil {
				return nil, err
			}
			s.SetRight = right
			break
		}
	}
	return s, nil
}

func (p *xparser) parseProjection() (xproj, error) {
	if p.acceptSym("*") {
		return xproj{Star: true}, nil
	}
	if p.cur().kind == tokIdent && p.cur().text == "*" {
		p.next()
		return xproj{Star: true}, nil
	}
	if p.acceptSym("+") || p.acceptSym("-") {
		p.pos--
	}
	e, err := p.parseExpr()
	if err != nil {
		return xproj{}, err
	}
	proj := xproj{E: e}
	if p.acceptKw("AS") {
		proj.Alias, err = p.ident()
		if err != nil {
			return proj, err
		}
	} else if p.cur().kind == tokIdent && !p.isClauseKeyword(p.cur().text) {
		proj.Alias = p.next().text
	}
	return proj, nil
}

func (p *xparser) isClauseKeyword(s string) bool {
	switch strings.ToUpper(s) {
	case "FROM", "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "FETCH",
		"UNION", "INTERSECT", "EXCEPT", "JOIN", "INNER", "LEFT", "RIGHT", "FULL",
		"CROSS", "ON", "USING", "AS", "ASC", "DESC", "SET", "VALUES", "RETURNING",
		"INTO", "SELECT", "AND", "OR", "WHEN", "THEN", "ELSE", "END", "ROWS", "ROW":
		return true
	}
	return false
}

func (p *xparser) parseTableRef() (xtable, error) {
	ref := xtable{}
	if p.acceptSym("(") {
		sub, err := p.parseSelect()
		if err != nil {
			return ref, err
		}
		if err := p.expectSym(")"); err != nil {
			return ref, err
		}
		ref.Sub = sub
	} else if p.cur().kind == tokIdent && strings.EqualFold(p.cur().text, "JSON_TABLE") {
		p.next()
		jt, err := p.parseJSONTableArgs()
		if err != nil {
			return ref, err
		}
		ref.JSON = jt
	} else {
		name, err := p.qualifiedTableName()
		if err != nil {
			return ref, err
		}
		ref.Name = strings.ToLower(name)
	}
	if p.acceptKw("AS") {
		ref.Alias, _ = p.ident()
	} else if p.cur().kind == tokIdent && !p.isClauseKeyword(p.cur().text) &&
		!p.anyKw("JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "ON", "USING") {
		ref.Alias = p.next().text
	}
	for {
		join := ""
		switch {
		case p.acceptKw("INNER"):
			p.acceptKw("JOIN")
			join = "INNER"
		case p.acceptKw("LEFT"):
			p.acceptKw("OUTER")
			p.acceptKw("JOIN")
			join = "LEFT"
		case p.acceptKw("RIGHT"):
			p.acceptKw("OUTER")
			p.acceptKw("JOIN")
			join = "RIGHT"
		case p.acceptKw("FULL"):
			p.acceptKw("OUTER")
			p.acceptKw("JOIN")
			join = "FULL"
		case p.acceptKw("CROSS"):
			p.acceptKw("JOIN")
			join = "CROSS"
		case p.acceptKw("JOIN"):
			join = "INNER"
		default:
			return ref, nil
		}
		right, err := p.parseTableRef()
		if err != nil {
			return ref, err
		}
		right.Join = join
		if p.acceptKw("ON") {
			right.On, err = p.parseExpr()
			if err != nil {
				return ref, err
			}
		} else if p.acceptKw("USING") {
			if err := p.expectSym("("); err != nil {
				return ref, err
			}
			for {
				col, err := p.ident()
				if err != nil {
					return ref, err
				}
				right.Using = append(right.Using, strings.ToLower(col))
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym(")"); err != nil {
				return ref, err
			}
		}
		p.pendingJoins = append(p.pendingJoins, right)
	}
}

// pendingJoins lets parseTableRef return one ref at a time while still
// collecting the JOINs that follow it.
func (p *xparser) parseInsert() (*xinsert, error) {
	if err := p.expectKw("INTO"); err != nil {
		return nil, err
	}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s := &xinsert{Table: strings.ToLower(name)}
	if p.acceptSym("(") {
		for {
			col, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.Cols = append(s.Cols, strings.ToLower(col))
			if !p.acceptSym(",") {
				break
			}
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
	}
	if p.acceptKw("SELECT") {
		sel, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		s.Select = sel
	} else if p.acceptKw("VALUES") {
		for {
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			row := []xexpr{}
			for {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				row = append(row, e)
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			s.Values = append(s.Values, row)
			if !p.acceptSym(",") {
				break
			}
		}
	}
	if p.acceptKw("ON") {
		p.acceptKw("CONFLICT")
		if p.acceptSym("(") {
			for {
				col, err := p.ident()
				if err != nil {
					return nil, err
				}
				s.ConflictCols = append(s.ConflictCols, strings.ToLower(col))
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
		}
		if p.acceptKw("DO") {
			if p.acceptKw("NOTHING") {
				s.Conflict = "NOTHING"
			} else if p.acceptKw("UPDATE") {
				s.Conflict = "UPDATE"
				p.acceptKw("SET")
				for {
					col, err := p.ident()
					if err != nil {
						return nil, err
					}
					if err := p.expectSym("="); err != nil {
						return nil, err
					}
					e, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					s.ConflictSets = append(s.ConflictSets, xset{Col: strings.ToLower(col), E: e})
					if !p.acceptSym(",") {
						break
					}
				}
			}
		}
	}
	if p.acceptKw("RETURNING") {
		s.Returning, err = p.parseProjectionList()
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *xparser) parseProjectionList() ([]xproj, error) {
	var out []xproj
	for {
		proj, err := p.parseProjection()
		if err != nil {
			return nil, err
		}
		out = append(out, proj)
		if !p.acceptSym(",") {
			break
		}
	}
	return out, nil
}

func (p *xparser) parseUpdate() (*xupdate, error) {
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s := &xupdate{Table: strings.ToLower(name)}
	if err := p.expectKw("SET"); err != nil {
		return nil, err
	}
	for {
		col, err := p.ident()
		if err != nil {
			return nil, err
		}
		for p.acceptSym(".") {
			part, err := p.ident()
			if err != nil {
				return nil, err
			}
			col += "." + part
		}
		if err := p.expectSym("="); err != nil {
			return nil, err
		}
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Sets = append(s.Sets, xset{Col: strings.ToLower(col), E: e})
		if !p.acceptSym(",") {
			break
		}
	}
	if p.acceptKw("WHERE") {
		s.Where, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw("RETURNING") {
		s.Returning, err = p.parseProjectionList()
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *xparser) parseDelete() (*xdelete, error) {
	p.acceptKw("FROM")
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s := &xdelete{Table: strings.ToLower(name)}
	if p.acceptKw("WHERE") {
		s.Where, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	if p.acceptKw("RETURNING") {
		s.Returning, err = p.parseProjectionList()
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *xparser) parseMsgID() (uint64, error) {
	name, err := p.ident()
	if err != nil {
		return 0, err
	}
	if strings.EqualFold(name, "__msg_id") || strings.EqualFold(name, "msg_id") || strings.EqualFold(name, "id") {
		p.acceptSym("=")
		t := p.next()
		v, err := strconv.ParseUint(t.text, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid FIFO message id %q", t.text)
		}
		return v, nil
	}
	v, err := strconv.ParseUint(name, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("FIFO expects __msg_id = <n>")
	}
	return v, nil
}

// parseInSpaceClause parses "IN [ENGINE] SPACE name" for CREATE TABLE forms.
func (p *xparser) parseInSpaceClause(s *xddl, defaultEngine string) error {
	if !p.acceptKw("IN") {
		return nil
	}
	engine := defaultEngine
	switch {
	case p.acceptKw("NEMO"):
		engine = "nemo"
	case p.acceptKw("JSON"):
		engine = "json"
	case p.acceptKw("FIFO"):
		engine = "fifo"
	case p.acceptKw("LOG"):
		engine = "log"
	}
	if err := p.expectKw("SPACE"); err != nil {
		return err
	}
	name, err := p.ident()
	if err != nil {
		return err
	}
	s.SpaceEngine = engine
	s.Space = strings.ToLower(name)
	return nil
}

func (p *xparser) parseCreate() (xstmt, error) {
	if p.acceptKw("OR") {
		p.acceptKw("REPLACE")
	}
	if st, ok, err := p.parseCreateSpace("nemo"); ok {
		return st, err
	}
	if p.acceptKw("FUNCTION") {
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("AS"); err != nil {
			return nil, err
		}
		t := p.next()
		if t.kind != tokString {
			return nil, fmt.Errorf("CREATE FUNCTION AS expects a string")
		}
		s := &xddl{Kind: "CREATE_FUNCTION", Name: strings.ToLower(name), FunctionBody: t.text}
		if p.acceptKw("SIGNATURE") {
			t := p.next()
			if t.kind != tokString {
				return nil, fmt.Errorf("SIGNATURE expects a string")
			}
			s.FunctionSig = t.text
		}
		return s, nil
	}
	if p.acceptKw("FIFO") {
		if st, ok, err := p.parseCreateSpace("fifo"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		s := &xddl{Kind: "CREATE_FIFO_TABLE"}
		if p.acceptKw("IF") {
			if err := p.expectKw("NOT"); err != nil {
				return nil, err
			}
			if err := p.expectKw("EXISTS"); err != nil {
				return nil, err
			}
			s.IfNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		if err := p.expectSym("("); err != nil {
			return nil, err
		}
		for {
			if p.cur().kind == tokEOF {
				return nil, fmt.Errorf("unterminated CREATE FIFO TABLE")
			}
			if p.sym(")") {
				break
			}
			col, err := p.parseColumnDef()
			if err != nil {
				return nil, err
			}
			s.Columns = append(s.Columns, col)
			if p.acceptSym(",") {
				continue
			}
			break
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		if err := p.parseInSpaceClause(s, "fifo"); err != nil {
			return nil, err
		}
		for {
			switch {
			case p.acceptKw("CAPACITY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 || n > 1000000000 {
					return nil, fmt.Errorf("FIFO CAPACITY expects 1..1000000000")
				}
				s.FIFOCapacity = n
			case p.acceptKw("DELAY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n < 0 || n > fifoMaxDelay {
					return nil, fmt.Errorf("FIFO DELAY expects 0..%d seconds", fifoMaxDelay)
				}
				s.FIFODelay = n
				s.FIFODelaySet = true
			case p.acceptKw("LEASE"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 || n > fifoMaxLease {
					return nil, fmt.Errorf("FIFO LEASE expects 1..%d seconds", fifoMaxLease)
				}
				s.FIFOLease = n
			case p.acceptKw("RETRY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n < 0 || n > 1000000 {
					return nil, fmt.Errorf("FIFO RETRY expects 0..1000000")
				}
				s.FIFORetry = n
				s.FIFORetrySet = true
			case p.acceptKw("FAIL_ACTION"):
				p.acceptSym("=")
				t := p.next()
				action, ok := parseFIFOFailAction(strings.ToUpper(t.text))
				if !ok {
					return nil, fmt.Errorf("FIFO FAIL_ACTION expects REQUEUE|DROP|FAILED")
				}
				s.FIFOFailAction = action
			default:
				return s, nil
			}
		}
	}
	if p.acceptKw("JSON") {
		if st, ok, err := p.parseCreateSpace("json"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		ifNotExists := false
		if p.acceptKw("IF") {
			if err := p.expectKw("NOT"); err != nil {
				return nil, err
			}
			if err := p.expectKw("EXISTS"); err != nil {
				return nil, err
			}
			ifNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("PROTOTYPE"); err != nil {
			return nil, err
		}
		if err := p.expectSym("{"); err != nil {
			return nil, err
		}
		s := &xddl{Kind: "CREATE_JSON_TABLE", Name: strings.ToLower(name), IfNotExists: ifNotExists}
		for !p.sym("}") && p.cur().kind != tokEOF {
			f, err := p.parseJSONField()
			if err != nil {
				return nil, err
			}
			s.JSONFields = append(s.JSONFields, f)
			if !p.acceptSym(",") {
				break
			}
		}
		if err := p.expectSym("}"); err != nil {
			return nil, err
		}
		if p.acceptKw("ALLOW") {
			if err := p.expectKw("EXTRA"); err != nil {
				return nil, err
			}
			s.AllowExtra = true
		}
		if err := p.parseInSpaceClause(s, "json"); err != nil {
			return nil, err
		}
		if p.acceptKw("COMMENT") {
			t := p.next()
			if t.kind != tokString {
				return nil, fmt.Errorf("COMMENT expects a string")
			}
			s.TableComment = t.text
			s.HasTableComment = true
		}
		for _, f := range s.JSONFields {
			if f.Key {
				s.JSONKey = f.Name
			}
		}
		if s.JSONKey == "" {
			return nil, fmt.Errorf("JSON TABLE requires a PRIMARY KEY prototype field")
		}
		return s, nil
	}
	if p.acceptKw("TYPE") {
		ifNotExists := false
		if p.acceptKw("IF") {
			if err := p.expectKw("NOT"); err != nil {
				return nil, err
			}
			if err := p.expectKw("EXISTS"); err != nil {
				return nil, err
			}
			ifNotExists = true
		}
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("AS"); err != nil {
			return nil, err
		}
		if err := p.expectKw("ENUM"); err != nil {
			return nil, err
		}
		if err := p.expectSym("("); err != nil {
			return nil, err
		}
		s := &xddl{Kind: "CREATE_ENUM", Name: strings.ToLower(name), IfNotExists: ifNotExists}
		for !p.sym(")") && p.cur().kind != tokEOF {
			p.acceptKw("CASE")
			t := p.next()
			if t.kind != tokString {
				return nil, fmt.Errorf("ENUM values must be strings")
			}
			s.EnumValues = append(s.EnumValues, t.text)
			comment := ""
			if p.acceptKw("COMMENT") {
				c := p.next()
				if c.kind != tokString {
					return nil, fmt.Errorf("ENUM COMMENT expects a string")
				}
				comment = c.text
			}
			s.EnumComments = append(s.EnumComments, comment)
			if !p.acceptSym(",") {
				break
			}
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		for {
			if p.acceptKw("UPPER") {
				if s.EnumCaseMode != "" {
					return nil, fmt.Errorf("ENUM case mode specified more than once")
				}
				s.EnumCaseMode = "UPPER"
			} else if p.acceptKw("LOWER") {
				if s.EnumCaseMode != "" {
					return nil, fmt.Errorf("ENUM case mode specified more than once")
				}
				s.EnumCaseMode = "LOWER"
			} else if p.acceptKw("COMMENT") {
				c := p.next()
				if c.kind != tokString {
					return nil, fmt.Errorf("ENUM COMMENT expects a string")
				}
				s.EnumComment = c.text
			} else {
				break
			}
		}
		return s, nil
	}
	if p.acceptKw("SCHEMA") {
		s := &xddl{Kind: "CREATE_SCHEMA"}
		if p.acceptKw("IF") {
			p.acceptKw("NOT")
			p.acceptKw("EXISTS")
			s.IfNotExists = true
		}
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		if p.acceptKw("INTO") || p.acceptKw("IN") {
			s.SchemaEngine = "nemo"
			if p.anyKw("NEMO", "JSON", "FIFO", "LOG") {
				s.SchemaEngine = strings.ToLower(p.next().text)
			}
			if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
				return nil, fmt.Errorf("CREATE SCHEMA expects SPACE")
			}
			sp, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.SchemaSpace = strings.ToLower(sp)
		}
		return s, nil
	}
	createTable := false
	logTable := false
	kvTable := false
	if p.acceptKw("TABLE") {
		createTable = true
	} else if p.acceptKw("NEMO") {
		if st, ok, err := p.parseCreateSpace("nemo"); ok {
			return st, err
		}
		// CREATE NEMO TABLE 是默认引擎的显式写法，与 CREATE TABLE 同义。
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		createTable = true
	} else if p.acceptKw("LOG") {
		if st, ok, err := p.parseCreateSpace("log"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		createTable = true
		logTable = true
	} else if p.acceptKw("KV") {
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		createTable = true
		kvTable = true
	}
	if createTable {
		kind := "CREATE_TABLE"
		if logTable {
			kind = "CREATE_LOG_TABLE"
		}
		if kvTable {
			kind = "CREATE_KV_TABLE"
			p.kvTable = true
		}
		s := &xddl{Kind: kind, Log: logTable}
		if p.acceptKw("IF") {
			if err := p.expectKw("NOT"); err != nil {
				return nil, err
			}
			if err := p.expectKw("EXISTS"); err != nil {
				return nil, err
			}
			s.IfNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		if err := p.expectSym("("); err != nil {
			return nil, err
		}
		for {
			if p.cur().kind == tokEOF {
				return nil, fmt.Errorf("unterminated CREATE TABLE")
			}
			if p.acceptKw("CONSTRAINT") {
				if _, err := p.ident(); err != nil {
					return nil, err
				}
			}
			if p.acceptKw("PRIMARY") {
				if err := p.expectKw("KEY"); err != nil {
					return nil, err
				}
				cols, err := p.parseColumnList()
				if err != nil {
					return nil, err
				}
				s.TablePrimaryKey = cols
			} else if p.acceptKw("UNIQUE") {
				cols, err := p.parseColumnList()
				if err != nil {
					return nil, err
				}
				s.TableUniques = append(s.TableUniques, cols)
			} else if p.acceptKw("CHECK") {
				// Table-level CHECK is parsed but not enforced yet. Consume the
				// balanced expression so commas inside it do not split the
				// column list.
				if err := p.expectSym("("); err != nil {
					return nil, err
				}
				depth := 1
				for depth > 0 && p.cur().kind != tokEOF {
					t := p.next()
					if t.kind == tokSymbol && t.text == "(" {
						depth++
					} else if t.kind == tokSymbol && t.text == ")" {
						depth--
					}
				}
			} else if p.acceptKw("FOREIGN") {
				for p.cur().kind != tokEOF && !p.sym(",") && !p.sym(")") {
					p.next()
				}
			} else {
				col, err := p.parseColumnDef()
				if err != nil {
					return nil, err
				}
				s.Columns = append(s.Columns, col)
			}
			if p.acceptSym(",") {
				continue
			}
			break
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		if p.acceptKw("COMMENT") {
			p.acceptSym("=")
			t := p.next()
			if t.kind == tokString {
				s.TableComment = t.text
				s.HasTableComment = true
			} else {
				return nil, fmt.Errorf("COMMENT expects a string")
			}
		}
		if p.acceptKw("IN") {
			engine := "nemo"
			switch {
			case p.acceptKw("NEMO"):
				engine = "nemo"
			case p.acceptKw("JSON"):
				engine = "json"
			case p.acceptKw("FIFO"):
				engine = "fifo"
			case p.acceptKw("LOG"):
				engine = "log"
			}
			if err := p.expectKw("SPACE"); err != nil {
				return nil, err
			}
			name, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.SpaceEngine = engine
			s.Space = strings.ToLower(name)
		}
		if logTable {
			for p.cur().kind != tokEOF && !p.sym(";") {
				switch {
				case p.acceptKw("SEGMENT"):
					t := p.next()
					num := strings.TrimSuffix(strings.ToUpper(t.text), "B")
					mult := 1
					if strings.HasSuffix(num, "K") {
						mult = 1024
						num = strings.TrimSuffix(num, "K")
					}
					if strings.HasSuffix(num, "M") {
						mult = 1024 * 1024
						num = strings.TrimSuffix(num, "M")
					}
					if p.cur().kind == tokIdent {
						switch strings.ToUpper(p.cur().text) {
						case "K", "KB":
							mult = 1024
							p.next()
						case "M", "MB":
							mult = 1024 * 1024
							p.next()
						}
					}
					if n, err := strconv.Atoi(num); err == nil && n > 0 {
						s.LogSegment = n * mult
					}
				case p.acceptKw("INDEX"):
					if err := p.expectSym("("); err != nil {
						return nil, err
					}
					var cols []string
					for !p.sym(")") && p.cur().kind != tokEOF {
						c, err := p.ident()
						if err != nil {
							return nil, err
						}
						cols = append(cols, strings.ToLower(c))
						if !p.acceptSym(",") {
							break
						}
					}
					if err := p.expectSym(")"); err != nil {
						return nil, err
					}
					if len(cols) > 0 {
						s.LogIndexes = append(s.LogIndexes, cols)
					}
				default:
					return nil, fmt.Errorf("unexpected LOG TABLE option %q", p.cur().text)
				}
			}
		}
		return s, nil
	}
	if p.acceptKw("SEQUENCE") {
		s := &xddl{Kind: "CREATE_SEQUENCE"}
		if p.acceptKw("IF") {
			p.acceptKw("NOT")
			p.acceptKw("EXISTS")
			s.IfNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		seq := &Sequence{Name: strings.ToLower(name), StartWith: 1, CurrentVal: 1,
			IncrementBy: 1, MinVal: 1, MaxVal: 1<<63 - 1}
		for p.cur().kind != tokEOF && !p.sym(";") {
			switch {
			case p.acceptKw("START"):
				p.acceptKw("WITH")
				v, err := p.parseExpr()
				if err == nil {
					if lit, ok := v.(*litExpr); ok {
						seq.StartWith, seq.CurrentVal = int64(lit.V.I), int64(lit.V.I)
					}
				}
			case p.acceptKw("INCREMENT"):
				p.acceptKw("BY")
				v, err := p.parseExpr()
				if err == nil {
					if lit, ok := v.(*litExpr); ok {
						seq.IncrementBy = int64(lit.V.I)
					}
				}
			case p.acceptKw("MINVALUE"):
				v, _ := p.parseExpr()
				if lit, ok := v.(*litExpr); ok {
					seq.MinVal = int64(lit.V.I)
				}
			case p.acceptKw("MAXVALUE"):
				v, _ := p.parseExpr()
				if lit, ok := v.(*litExpr); ok {
					seq.MaxVal = int64(lit.V.I)
				}
			case p.acceptKw("CYCLE"):
				seq.IsCycle = true
			default:
				p.next()
			}
		}
		s.Seq = seq
		return s, nil
	}
	if p.acceptKw("VIEW") {
		s := &xddl{Kind: "CREATE_VIEW"}
		if p.acceptKw("IF") {
			p.acceptKw("NOT")
			p.acceptKw("EXISTS")
			s.IfNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		p.acceptKw("AS")
		parts := []string{}
		for p.cur().kind != tokEOF && !p.sym(";") {
			t := p.next()
			// tokString carries the literal without quotes; restore them so a
			// reparsed view keeps string arguments (e.g. nextval('s')) intact.
			if t.kind == tokString {
				parts = append(parts, "'"+strings.ReplaceAll(t.text, "'", "''")+"'")
			} else {
				parts = append(parts, t.text)
			}
		}
		s.ViewSQL = strings.Join(parts, " ")
		return s, nil
	}
	unique := p.acceptKw("UNIQUE")
	p.acceptKw("INDEX")
	s := &xddl{Kind: "CREATE_INDEX", Unique: unique}
	if p.acceptKw("IF") {
		p.acceptKw("NOT")
		p.acceptKw("EXISTS")
		s.IfNotExists = true
	}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s.Name = name
	if err := p.expectKw("ON"); err != nil {
		return nil, err
	}
	table, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s.Extra = strings.ToLower(table)
	if err := p.expectSym("("); err != nil {
		return nil, err
	}
	col, err := p.ident()
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(col, "$") {
		// JSON 引擎路径索引：CREATE INDEX i ON coll ($.a.b[*].c)
		path := col
		for p.acceptSym(".") {
			name, err := p.ident()
			if err != nil {
				return nil, err
			}
			path += "." + name
		}
		for p.acceptSym("[") {
			if p.acceptSym("*") {
				path += "[*]"
			} else {
				t := p.next()
				path += "[" + t.text + "]"
			}
			if err := p.expectSym("]"); err != nil {
				return nil, err
			}
		}
		s.NewName = path
	} else {
		cols := []string{strings.ToLower(col)}
		for p.acceptSym(",") {
			c, err := p.ident()
			if err != nil {
				return nil, err
			}
			cols = append(cols, strings.ToLower(c))
		}
		s.IndexCols = cols
		s.NewName = cols[0]
	}
	p.acceptSym(")")
	return s, nil
}

func (p *xparser) parseJSONField() (JSONFieldDef, error) {
	f := JSONFieldDef{}
	name, err := p.ident()
	if err != nil {
		return f, err
	}
	f.Name = strings.ToLower(name)
	if err := p.expectSym(":"); err != nil {
		return f, err
	}
	if p.cur().kind == tokIdent && strings.EqualFold(p.cur().text, "OBJECT") {
		p.next()
		p.acceptKw("ARRAY")
		f.ObjectArray = true
		f.Type = TypeJSONB
		if p.expectSym("{") == nil {
			for !p.sym("}") && p.cur().kind != tokEOF {
				child, err := p.parseJSONField()
				if err != nil {
					return f, err
				}
				f.Children = append(f.Children, child)
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym("}"); err != nil {
				return f, err
			}
		}
	} else if p.acceptSym("{") {
		// 嵌套对象也解析子字段（与 OBJECT ARRAY 一致）：原型校验/投影需要类型。
		f.Type = TypeJSONB
		for !p.sym("}") && p.cur().kind != tokEOF {
			child, err := p.parseJSONField()
			if err != nil {
				return f, err
			}
			f.Children = append(f.Children, child)
			if !p.acceptSym(",") {
				break
			}
		}
		if err := p.expectSym("}"); err != nil {
			return f, err
		}
	} else {
		full, err := p.parseTypeSpec()
		if err != nil {
			return f, err
		}
		f.Spec = full
		f.Type, err = ParseType(full)
		if err != nil {
			f.Type = TypeEnum
			f.EnumName = strings.ToLower(strings.TrimSpace(strings.Split(full, "(")[0]))
		}
	}
	for p.cur().kind == tokIdent {
		switch strings.ToUpper(p.cur().text) {
		case "REQUIRED":
			p.next()
			f.Required = true
		case "PRIMARY":
			p.next()
			p.acceptKw("KEY")
			f.Key = true
			f.Required = true
		case "DEFAULT":
			p.next()
			e, err := p.parseExpr()
			if err != nil {
				return f, err
			}
			if lit, ok := e.(*litExpr); ok {
				f.Default = lit.V
				f.HasDefault = true
			}
		case "COMMENT":
			p.next()
			t := p.next()
			if t.kind != tokString {
				return f, fmt.Errorf("COMMENT expects a string")
			}
			f.Comment = t.text
		default:
			return f, nil
		}
	}
	return f, nil
}

func (p *xparser) parseColumnList() ([]string, error) {
	if err := p.expectSym("("); err != nil {
		return nil, err
	}
	var out []string
	for !p.sym(")") && p.cur().kind != tokEOF {
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		out = append(out, strings.ToLower(name))
		if !p.acceptSym(",") {
			break
		}
	}
	if err := p.expectSym(")"); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty column list")
	}
	return out, nil
}

// arraySubtypeAllowed lists the scalar subtypes ARRAY accepts. Complex types,
// CHAR/VARCHAR (need a second length) and NUMERIC (needs precision) are out.
func arraySubtypeAllowed(t Type) bool {
	switch t {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble,
		TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ, TypeEnum,
		TypeUUID, TypeInet, TypeCidr, TypeMacAddr, TypePoint:
		return true
	}
	return false
}

// splitTopLevelArgs splits "A(1),B" style arguments on commas outside parens.
func splitTopLevelArgs(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" {
		parts = append(parts, rest)
	}
	return parts
}

// parseArrayTypeSpec parses "ARRAY(SUBTYPE, LEN)". A subtype that is not a
// builtin type is treated as an ENUM type name (as列定义 does).
func parseArrayTypeSpec(spec string) (elem Type, enumName string, n int, err error) {
	open := strings.IndexByte(spec, '(')
	closing := strings.LastIndexByte(spec, ')')
	if open < 0 || closing <= open {
		return 0, "", 0, fmt.Errorf("ARRAY requires ARRAY(SUBTYPE, LEN)")
	}
	args := splitTopLevelArgs(spec[open+1 : closing])
	if len(args) != 2 {
		return 0, "", 0, fmt.Errorf("ARRAY requires ARRAY(SUBTYPE, LEN)")
	}
	elem, perr := ParseType(args[0])
	if perr != nil {
		// 非内建类型名按 ENUM 处理，由执行层校验枚举是否存在。
		elem = TypeEnum
		enumName = strings.ToLower(args[0])
	}
	if !arraySubtypeAllowed(elem) {
		return 0, "", 0, fmt.Errorf("ARRAY does not support subtype %s", strings.ToUpper(args[0]))
	}
	n, aerr := strconv.Atoi(strings.TrimSpace(args[1]))
	if aerr != nil || n < 1 || n > maxArrayElements {
		return 0, "", 0, fmt.Errorf("ARRAY length must be 1..%d, got %q", maxArrayElements, args[1])
	}
	return elem, enumName, n, nil
}

func (p *xparser) parseColumnDef() (Column, error) {
	name, err := p.ident()
	if err != nil {
		return Column{}, err
	}
	// SQL columns are nullable unless NOT NULL or PRIMARY KEY is stated.
	// The on-disk nullable flag mirrors this (the legacy reference writes 1 for
	// ordinary columns), so enforcement and serialization stay consistent.
	col := Column{Name: strings.ToLower(name), Nullable: true}
	typeName, err := p.ident()
	if err != nil {
		return Column{}, err
	}
	if strings.EqualFold(typeName, "DOUBLE") && p.acceptKw("PRECISION") {
		typeName = "DOUBLE"
	}
	if strings.EqualFold(typeName, "CHARACTER") {
		p.acceptKw("VARYING")
		typeName = "VARCHAR"
	}
	full := typeName
	if p.acceptSym("(") {
		// 类型参数里可能还有嵌套括号（ARRAY(VARCHAR(8),5)），按深度收集 token。
		var raw strings.Builder
		depth := 0
		for {
			t := p.next()
			if t.kind == tokEOF {
				return Column{}, fmt.Errorf("unterminated %s type", strings.ToUpper(typeName))
			}
			if t.kind == tokSymbol {
				if t.text == "(" {
					depth++
				} else if t.text == ")" {
					if depth == 0 {
						break
					}
					depth--
				}
			}
			raw.WriteString(tokenSource(t))
		}
		full = typeName + "(" + raw.String() + ")"
		if args := splitTopLevelArgs(raw.String()); len(args) > 0 {
			if n, err := strconv.Atoi(strings.TrimSpace(args[0])); err == nil {
				col.Length = n
			}
		}
	}
	if !p.kvTable {
		if err := checkNemoColumnTypeSpelling(full); err != nil {
			return Column{}, err
		}
	}
	if strings.EqualFold(typeName, "ARRAY") {
		elem, enumName, n, err := parseArrayTypeSpec(full)
		if err != nil {
			return Column{}, err
		}
		col.ElemType = elem
		col.Length = n
		if enumName != "" {
			col.EnumName = enumName
		}
	}
	col.Type, err = ParseType(full)
	if err != nil {
		if strings.ToUpper(typeName) == "ENUM" {
			return col, err
		}
		col.Type = TypeEnum
		col.EnumName = strings.ToLower(typeName)
	}
	col.Table = ""
	for p.cur().kind == tokIdent {
		kw := strings.ToUpper(p.cur().text)
		switch kw {
		case "PRIMARY":
			p.next()
			p.acceptKw("KEY")
			col.PrimaryKey = true
			col.Nullable = false
		case "NOT":
			p.next()
			p.acceptKw("NULL")
			col.Nullable = false
		case "NULL":
			p.next()
			col.Nullable = true
		case "UNIQUE":
			p.next()
			col.Unique = true
		case "AUTOINCREMENT", "AUTO_INCREMENT", "IDENTITY":
			p.next()
			col.AutoIncrement = true
		case "UPPER", "LOWER":
			mode := strings.ToLower(p.cur().text)
			p.next()
			if col.Type != TypeChar && col.Type != TypeVarChar && col.Type != TypeText {
				return col, fmt.Errorf("%s requires CHAR, VARCHAR or TEXT", strings.ToUpper(mode))
			}
			col.CaseMode = mode
		case "COMMENT":
			p.next()
			t := p.next()
			if t.kind != tokString {
				return col, fmt.Errorf("COMMENT expects a string")
			}
			col.Comment = t.text
		case "DEFAULT":
			p.next()
			e, err := p.parseExpr()
			if err != nil {
				return col, err
			}
			if fn, ok := e.(*funcExpr); ok && strings.EqualFold(fn.Name, "nextval") && len(fn.Args) == 1 {
				if lit, ok := fn.Args[0].(*litExpr); ok && lit.V.Kind == TypeText {
					col.AutoIncrement = true
					col.SequenceName = strings.TrimPrefix(strings.ToLower(lit.V.S), "main.")
				}
			} else if lit, ok := e.(*litExpr); ok {
				col.Default = lit.V
				col.HasDefault = true
			}
		case "REFERENCES":
			p.next()
			refTable, err := p.ident()
			if err != nil {
				return col, err
			}
			col.RefTable = strings.ToLower(refTable)
			if p.acceptSym("(") {
				refCol, err := p.ident()
				if err != nil {
					return col, err
				}
				col.RefColumn = strings.ToLower(refCol)
				p.acceptSym(")")
			}
		case "CHECK":
			p.next()
			if p.acceptSym("(") {
				depth := 1
				var parts []string
				for depth > 0 && p.cur().kind != tokEOF {
					t := p.next()
					if t.kind == tokSymbol && t.text == "(" {
						depth++
					} else if t.kind == tokSymbol && t.text == ")" {
						depth--
						if depth == 0 {
							break
						}
					}
					parts = append(parts, tokenSource(t))
				}
				col.Check = strings.Join(parts, " ")
			}
		case "GENERATED":
			for p.cur().kind != tokEOF && !p.sym(",") && !p.sym(")") {
				p.next()
			}
		default:
			if p.isClauseKeyword(p.cur().text) {
				return col, nil
			}
			p.next()
		}
	}
	return col, nil
}

func (p *xparser) parseDrop() (xstmt, error) {
	if st, ok, err := p.parseDropSpace("nemo"); ok {
		return st, err
	}
	if p.acceptKw("NEMO") {
		if st, ok, err := p.parseDropSpace("nemo"); ok {
			return st, err
		}
		return nil, fmt.Errorf("DROP NEMO supports only SPACE")
	}
	if p.acceptKw("FIFO") {
		if st, ok, err := p.parseDropSpace("fifo"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		return p.parseDropTail("DROP_FIFO_TABLE")
	}
	if p.acceptKw("JSON") {
		if st, ok, err := p.parseDropSpace("json"); ok {
			return st, err
		}
		return nil, fmt.Errorf("DROP JSON supports only SPACE")
	}
	if p.acceptKw("LOG") {
		if st, ok, err := p.parseDropSpace("log"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		return p.parseDropTail("DROP_LOG_TABLE")
	}
	if p.acceptKw("KV") {
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		return p.parseDropTail("DROP_KV_TABLE")
	}
	if p.acceptKw("FUNCTION") {
		s := &xddl{Kind: "DROP_FUNCTION"}
		if p.acceptKw("IF") {
			p.acceptKw("EXISTS")
			s.IfExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		return s, nil
	}
	if p.acceptKw("SCHEMA") {
		s := &xddl{Kind: "DROP_SCHEMA"}
		if p.acceptKw("IF") {
			p.acceptKw("EXISTS")
			s.IfExists = true
		}
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		return s, nil
	}
	kind := ""
	switch {
	case p.acceptKw("TABLE"):
		kind = "DROP_TABLE"
	case p.acceptKw("VIEW"):
		kind = "DROP_VIEW"
	case p.acceptKw("INDEX"):
		kind = "DROP_INDEX"
	case p.acceptKw("SEQUENCE"):
		kind = "DROP_SEQUENCE"
	case p.acceptKw("TYPE"):
		kind = "DROP_TYPE"
	default:
		return nil, fmt.Errorf("unsupported DROP statement")
	}
	return p.parseDropTail(kind)
}

func (p *xparser) parseDropTail(kind string) (xstmt, error) {
	s := &xddl{Kind: kind}
	if p.acceptKw("IF") {
		p.acceptKw("EXISTS")
		s.IfExists = true
	}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s.Name = strings.ToLower(name)
	if kind == "DROP_TYPE" && p.acceptKw("REPLACE") {
		if err := p.expectKw("WITH"); err != nil {
			return nil, err
		}
		if err := p.expectKw("VARCHAR"); err != nil {
			return nil, err
		}
		s.EnumReplaceWith = "VARCHAR"
	}
	return s, nil
}

func (p *xparser) parseAlter() (xstmt, error) {
	if p.acceptKw("TYPE") {
		return p.parseAlterType()
	}
	if p.acceptKw("SCHEMA") {
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		s := &xddl{Name: strings.ToLower(name), SchemaEngine: "nemo"}
		if p.acceptKw("ATTACH") {
			s.Kind = "ALTER_SCHEMA_ATTACH"
		} else if p.acceptKw("DETACH") {
			s.Kind = "ALTER_SCHEMA_DETACH"
		} else {
			return nil, fmt.Errorf("ALTER SCHEMA expects ATTACH or DETACH")
		}
		if p.anyKw("NEMO", "JSON", "FIFO", "LOG") {
			s.SchemaEngine = strings.ToLower(p.next().text)
		}
		if !p.acceptKw("SPACE") && !p.acceptKw("TABLESPACE") {
			return nil, fmt.Errorf("ALTER SCHEMA expects SPACE")
		}
		sp, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.SchemaSpace = strings.ToLower(sp)
		return s, nil
	}
	if st, ok, err := p.parseAlterSpace("nemo"); ok {
		return st, err
	}
	if p.acceptKw("NEMO") {
		if st, ok, err := p.parseAlterSpace("nemo"); ok {
			return st, err
		}
		return nil, fmt.Errorf("ALTER NEMO supports only SPACE")
	}
	if p.acceptKw("LOG") {
		if st, ok, err := p.parseAlterSpace("log"); ok {
			return st, err
		}
		return nil, fmt.Errorf("ALTER LOG supports only SPACE")
	}
	if p.acceptKw("FIFO") {
		if st, ok, err := p.parseAlterSpace("fifo"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		s := &xddl{Kind: "CREATE_FIFO_TABLE"}
		if p.acceptKw("IF") {
			if err := p.expectKw("NOT"); err != nil {
				return nil, err
			}
			if err := p.expectKw("EXISTS"); err != nil {
				return nil, err
			}
			s.IfNotExists = true
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		s.Name = strings.ToLower(name)
		if err := p.expectSym("("); err != nil {
			return nil, err
		}
		for {
			if p.cur().kind == tokEOF {
				return nil, fmt.Errorf("unterminated CREATE FIFO TABLE")
			}
			if p.sym(")") {
				break
			}
			col, err := p.parseColumnDef()
			if err != nil {
				return nil, err
			}
			s.Columns = append(s.Columns, col)
			if p.acceptSym(",") {
				continue
			}
			break
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		if err := p.parseInSpaceClause(s, "fifo"); err != nil {
			return nil, err
		}
		for {
			switch {
			case p.acceptKw("CAPACITY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 || n > 1000000000 {
					return nil, fmt.Errorf("FIFO CAPACITY expects 1..1000000000")
				}
				s.FIFOCapacity = n
			case p.acceptKw("DELAY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n < 0 || n > fifoMaxDelay {
					return nil, fmt.Errorf("FIFO DELAY expects 0..%d seconds", fifoMaxDelay)
				}
				s.FIFODelay = n
				s.FIFODelaySet = true
			case p.acceptKw("LEASE"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n <= 0 || n > fifoMaxLease {
					return nil, fmt.Errorf("FIFO LEASE expects 1..%d seconds", fifoMaxLease)
				}
				s.FIFOLease = n
			case p.acceptKw("RETRY"):
				p.acceptSym("=")
				t := p.next()
				n, err := strconv.Atoi(t.text)
				if err != nil || n < 0 || n > 1000000 {
					return nil, fmt.Errorf("FIFO RETRY expects 0..1000000")
				}
				s.FIFORetry = n
				s.FIFORetrySet = true
			case p.acceptKw("FAIL_ACTION"):
				p.acceptSym("=")
				t := p.next()
				action, ok := parseFIFOFailAction(strings.ToUpper(t.text))
				if !ok {
					return nil, fmt.Errorf("FIFO FAIL_ACTION expects REQUEUE|DROP|FAILED")
				}
				s.FIFOFailAction = action
			default:
				return s, nil
			}
		}
	}
	if p.acceptKw("JSON") {
		if st, ok, err := p.parseAlterSpace("json"); ok {
			return st, err
		}
		if err := p.expectKw("TABLE"); err != nil {
			return nil, err
		}
		name, err := p.qualifiedTableName()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("MODIFY"); err != nil {
			return nil, err
		}
		if err := p.expectKw("PROTOTYPE"); err != nil {
			return nil, err
		}
		op := ""
		switch {
		case p.acceptKw("ADD"):
			op = "ADD"
		case p.acceptKw("MODIFY"):
			op = "MODIFY"
		case p.acceptKw("DROP"):
			op = "DROP"
		default:
			return nil, fmt.Errorf("ALTER JSON TABLE expects ADD, MODIFY or DROP")
		}
		dollar, err := p.ident()
		if err != nil || dollar != "$" {
			return nil, fmt.Errorf("expected $ path")
		}
		if err := p.expectSym("."); err != nil {
			return nil, err
		}
		fieldName, err := p.ident()
		if err != nil {
			return nil, err
		}
		if op == "DROP" {
			return &xddl{Kind: "ALTER_JSON_TABLE", Name: strings.ToLower(name),
				JSONFieldOp: "DROP", JSONDropField: strings.ToLower(fieldName)}, nil
		}
		typeSpec, err := p.parseTypeSpec()
		if err != nil {
			return nil, err
		}
		typ, err := ParseType(typeSpec)
		if err != nil {
			return nil, err
		}
		field := JSONFieldDef{Name: strings.ToLower(fieldName), Type: typ, Spec: typeSpec}
		for p.cur().kind == tokIdent {
			switch strings.ToUpper(p.cur().text) {
			case "REQUIRED":
				p.next()
				field.Required = true
			case "DEFAULT":
				p.next()
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if lit, ok := e.(*litExpr); ok {
					field.Default = lit.V
					field.HasDefault = true
				}
			case "COMMENT":
				p.next()
				t := p.next()
				if t.kind != tokString {
					return nil, fmt.Errorf("COMMENT expects a string")
				}
				field.Comment = t.text
			default:
				return &xddl{Kind: "ALTER_JSON_TABLE", Name: strings.ToLower(name),
					JSONFieldOp: op, JSONAddField: &field}, nil
			}
		}
		return &xddl{Kind: "ALTER_JSON_TABLE", Name: strings.ToLower(name),
			JSONFieldOp: op, JSONAddField: &field}, nil
	}
	if err := p.expectKw("TABLE"); err != nil {
		return nil, err
	}
	s := &xddl{Kind: "ALTER_TABLE"}
	name, err := p.qualifiedTableName()
	if err != nil {
		return nil, err
	}
	s.Name = strings.ToLower(name)
	if p.acceptKw("IF") {
		p.acceptKw("NOT")
		p.acceptKw("EXISTS")
	}
	if p.acceptKw("COMMENT") {
		p.acceptSym("=")
		t := p.next()
		if t.kind != tokString {
			return nil, fmt.Errorf("COMMENT expects a string")
		}
		s.TableComment = t.text
		s.HasTableComment = true
		return s, nil
	}
	switch {
	case p.acceptKw("RENAME"):
		if p.acceptKw("TO") {
			newName, err := p.qualifiedTableName()
			if err != nil {
				return nil, err
			}
			s.Actions = append(s.Actions, xalterAction{Op: "RENAME_TABLE", NewName: strings.ToLower(newName)})
		} else if p.acceptKw("COLUMN") {
			col, err := p.ident()
			if err != nil {
				return nil, err
			}
			if err := p.expectKw("TO"); err != nil {
				return nil, err
			}
			newName, err := p.qualifiedTableName()
			if err != nil {
				return nil, err
			}
			s.Actions = append(s.Actions, xalterAction{Op: "RENAME_COL", Col: strings.ToLower(col), NewName: strings.ToLower(newName)})
		}
	case p.acceptKw("ADD"):
		p.acceptKw("COLUMN")
		if p.acceptKw("IF") {
			p.acceptKw("NOT")
			p.acceptKw("EXISTS")
		}
		col, err := p.parseColumnDef()
		if err != nil {
			return nil, err
		}
		s.Actions = append(s.Actions, xalterAction{Op: "ADD", Column: col})
	case p.acceptKw("DROP"):
		p.acceptKw("COLUMN")
		if p.acceptKw("IF") {
			p.acceptKw("EXISTS")
		}
		col, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.Actions = append(s.Actions, xalterAction{Op: "DROP", Col: strings.ToLower(col)})
	case p.acceptKw("ALTER"):
		p.acceptKw("COLUMN")
		col, err := p.ident()
		if err != nil {
			return nil, err
		}
		if !p.acceptKw("TYPE") {
			return nil, fmt.Errorf("ALTER COLUMN %s: only TYPE is supported", col)
		}
		full, err := p.parseTypeSpec()
		if err != nil {
			return nil, err
		}
		if err := checkNemoColumnTypeSpelling(full); err != nil {
			return nil, err
		}
		typ, err := ParseType(full)
		if err != nil {
			return nil, err
		}
		action := xalterAction{Op: "ALTER_COL", Col: strings.ToLower(col)}
		action.Column = Column{Name: strings.ToLower(col), Type: typ, Length: typeSpecLength(full)}
		if typ == TypeArray {
			elem, enumName, n, err := parseArrayTypeSpec(full)
			if err != nil {
				return nil, err
			}
			action.Column.ElemType = elem
			action.Column.Length = n
			if enumName != "" {
				action.Column.EnumName = enumName
			}
		}
		if p.acceptKw("NOT") {
			if err := p.expectKw("NULL"); err != nil {
				return nil, err
			}
			action.Column.Nullable = false
			action.SetNullable = true
		} else if p.acceptKw("NULL") {
			action.Column.Nullable = true
			action.SetNullable = true
		}
		s.Actions = append(s.Actions, action)
	}
	return s, nil
}

func (p *xparser) parseAlterType() (xstmt, error) {
	name, err := p.ident()
	if err != nil {
		return nil, err
	}
	s := &xddl{Kind: "ALTER_ENUM", Name: strings.ToLower(name)}
	switch {
	case p.acceptKw("ADD"):
		if err := p.expectKw("CASE"); err != nil {
			return nil, err
		}
		t := p.next()
		if t.kind != tokString {
			return nil, fmt.Errorf("ENUM CASE expects a string")
		}
		s.EnumAction = "ADD_CASE"
		s.EnumNewCase = t.text
		if p.acceptKw("COMMENT") {
			c := p.next()
			if c.kind != tokString {
				return nil, fmt.Errorf("ENUM COMMENT expects a string")
			}
			s.EnumCaseComment = c.text
			s.EnumCaseCommentSet = true
		}
	case p.acceptKw("RENAME"):
		if err := p.expectKw("CASE"); err != nil {
			return nil, err
		}
		t := p.next()
		if t.kind != tokString {
			return nil, fmt.Errorf("ENUM CASE expects a string")
		}
		if err := p.expectKw("TO"); err != nil {
			return nil, err
		}
		n := p.next()
		if n.kind != tokString {
			return nil, fmt.Errorf("ENUM CASE expects a string")
		}
		s.EnumAction = "RENAME_CASE"
		s.EnumCase = t.text
		s.EnumNewCase = n.text
		if p.acceptKw("COMMENT") {
			c := p.next()
			if c.kind != tokString {
				return nil, fmt.Errorf("ENUM COMMENT expects a string")
			}
			s.EnumCaseComment = c.text
			s.EnumCaseCommentSet = true
		}
	case p.acceptKw("DROP"):
		if err := p.expectKw("CASE"); err != nil {
			return nil, err
		}
		t := p.next()
		if t.kind != tokString {
			return nil, fmt.Errorf("ENUM CASE expects a string")
		}
		s.EnumAction = "DROP_CASE"
		s.EnumCase = t.text
		if p.acceptKw("REPLACE") {
			if err := p.expectKw("WITH"); err != nil {
				return nil, err
			}
			n := p.next()
			if n.kind != tokString {
				return nil, fmt.Errorf("ENUM REPLACE WITH expects a string")
			}
			s.EnumReplaceWith = n.text
		}
	default:
		return nil, fmt.Errorf("ALTER TYPE expects ADD CASE, RENAME CASE or DROP CASE")
	}
	return s, nil
}

// parseTypeSpec reads a type name plus optional parenthesised arguments and
// returns the canonical string accepted by ParseType.
// tokenSource restores a token to SQL text. tokString carries the literal
// without quotes, so it must be re-quoted before reparsing.
func tokenSource(t token) string {
	if t.kind == tokString {
		return "'" + strings.ReplaceAll(t.text, "'", "''") + "'"
	}
	return t.text
}

// parseExprOnly parses a standalone expression (used for stored CHECK text).
func parseExprOnly(sql string) (xexpr, error) {
	toks, err := tokenizeX(sql)
	if err != nil {
		return nil, err
	}
	p := &xparser{toks: toks, inCheck: true}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.acceptSym(";")
	if p.cur().kind != tokEOF {
		return nil, fmt.Errorf("unexpected trailing token %q", p.cur().text)
	}
	return e, nil
}

// typeSpecLength extracts the first integer argument of a type spec such as
// VARCHAR(64) or NUMERIC(8,2); it returns 0 when there is none.
func typeSpecLength(spec string) int {
	open := strings.IndexByte(spec, '(')
	closing := strings.IndexByte(spec, ')')
	if open < 0 || closing <= open {
		return 0
	}
	arg := spec[open+1 : closing]
	if i := strings.IndexByte(arg, ','); i >= 0 {
		arg = arg[:i]
	}
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil {
		return 0
	}
	return n
}

// checkNemoColumnTypeSpelling rejects the long-payload spellings at parse
// time. BLOB maps to TypeBytea, so the executor cannot tell it apart from the
// allowed short BYTEA; the written type name is the only place to区分 them.
func checkNemoColumnTypeSpelling(typeSpec string) error {
	name := typeSpec
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = name[:i]
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "text", "blob", "json", "jsonb":
		return nemoColumnTypeError(name)
	}
	return nil
}

func (p *xparser) parseTypeSpec() (string, error) {
	name, err := p.ident()
	if err != nil {
		return "", err
	}
	if strings.EqualFold(name, "DOUBLE") && p.acceptKw("PRECISION") {
		name = "DOUBLE"
	}
	if strings.EqualFold(name, "CHARACTER") {
		p.acceptKw("VARYING")
		name = "VARCHAR"
	}
	full := name
	if p.acceptSym("(") {
		var args []string
		for p.cur().kind != tokEOF && !p.sym(")") {
			t := p.next()
			args = append(args, t.text)
			if !p.acceptSym(",") {
				break
			}
		}
		p.acceptSym(")")
		full = name + "(" + strings.Join(args, ",") + ")"
	}
	return full, nil
}

// ---- expression parsing ----------------------------------------------------

func (p *xparser) parseExpr() (xexpr, error) { return p.parseOr() }

func (p *xparser) parseOr() (xexpr, error) {
	e, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("OR") {
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		e = &binaryExpr{Op: "OR", L: e, R: r}
	}
	return e, nil
}

func (p *xparser) parseAnd() (xexpr, error) {
	e, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("AND") {
		r, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		e = &binaryExpr{Op: "AND", L: e, R: r}
	}
	return e, nil
}

func (p *xparser) parseNot() (xexpr, error) {
	if p.acceptKw("NOT") {
		e, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &unaryExpr{Op: "NOT", E: e}, nil
	}
	return p.parsePredicate()
}

func (p *xparser) parsePredicate() (xexpr, error) {
	e, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	neg := p.acceptKw("NOT")
	op := ""
	if t := p.cur(); t.kind == tokSymbol {
		switch t.text {
		case "=", "==", "<>", "!=", "<", ">", "<=", ">=":
			op = t.text
		}
	} else if t.kind == tokIdent {
		upper := strings.ToUpper(t.text)
		switch upper {
		case "LIKE", "ILIKE", "STARTSWITH", "ENDSWITH", "IN", "BETWEEN", "IS":
			op = upper
		case "MATCH":
			if !p.inCheck {
				return nil, fmt.Errorf("MATCH is only allowed in CHECK constraints")
			}
			op = upper
		}
	}
	if op == "" {
		if neg {
			return &unaryExpr{Op: "NOT", E: e}, nil
		}
		return e, nil
	}
	if neg && op == "IS" {
		return nil, fmt.Errorf("unexpected NOT before IS")
	}
	switch op {
	case "IS":
		p.next()
		not := p.acceptKw("NOT")
		if p.acceptKw("NULL") {
			return &isNullExpr{E: e, Not: not}, nil
		}
		if p.acceptKw("TRUE") {
			return &isBoolExpr{E: e, Value: true, Not: not}, nil
		}
		if p.acceptKw("FALSE") {
			return &isBoolExpr{E: e, Value: false, Not: not}, nil
		}
		return e, nil
	case "IN":
		p.next()
		if err := p.expectSym("("); err != nil {
			return nil, err
		}
		list := []xexpr{}
		for {
			item, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			list = append(list, item)
			if !p.acceptSym(",") {
				break
			}
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		return &inExpr{E: e, List: list, Not: neg}, nil
	case "BETWEEN":
		p.next()
		lo, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("AND"); err != nil {
			return nil, err
		}
		hi, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		return &betweenExpr{E: e, Lo: lo, Hi: hi, Not: neg}, nil
	case "LIKE", "ILIKE":
		caseInsensitive := op == "ILIKE"
		p.next()
		pat, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		return &likeExpr{E: e, Pattern: pat, Not: neg, I: caseInsensitive}, nil
	case "MATCH":
		p.next()
		pat, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		lit, ok := pat.(*litExpr)
		if !ok {
			return nil, fmt.Errorf("MATCH pattern must be a string literal")
		}
		switch lit.V.Kind {
		case TypeText, TypeVarChar, TypeChar:
		default:
			return nil, fmt.Errorf("MATCH pattern must be a string literal")
		}
		pattern := lit.V.String()
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid MATCH pattern %q: %w", pattern, err)
		}
		return &matchExpr{E: e, Pattern: pattern, Re: re, Not: neg}, nil
	case "STARTSWITH", "ENDSWITH":
		p.next()
		pat, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		return &prefixExpr{E: e, Pattern: pat, Not: neg, Suffix: op == "ENDSWITH"}, nil
	default:
		if neg {
			return nil, fmt.Errorf("unexpected NOT before %q", p.cur().text)
		}
		p.next()
		if op == "==" {
			op = "="
		}
		r, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		return &binaryExpr{Op: op, L: e, R: r}, nil
	}
}

func (p *xparser) parseAdd() (xexpr, error) {
	e, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.sym("+") || p.sym("-") || p.sym("||") {
		op := p.next().text
		r, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		e = &binaryExpr{Op: op, L: e, R: r}
	}
	return e, nil
}

func (p *xparser) parseMul() (xexpr, error) {
	e, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.sym("*") || p.sym("/") || p.sym("%") {
		op := p.next().text
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		e = &binaryExpr{Op: op, L: e, R: r}
	}
	return e, nil
}

func (p *xparser) parseUnary() (xexpr, error) {
	if p.sym("-") || p.sym("+") {
		op := p.next().text
		e, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryExpr{Op: op, E: e}, nil
	}
	return p.parsePrimary()
}

func (p *xparser) parsePrimary() (xexpr, error) {
	t := p.next()
	switch t.kind {
	case tokNumber:
		if v, err := strconv.ParseInt(t.text, 10, 64); err == nil {
			return &litExpr{V: IntValue(v)}, nil
		}
		if v, err := strconv.ParseFloat(t.text, 64); err == nil {
			if !strings.ContainsAny(t.text, ".eE") {
				return nil, fmt.Errorf("integer literal %q out of range", t.text)
			}
			return &litExpr{V: FloatValue(v)}, nil
		}
		return &litExpr{V: StringValue(t.text)}, nil
	case tokString:
		return &litExpr{V: StringValue(t.text)}, nil
	case tokSymbol:
		if t.text == "?" {
			e := &paramExpr{I: p.params}
			p.params++
			return e, nil
		}
		if t.text == "(" {
			if p.acceptKw("SELECT") {
				p.pos--
				return nil, fmt.Errorf("subqueries in expressions are not supported")
			}
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			return e, nil
		}
		if t.text == "[" {
			// 数组字面量 [1,2,3]：类型由元素推断，暂不支持 PostgreSQL 的强类型写法。
			items := make([]xexpr, 0, 4)
			if !p.sym("]") {
				for {
					e, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					items = append(items, e)
					if !p.acceptSym(",") {
						break
					}
				}
			}
			if err := p.expectSym("]"); err != nil {
				return nil, err
			}
			return &arrayExpr{Items: items}, nil
		}
	case tokIdent:
		upper := strings.ToUpper(t.text)
		switch upper {
		case "NULL":
			return &litExpr{V: NullValue()}, nil
		case "TRUE", "FALSE":
			return &litExpr{V: BoolValue(upper == "TRUE")}, nil
		case "CAST":
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if !p.acceptKw("AS") {
				return nil, fmt.Errorf("expected AS in CAST")
			}
			typeName, err := p.ident()
			if err != nil {
				return nil, err
			}
			if p.acceptSym("(") {
				for !p.sym(")") && p.cur().kind != tokEOF {
					p.next()
				}
				p.acceptSym(")")
			}
			typ, err := ParseType(typeName)
			if err != nil {
				return nil, err
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			return &castExpr{E: e, T: typ}, nil
		case "TRY_CAST":
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			p.acceptKw("AS")
			typeName, err := p.ident()
			if err != nil {
				return nil, err
			}
			p.acceptSym(")")
			typ, err := ParseType(typeName)
			if err != nil {
				return nil, err
			}
			return &castExpr{E: e, T: typ}, nil
		case "CASE":
			c := &caseExpr{}
			var err error
			for p.acceptKw("WHEN") {
				cond, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if err := p.expectKw("THEN"); err != nil {
					return nil, err
				}
				val, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				c.Whens = append(c.Whens, [2]xexpr{cond, val})
			}
			if p.acceptKw("ELSE") {
				c.Else, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := p.expectKw("END"); err != nil {
				return nil, err
			}
			return c, nil
		case "EXTRACT":
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			field, err := p.ident()
			if err != nil {
				return nil, err
			}
			if err := p.expectKw("FROM"); err != nil {
				return nil, err
			}
			arg, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			return &funcExpr{Name: "date_part", Args: []xexpr{&litExpr{V: StringValue(strings.ToLower(field))}, arg}}, nil
		case "SUBSTRING":
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			args := []xexpr{}
			for {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if !p.acceptSym(",") {
					break
				}
			}
			if p.acceptKw("FROM") {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if p.acceptKw("FOR") {
					a, err = p.parseExpr()
					if err != nil {
						return nil, err
					}
					args = append(args, a)
				}
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			return &funcExpr{Name: "substring", Args: args}, nil
		}
		// Function call or column reference.
		table, name, err := p.qualifiedNameAfter(t.text)
		if err != nil {
			return nil, err
		}
		pathPart := func(part string) (string, error) {
			part = strings.ToLower(part)
			if p.acceptSym("[") {
				t := p.next()
				if t.kind != tokNumber {
					return "", fmt.Errorf("JSON array path expects an integer index")
				}
				if err := p.expectSym("]"); err != nil {
					return "", err
				}
				part += "[" + t.text + "]"
			}
			return part, nil
		}
		if strings.EqualFold(name, "$") && p.acceptSym(".") {
			path := []string{}
			for {
				part, err := p.ident()
				if err != nil {
					return nil, err
				}
				part, err = pathPart(part)
				if err != nil {
					return nil, err
				}
				path = append(path, part)
				if !p.acceptSym(".") {
					break
				}
			}
			return &colExpr{Table: strings.ToLower(table), Name: "$." + strings.Join(path, ".")}, nil
		}
		if strings.EqualFold(table, "$") {
			first, err := pathPart(name)
			if err != nil {
				return nil, err
			}
			path := []string{first}
			for p.acceptSym(".") {
				part, err := p.ident()
				if err != nil {
					return nil, err
				}
				part, err = pathPart(part)
				if err != nil {
					return nil, err
				}
				path = append(path, part)
			}
			return &colExpr{Name: "$." + strings.Join(path, ".")}, nil
		}
		if p.acceptSym("(") {
			fn := &funcExpr{Name: strings.ToLower(name)}
			if p.acceptSym("*") {
				fn.Star = true
			} else if p.acceptKw("DISTINCT") {
				fn.Distinct = true
			}
			for !p.sym(")") && p.cur().kind != tokEOF {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				fn.Args = append(fn.Args, a)
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
			if p.acceptKw("OVER") {
				over := &overClause{}
				if p.acceptSym("(") {
					if p.acceptKw("PARTITION") {
						if err := p.expectKw("BY"); err != nil {
							return nil, err
						}
						for {
							e, err := p.parseExpr()
							if err != nil {
								return nil, err
							}
							over.Partition = append(over.Partition, e)
							if !p.acceptSym(",") {
								break
							}
						}
					}
					if p.acceptKw("ORDER") {
						if err := p.expectKw("BY"); err != nil {
							return nil, err
						}
						for {
							e, err := p.parseExpr()
							if err != nil {
								return nil, err
							}
							o := xorder{E: e}
							if p.acceptKw("DESC") {
								o.Desc = true
							} else {
								p.acceptKw("ASC")
							}
							if p.acceptKw("NULLS") {
								first := p.acceptKw("FIRST")
								if !first && !p.acceptKw("LAST") {
									return nil, fmt.Errorf("expected FIRST or LAST after NULLS")
								}
								o.NullsFirst = &first
							}
							over.OrderBy = append(over.OrderBy, o)
							if !p.acceptSym(",") {
								break
							}
						}
					}
					if p.cur().kind == tokIdent {
						unit := strings.ToUpper(p.cur().text)
						if unit == "ROWS" || unit == "RANGE" {
							p.next()
							frame, err := p.parseWindowFrame(unit)
							if err != nil {
								return nil, err
							}
							over.Frame = frame
						}
					}
					if err := p.expectSym(")"); err != nil {
						return nil, err
					}
				}
				fn.Over = over
			}
			return fn, nil
		}
		return &colExpr{Table: strings.ToLower(table), Name: strings.ToLower(name)}, nil
	}
	return nil, fmt.Errorf("unexpected token %q in expression", t.text)
}

func (p *xparser) parseWindowFrame(unit string) (*windowFrame, error) {
	f := &windowFrame{Unit: unit}
	if p.acceptKw("BETWEEN") {
		start, err := p.parseFrameBound()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("AND"); err != nil {
			return nil, err
		}
		end, err := p.parseFrameBound()
		if err != nil {
			return nil, err
		}
		f.Start, f.End = start, end
		return f, nil
	}
	start, err := p.parseFrameBound()
	if err != nil {
		return nil, err
	}
	f.Start = start
	f.End = frameBound{Kind: "current row"}
	return f, nil
}

func (p *xparser) parseFrameBound() (frameBound, error) {
	if p.acceptKw("UNBOUNDED") {
		if p.acceptKw("PRECEDING") {
			return frameBound{Kind: "unbounded preceding"}, nil
		}
		if p.acceptKw("FOLLOWING") {
			return frameBound{Kind: "unbounded following"}, nil
		}
		return frameBound{}, fmt.Errorf("expected PRECEDING or FOLLOWING after UNBOUNDED")
	}
	if p.acceptKw("CURRENT") {
		if err := p.expectKw("ROW"); err != nil {
			return frameBound{}, err
		}
		return frameBound{Kind: "current row"}, nil
	}
	e, err := p.parseAdd()
	if err != nil {
		return frameBound{}, err
	}
	if p.acceptKw("PRECEDING") {
		return frameBound{Kind: "preceding", Offset: e}, nil
	}
	if p.acceptKw("FOLLOWING") {
		return frameBound{Kind: "following", Offset: e}, nil
	}
	return frameBound{}, fmt.Errorf("expected PRECEDING or FOLLOWING in window frame")
}

func (p *xparser) qualifiedNameAfter(first string) (string, string, error) {
	if p.acceptSym(".") {
		second, err := p.ident()
		if err != nil {
			return "", "", err
		}
		return strings.ToLower(first), strings.ToLower(second), nil
	}
	return "", strings.ToLower(first), nil
}

// parseJSONTableArgs parses:
//
//	(<expr>, '<json path>' COLUMNS (<name> <type> [PATH '<path>'] [, ...]))
func (p *xparser) parseJSONTableArgs() (*xjsonTable, error) {
	jt := &xjsonTable{}
	if err := p.expectSym("("); err != nil {
		return nil, err
	}
	source, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	jt.Source = source
	if err := p.expectSym(","); err != nil {
		return nil, err
	}
	pathTok := p.next()
	if pathTok.kind != tokString {
		return nil, fmt.Errorf("JSON_TABLE expects a string path")
	}
	jt.Path = pathTok.text
	if err := p.expectKw("COLUMNS"); err != nil {
		return nil, fmt.Errorf("JSON_TABLE requires COLUMNS (...)")
	}
	if err := p.expectSym("("); err != nil {
		return nil, err
	}
	for {
		name, err := p.ident()
		if err != nil {
			return nil, err
		}
		typeName, err := p.ident()
		if err != nil {
			return nil, err
		}
		full := typeName
		if p.acceptSym("(") {
			var raw strings.Builder
			depth := 0
			for {
				t := p.next()
				if t.kind == tokEOF {
					return nil, fmt.Errorf("unterminated JSON_TABLE column type")
				}
				if t.kind == tokSymbol {
					if t.text == "(" {
						depth++
					} else if t.text == ")" {
						if depth == 0 {
							break
						}
						depth--
					}
				}
				raw.WriteString(tokenSource(t))
			}
			full = typeName + "(" + raw.String() + ")"
		}
		typ, err := ParseType(full)
		if err != nil {
			return nil, err
		}
		colPath := "$"
		if p.acceptKw("PATH") {
			t := p.next()
			if t.kind != tokString {
				return nil, fmt.Errorf("JSON_TABLE PATH expects a string")
			}
			colPath = t.text
		}
		jt.Cols = append(jt.Cols, xjsonTableCol{Name: strings.ToLower(name), Type: typ, Path: colPath})
		if p.acceptSym(",") {
			continue
		}
		break
	}
	if err := p.expectSym(")"); err != nil {
		return nil, err
	}
	if err := p.expectSym(")"); err != nil {
		return nil, err
	}
	if len(jt.Cols) == 0 {
		return nil, fmt.Errorf("JSON_TABLE requires at least one column")
	}
	return jt, nil
}
