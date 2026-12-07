// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
	"unicode"
)

type tokenKind uint8

const (
	tokIdent tokenKind = iota
	tokNumber
	tokString
	tokSymbol
	tokEOF
)

type token struct {
	kind tokenKind
	text string
}

func tokenize(s string) ([]token, error) {
	runes := []rune(s)
	out := make([]token, 0, len(runes)/4)
	for i := 0; i < len(runes); {
		r := runes[i]
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch {
		case r == '\'' || r == '"':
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
			out = append(out, token{kind: tokString, text: b.String()})
		case unicode.IsDigit(r) || (r == '-' && i+1 < len(runes) && unicode.IsDigit(runes[i+1])):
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
		case unicode.IsLetter(r) || r == '_':
			start := i
			i++
			for i < len(runes) && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i]) || runes[i] == '_') {
				i++
			}
			out = append(out, token{kind: tokIdent, text: string(runes[start:i])})
		default:
			out = append(out, token{kind: tokSymbol, text: string(r)})
			i++
		}
	}
	out = append(out, token{kind: tokEOF})
	return out, nil
}

type stmt interface{ isStmt() }

type createStmt struct {
	Name string
	Cols []Column
}

type insertStmt struct {
	Table  string
	Cols   []string
	Values []expr
}

type selectStmt struct {
	Table    string
	Cols     []string
	WhereCol string
	Where    expr
	HasWhere bool
}

type beginStmt struct{}
type commitStmt struct{}
type rollbackStmt struct{}

func (*createStmt) isStmt()   {}
func (*insertStmt) isStmt()   {}
func (*selectStmt) isStmt()   {}
func (*beginStmt) isStmt()    {}
func (*commitStmt) isStmt()   {}
func (*rollbackStmt) isStmt() {}

// expr is either a literal or a numbered parameter placeholder.
type expr struct {
	Lit      Value
	Param    int
	IsParam  bool
	HasValue bool
}

type parser struct {
	toks   []token
	pos    int
	params int
}

func (p *parser) peek() token {
	if p.pos >= len(p.toks) {
		return token{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *parser) next() token {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *parser) atSymbol(s string) bool {
	t := p.peek()
	return t.kind == tokSymbol && t.text == s
}

func (p *parser) acceptSymbol(s string) bool {
	if p.atSymbol(s) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectSymbol(s string) error {
	if !p.acceptSymbol(s) {
		return fmt.Errorf("expected %q, got %q", s, p.peek().text)
	}
	return nil
}

func (p *parser) atKeyword(s string) bool {
	t := p.peek()
	return t.kind == tokIdent && strings.EqualFold(t.text, s)
}

func (p *parser) acceptKeyword(s string) bool {
	if p.atKeyword(s) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectKeyword(s string) error {
	if !p.acceptKeyword(s) {
		return fmt.Errorf("expected %s, got %q", s, p.peek().text)
	}
	return nil
}

func (p *parser) ident() (string, error) {
	t := p.next()
	if t.kind != tokIdent && t.kind != tokString {
		return "", fmt.Errorf("expected identifier, got %q", t.text)
	}
	return t.text, nil
}

func (p *parser) parseExpr() (expr, error) {
	t := p.next()
	switch t.kind {
	case tokSymbol:
		if t.text == "?" {
			e := expr{Param: p.params, IsParam: true, HasValue: true}
			p.params++
			return e, nil
		}
	case tokNumber, tokString:
		return expr{Lit: ParseLiteral(t.text), HasValue: true}, nil
	case tokIdent:
		if strings.EqualFold(t.text, "NULL") {
			return expr{Lit: NullValue(), HasValue: true}, nil
		}
		if strings.EqualFold(t.text, "true") || strings.EqualFold(t.text, "false") {
			return expr{Lit: BoolValue(strings.EqualFold(t.text, "true")), HasValue: true}, nil
		}
		return expr{Lit: StringValue(t.text), HasValue: true}, nil
	}
	return expr{}, fmt.Errorf("unexpected expression token %q", t.text)
}

func parse(query string) (stmt, error) {
	toks, err := tokenize(query)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	if p.peek().kind == tokEOF {
		return nil, fmt.Errorf("empty SQL statement")
	}
	switch {
	case p.acceptKeyword("CREATE"):
		return p.parseCreate()
	case p.acceptKeyword("INSERT"):
		return p.parseInsert()
	case p.acceptKeyword("SELECT"):
		return p.parseSelect()
	case p.acceptKeyword("BEGIN"):
		return &beginStmt{}, nil
	case p.acceptKeyword("COMMIT"):
		return &commitStmt{}, nil
	case p.acceptKeyword("ROLLBACK"):
		return &rollbackStmt{}, nil
	default:
		return nil, fmt.Errorf("unsupported SQL statement %q", p.peek().text)
	}
}

func (p *parser) parseCreate() (stmt, error) {
	if err := p.expectKeyword("TABLE"); err != nil {
		return nil, err
	}
	name, err := p.ident()
	if err != nil {
		return nil, err
	}
	if err := p.expectSymbol("("); err != nil {
		return nil, err
	}
	s := &createStmt{Name: strings.ToLower(name)}
	for {
		col, err := p.ident()
		if err != nil {
			return nil, err
		}
		typeName, err := p.ident()
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(typeName, "DOUBLE") && p.atKeyword("PRECISION") {
			p.next()
			typeName = "DOUBLE"
		}
		typ, err := ParseType(typeName)
		if err != nil {
			return nil, err
		}
		s.Cols = append(s.Cols, Column{Name: strings.ToLower(col), Type: typ})
		if p.acceptSymbol(",") {
			continue
		}
		break
	}
	if err := p.expectSymbol(")"); err != nil {
		return nil, err
	}
	p.acceptSymbol(";")
	return s, nil
}

func (p *parser) parseInsert() (stmt, error) {
	if err := p.expectKeyword("INTO"); err != nil {
		return nil, err
	}
	table, err := p.ident()
	if err != nil {
		return nil, err
	}
	s := &insertStmt{Table: strings.ToLower(table)}
	if p.acceptSymbol("(") {
		for {
			col, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.Cols = append(s.Cols, strings.ToLower(col))
			if p.acceptSymbol(",") {
				continue
			}
			break
		}
		if err := p.expectSymbol(")"); err != nil {
			return nil, err
		}
	}
	if err := p.expectKeyword("VALUES"); err != nil {
		return nil, err
	}
	if err := p.expectSymbol("("); err != nil {
		return nil, err
	}
	for {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Values = append(s.Values, e)
		if p.acceptSymbol(",") {
			continue
		}
		break
	}
	if err := p.expectSymbol(")"); err != nil {
		return nil, err
	}
	p.acceptSymbol(";")
	return s, nil
}

func (p *parser) parseSelect() (stmt, error) {
	s := &selectStmt{}
	if p.acceptSymbol("*") {
		s.Cols = nil
	} else {
		for {
			col, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.Cols = append(s.Cols, strings.ToLower(col))
			if p.acceptSymbol(",") {
				continue
			}
			break
		}
	}
	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	table, err := p.ident()
	if err != nil {
		return nil, err
	}
	s.Table = strings.ToLower(table)
	if p.acceptKeyword("WHERE") {
		col, err := p.ident()
		if err != nil {
			return nil, err
		}
		s.WhereCol = strings.ToLower(col)
		if err := p.expectSymbol("="); err != nil {
			return nil, err
		}
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		s.Where = e
		s.HasWhere = true
	}
	p.acceptSymbol(";")
	return s, nil
}
