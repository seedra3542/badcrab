package shell

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseError describes a syntax error. Incomplete means "more input could fix this"
// (used by the REPL to continue a multi-line command).
type ParseError struct {
	Msg        string
	Line       int
	Incomplete bool
}

func (e *ParseError) Error() string { return fmt.Sprintf("syntax error (line %d): %s", e.Line, e.Msg) }

type hereDoc struct {
	r     *Redirect
	delim string
	quote bool
	strip bool
}

type Parser struct {
	s          string
	pos        int
	parenDepth int
	braceDepth int
	pending    []*hereDoc
}

// Parse parses a whole script.
func Parse(src string) (stmts []Stmt, err error) {
	p := &Parser{s: src}
	defer func() {
		if r := recover(); r != nil {
			if pe, ok := r.(*ParseError); ok {
				err = pe
				return
			}
			panic(r)
		}
	}()
	stmts = p.parseStmtList()
	p.skipWS()
	if p.pos < len(p.s) {
		p.fail("unexpected '" + string(p.s[p.pos]) + "'")
	}
	return stmts, nil
}

func (p *Parser) fail(msg string) {
	line := 1 + strings.Count(p.s[:min(p.pos, len(p.s))], "\n")
	panic(&ParseError{Msg: msg, Line: line, Incomplete: p.pos >= len(strings.TrimRight(p.s, " \t\r\n"))})
}

func (p *Parser) peek() byte {
	if p.pos < len(p.s) {
		return p.s[p.pos]
	}
	return 0
}
func (p *Parser) at(i int) byte {
	if p.pos+i < len(p.s) {
		return p.s[p.pos+i]
	}
	return 0
}
func (p *Parser) has(s string) bool { return strings.HasPrefix(p.s[p.pos:], s) }

func isSpace(c byte) bool      { return c == ' ' || c == '\t' || c == '\r' }
func isIdentStart(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isIdentChar(c byte) bool  { return isIdentStart(c) || isDigit(c) }

// skipSpace skips blanks, line continuations and comments (not newlines).
func (p *Parser) skipSpace() {
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case isSpace(c):
			p.pos++
		case c == '\\' && (p.at(1) == '\n' || (p.at(1) == '\r' && p.at(2) == '\n')):
			p.pos += 2
			if p.s[p.pos-1] == '\r' {
				p.pos++
			}
		case c == '`' && p.at(1) == '\n':
			p.pos += 2
		case c == '#':
			for p.pos < len(p.s) && p.s[p.pos] != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

// skipWS skips blanks, newlines and statement separators.
func (p *Parser) skipWS() {
	for {
		p.skipSpace()
		c := p.peek()
		if c == '\n' {
			p.pos++
			p.readHeredocs()
			continue
		}
		if c == ';' && p.at(1) != ';' {
			p.pos++
			continue
		}
		return
	}
}

// skipNL skips whitespace and newlines but not ';'.
func (p *Parser) skipNL() {
	for {
		p.skipSpace()
		if p.peek() == '\n' {
			p.pos++
			p.readHeredocs()
			continue
		}
		return
	}
}

func (p *Parser) readHeredocs() {
	for _, h := range p.pending {
		var body strings.Builder
		for {
			if p.pos >= len(p.s) {
				p.fail("unterminated here-document")
			}
			end := strings.IndexByte(p.s[p.pos:], '\n')
			var line string
			if end < 0 {
				line = p.s[p.pos:]
				p.pos = len(p.s)
			} else {
				line = p.s[p.pos : p.pos+end]
				p.pos += end + 1
			}
			cmp := strings.TrimRight(line, "\r")
			if h.strip {
				cmp = strings.TrimLeft(cmp, "\t")
			}
			if cmp == h.delim {
				break
			}
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			body.WriteString(line + "\n")
		}
		text := body.String()
		if h.quote {
			h.r.Here = &Word{Parts: []*WPart{{Lit: text, Quoted: true}}}
		} else {
			sub := &Parser{s: text}
			h.r.Here = &Word{Parts: sub.parseDQBody(0)}
		}
	}
	p.pending = nil
}

func (p *Parser) peekWord() string {
	i := p.pos
	for i < len(p.s) && (isIdentChar(p.s[i])) {
		i++
	}
	if i == p.pos {
		return ""
	}
	if i < len(p.s) {
		switch p.s[i] {
		case ' ', '\t', '\r', '\n', ';', '(', '{', '}', ')':
		default:
			return ""
		}
	}
	return p.s[p.pos:i]
}

func (p *Parser) eatWord(w string) bool {
	if p.peekWord() == w {
		p.pos += len(w)
		return true
	}
	return false
}

func (p *Parser) expect(c byte) {
	p.skipSpace()
	if p.peek() != c {
		if p.pos >= len(p.s) {
			p.fail("expected '" + string(c) + "' but reached end of input")
		}
		p.fail("expected '" + string(c) + "'")
	}
	p.pos++
}

func (p *Parser) try(f func()) (ok bool) {
	save, sp, bd, pd := p.pos, len(p.pending), p.braceDepth, p.parenDepth
	defer func() {
		if r := recover(); r != nil {
			if _, is := r.(*ParseError); is {
				p.pos, p.braceDepth, p.parenDepth = save, bd, pd
				p.pending = p.pending[:sp]
				ok = false
				return
			}
			panic(r)
		}
	}()
	f()
	return true
}

// ------------------------------------------------------------ statements

var stopWords = map[string]bool{"fi": true, "done": true, "else": true, "elif": true, "elseif": true, "esac": true, "then": true, "do": true}

func (p *Parser) parseStmtList(terms ...string) []Stmt {
	var out []Stmt
	for {
		p.skipWS()
		c := p.peek()
		if c == 0 {
			return out
		}
		if c == '}' && p.braceDepth > 0 {
			return out
		}
		if c == ')' && p.parenDepth > 0 {
			return out
		}
		if c == ';' && p.at(1) == ';' {
			return out
		}
		if w := p.peekWord(); w != "" {
			for _, t := range terms {
				if w == t {
					return out
				}
			}
		}
		out = append(out, p.parseStatement())
	}
}

func (p *Parser) parseStatement() Stmt {
	p.skipSpace()
	w := p.peekWord()
	switch w {
	case "if":
		p.pos += 2
		return p.parseIf()
	case "while", "until":
		p.pos += len(w)
		return p.parseWhile(w == "until")
	case "for":
		p.pos += 3
		return p.parseFor()
	case "foreach":
		save := p.pos
		p.pos += 7
		p.skipSpace()
		if p.peek() == '(' {
			return p.parseForeachParen()
		}
		if p.looksLikeForIn() {
			return p.parseForIn()
		}
		p.pos = save
	case "function":
		p.pos += 8
		return p.parseFunction()
	case "try":
		p.pos += 3
		return p.parseTry()
	case "switch":
		save := p.pos
		p.pos += 6
		p.skipSpace()
		if p.peek() == '(' {
			return p.parseSwitch()
		}
		p.pos = save
	case "case":
		p.pos += 4
		return p.parseCase()
	case "param":
		save := p.pos
		p.pos += 5
		p.skipSpace()
		if p.peek() == '(' {
			p.pos++
			return &ParamStmt{Params: p.parseParamList()}
		}
		p.pos = save
	case "return":
		p.pos += 6
		return &ReturnStmt{E: p.parseOptExpr()}
	case "throw":
		p.pos += 5
		return &ThrowStmt{E: p.parseOptExpr()}
	case "break":
		p.pos += 5
		return &BreakStmt{}
	case "continue":
		p.pos += 8
		return &ContinueStmt{}
	}
	if w != "" && stopWords[w] {
		p.fail("unexpected '" + w + "'")
	}
	// name() { ... }
	if w != "" || isIdentStart(p.peek()) || p.peek() == '-' {
		save := p.pos
		i := p.pos
		for i < len(p.s) && (isIdentChar(p.s[i]) || p.s[i] == '-' || p.s[i] == '.' || p.s[i] == ':') {
			i++
		}
		name := p.s[p.pos:i]
		p.pos = i
		p.skipSpace()
		if name != "" && p.peek() == '(' {
			p.pos++
			p.skipSpace()
			if p.peek() == ')' {
				p.pos++
				p.skipNL()
				if p.peek() == '{' {
					return &FuncDef{Name: name, Body: p.parseBlock()}
				}
			}
		}
		p.pos = save
	}
	return p.parseAndOr()
}

func (p *Parser) parseOptExpr() Expr {
	p.skipSpace()
	c := p.peek()
	if c == 0 || c == '\n' || c == ';' || c == '}' || (c == ')' && p.parenDepth > 0) {
		return nil
	}
	return p.parseRHS()
}

func (p *Parser) parseCond() (*Cond, bool) {
	p.skipSpace()
	if p.peek() == '(' {
		p.pos++
		p.parenDepth++
		e := p.parseParenInner()
		p.parenDepth--
		return &Cond{E: e}, false
	}
	s := p.parseAndOr()
	return &Cond{S: s}, true
}

// parseParenInner parses the inside of ( ... ) after the opening paren and consumes ')'.
func (p *Parser) parseParenInner() Expr {
	p.skipNL()
	var e Expr
	if p.try(func() {
		e = p.parseExpr()
		p.skipNL()
		if p.peek() != ')' {
			p.fail("expected ')'")
		}
	}) {
		p.pos++
		return e
	}
	stmts := p.parseStmtList()
	p.expect(')')
	return &SubExpr{Stmts: stmts}
}

// parseBody parses either a { block } or a bash-style body up to one of the terminators.
func (p *Parser) parseBody(opener string, terms ...string) (b *Block, bash bool) {
	p.skipNL()
	if p.peek() == '{' {
		return p.parseBlock(), false
	}
	p.skipWS()
	if opener != "" {
		if !p.eatWord(opener) {
			p.fail("expected '" + opener + "'")
		}
	}
	start := p.pos
	stmts := p.parseStmtList(terms...)
	return &Block{Stmts: stmts, Src: p.s[start:p.pos]}, true
}

func (p *Parser) parseBlock() *Block {
	p.skipSpace()
	if p.peek() != '{' {
		p.fail("expected '{'")
	}
	p.pos++
	p.braceDepth++
	start := p.pos
	b := &Block{}
	p.skipWS()
	if p.peekWord() == "param" {
		save := p.pos
		p.pos += 5
		p.skipSpace()
		if p.peek() == '(' {
			p.pos++
			b.Params = p.parseParamList()
		} else {
			p.pos = save
		}
	}
	b.Stmts = p.parseStmtList()
	p.skipWS()
	if p.peek() != '}' {
		p.fail("expected '}'")
	}
	b.Src = p.s[start:p.pos]
	p.pos++
	p.braceDepth--
	return b
}

func (p *Parser) parseParamList() []Param {
	var ps []Param
	for {
		p.skipNL()
		if p.peek() == ')' {
			p.pos++
			return ps
		}
		if p.peek() == '[' { // type constraint
			for p.pos < len(p.s) && p.s[p.pos] != ']' {
				p.pos++
			}
			p.pos++
			p.skipSpace()
		}
		if p.peek() != '$' {
			p.fail("expected parameter name")
		}
		p.pos++
		i := p.pos
		for p.pos < len(p.s) && isIdentChar(p.s[p.pos]) {
			p.pos++
		}
		prm := Param{Name: p.s[i:p.pos]}
		p.skipSpace()
		if p.peek() == '=' {
			p.pos++
			p.skipSpace()
			prm.Default = p.parseOrExpr()
		}
		ps = append(ps, prm)
		p.skipNL()
		if p.peek() == ',' {
			p.pos++
		}
	}
}

func (p *Parser) parseIf() Stmt {
	n := &IfStmt{}
	bash := false
	for {
		cond, bashCond := p.parseCond()
		p.skipWS()
		var body *Block
		if p.peek() == '{' {
			body = p.parseBlock()
		} else {
			if !p.eatWord("then") && bashCond {
				p.fail("expected 'then'")
			}
			start := p.pos
			stmts := p.parseStmtList("elif", "elseif", "else", "fi")
			body, bash = &Block{Stmts: stmts, Src: p.s[start:p.pos]}, true
		}
		n.Conds = append(n.Conds, cond)
		n.Blocks = append(n.Blocks, body)

		save := p.pos
		p.skipWS()
		w := p.peekWord()
		switch w {
		case "elif", "elseif":
			p.pos += len(w)
			continue
		case "else":
			p.pos += 4
			p.skipNL()
			if p.peek() == '{' {
				n.Else = p.parseBlock()
			} else {
				start := p.pos
				stmts := p.parseStmtList("fi")
				n.Else = &Block{Stmts: stmts, Src: p.s[start:p.pos]}
				bash = true
			}
			save = p.pos
			p.skipWS()
			w = p.peekWord()
		}
		if w == "fi" {
			p.pos += 2
			return n
		}
		if bash {
			p.fail("expected 'fi'")
		}
		p.pos = save
		return n
	}
}

func (p *Parser) parseWhile(until bool) Stmt {
	cond, _ := p.parseCond()
	p.skipWS()
	body, bash := p.parseBody("do", "done")
	if bash {
		p.skipWS()
		if !p.eatWord("done") {
			p.fail("expected 'done'")
		}
	}
	return &WhileStmt{Cond: cond, Body: body, Until: until}
}

func (p *Parser) parseFor() Stmt {
	p.skipSpace()
	if p.peek() == '(' {
		p.pos++
		p.parenDepth++
		f := &ForStmt{}
		p.skipSpace()
		if p.peek() != ';' {
			f.Init = p.parseAndOr()
		}
		p.expect(';')
		p.skipSpace()
		if p.peek() != ';' {
			f.Cond = p.parseExpr()
		}
		p.expect(';')
		p.skipSpace()
		if p.peek() != ')' {
			f.Step = p.parseAndOr()
		}
		p.expect(')')
		p.parenDepth--
		f.Body = p.parseBlock()
		return f
	}
	return p.parseForIn()
}

func (p *Parser) looksLikeForIn() bool {
	save := p.pos
	defer func() { p.pos = save }()
	p.skipSpace()
	if !isIdentStart(p.peek()) {
		return false
	}
	for isIdentChar(p.peek()) {
		p.pos++
	}
	p.skipSpace()
	return p.peekWord() == "in"
}

func (p *Parser) parseForIn() Stmt {
	p.skipSpace()
	i := p.pos
	for isIdentChar(p.peek()) {
		p.pos++
	}
	name := p.s[i:p.pos]
	if name == "" {
		p.fail("expected loop variable")
	}
	p.skipSpace()
	if !p.eatWord("in") {
		p.fail("expected 'in'")
	}
	arr := &ArrayExpr{}
	for {
		p.skipSpace()
		c := p.peek()
		if c == 0 || c == '\n' || c == ';' || c == '{' {
			break
		}
		arr.Elems = append(arr.Elems, &WordExpr{W: p.parseWord()})
	}
	p.skipWS()
	body, bash := p.parseBody("do", "done")
	if bash {
		p.skipWS()
		if !p.eatWord("done") {
			p.fail("expected 'done'")
		}
	}
	return &ForeachStmt{Var: name, Iter: arr, Body: body}
}

func (p *Parser) parseForeachParen() Stmt {
	p.pos++ // (
	p.parenDepth++
	p.skipSpace()
	if p.peek() != '$' {
		p.fail("expected loop variable")
	}
	p.pos++
	i := p.pos
	for isIdentChar(p.peek()) {
		p.pos++
	}
	name := p.s[i:p.pos]
	p.skipSpace()
	if !p.eatWord("in") {
		p.fail("expected 'in'")
	}
	p.skipSpace()
	iter := p.parseRHS()
	p.expect(')')
	p.parenDepth--
	return &ForeachStmt{Var: name, Iter: iter, Body: p.parseBlock()}
}

func (p *Parser) parseFunction() Stmt {
	p.skipSpace()
	i := p.pos
	for p.pos < len(p.s) && !isSpace(p.s[p.pos]) && p.s[p.pos] != '(' && p.s[p.pos] != '{' && p.s[p.pos] != '\n' {
		p.pos++
	}
	name := p.s[i:p.pos]
	if name == "" {
		p.fail("expected function name")
	}
	p.skipSpace()
	var params []Param
	if p.peek() == '(' {
		p.pos++
		params = p.parseParamList()
	}
	p.skipNL()
	b := p.parseBlock()
	if params != nil {
		b.Params = params
	}
	return &FuncDef{Name: name, Body: b}
}

func (p *Parser) parseTry() Stmt {
	t := &TryStmt{Body: p.parseBlock()}
	for {
		save := p.pos
		p.skipNL()
		switch p.peekWord() {
		case "catch":
			p.pos += 5
			p.skipSpace()
			for p.peek() == '[' { // catch [Type]
				for p.pos < len(p.s) && p.s[p.pos] != ']' {
					p.pos++
				}
				p.pos++
				p.skipSpace()
			}
			t.Catch = p.parseBlock()
			continue
		case "finally":
			p.pos += 7
			t.Finally = p.parseBlock()
			continue
		}
		p.pos = save
		return t
	}
}

func (p *Parser) parseSwitch() Stmt {
	p.pos++ // (
	p.parenDepth++
	sw := &SwitchStmt{Subject: p.parseRHS()}
	p.expect(')')
	p.parenDepth--
	p.skipNL()
	if p.peek() != '{' {
		p.fail("expected '{'")
	}
	p.pos++
	p.braceDepth++
	for {
		p.skipWS()
		if p.peek() == '}' {
			p.pos++
			p.braceDepth--
			return sw
		}
		if p.peek() == 0 {
			p.fail("expected '}'")
		}
		if p.peekWord() == "default" {
			p.pos += 7
			sw.Default = p.parseBlock()
			continue
		}
		m := p.parseOrExpr()
		sw.Cases = append(sw.Cases, &SwitchCase{Match: m, Body: p.parseBlock()})
	}
}

func (p *Parser) parseCase() Stmt {
	p.skipSpace()
	subj := p.parseWord()
	p.skipWS()
	if !p.eatWord("in") {
		p.fail("expected 'in'")
	}
	sw := &SwitchStmt{Subject: &WordExpr{W: subj}}
	for {
		p.skipWS()
		if p.eatWord("esac") {
			return sw
		}
		if p.peek() == 0 {
			p.fail("expected 'esac'")
		}
		if p.peek() == '(' {
			p.pos++
		}
		var pats []Expr
		p.parenDepth++
		for {
			p.skipSpace()
			pats = append(pats, &WordExpr{W: p.parseWord()})
			p.skipSpace()
			if p.peek() == '|' {
				p.pos++
				continue
			}
			break
		}
		p.parenDepth--
		p.expect(')')
		start := p.pos
		stmts := p.parseStmtList("esac")
		body := &Block{Stmts: stmts, Src: p.s[start:p.pos]}
		if p.has(";;") {
			p.pos += 2
		}
		for _, pt := range pats {
			sw.Cases = append(sw.Cases, &SwitchCase{Match: &UnExpr{Op: "glob", X: pt}, Body: body})
		}
	}
}

// ------------------------------------------------------------ pipelines

func (p *Parser) parseAndOr() Stmt {
	left := p.parsePipeline()
	for {
		p.skipSpace()
		if p.has("&&") || p.has("||") {
			op := p.s[p.pos : p.pos+2]
			p.pos += 2
			p.skipNL()
			right := p.parsePipeline()
			left = &AndOr{L: left, R: right, Op: op}
			continue
		}
		return left
	}
}

func (p *Parser) parsePipeline() Stmt {
	p.skipSpace()
	if a := p.tryAssign(); a != nil {
		return a
	}
	start := p.pos
	pl := &Pipeline{}
	if p.peek() == '!' && (isSpace(p.at(1))) {
		pl.Not = true
		p.pos++
	}
	for {
		pl.Cmds = append(pl.Cmds, p.parseCommand())
		p.skipSpace()
		if p.peek() == '|' && p.at(1) != '|' {
			p.pos++
			p.skipNL()
			continue
		}
		break
	}
	p.skipSpace()
	if p.peek() == '&' && p.at(1) != '&' {
		pl.Bg = true
		p.pos++
	}
	pl.Src = strings.TrimSpace(p.s[start:p.pos])
	return pl
}

var assignOps = []string{"+=", "-=", "*=", "/=", "%=", "="}

func (p *Parser) tryAssign() Stmt {
	save := p.pos
	c := p.peek()
	if c == '$' {
		var target Expr
		if !p.try(func() { target = p.parsePostfix(true) }) {
			p.pos = save
			return nil
		}
		switch target.(type) {
		case *VarExpr, *PropExpr, *IndexExpr:
		default:
			p.pos = save
			return nil
		}
		p.skipSpace()
		if p.has("++") || p.has("--") {
			d := int64(1)
			if p.peek() == '-' {
				d = -1
			}
			p.pos += 2
			return &Assign{Target: target, Op: "++", Value: &LitExpr{V: d}}
		}
		for _, op := range assignOps {
			if p.has(op) && !(op == "=" && p.at(1) == '=') {
				p.pos += len(op)
				p.skipSpace()
				return &Assign{Target: target, Op: op, Value: p.parseRHS()}
			}
		}
		p.pos = save
		return nil
	}
	if isIdentStart(c) {
		i := p.pos
		for i < len(p.s) && isIdentChar(p.s[i]) {
			i++
		}
		if i < len(p.s) && p.s[i] == '=' && (i+1 >= len(p.s) || p.s[i+1] != '=') {
			name := p.s[p.pos:i]
			p.pos = i + 1
			var val Expr = &LitExpr{V: ""}
			if c := p.peek(); !isSpace(c) && c != '\n' && c != 0 && c != ';' {
				val = &WordExpr{W: p.parseWord()}
			}
			return &Assign{Target: &VarExpr{Name: name}, Op: "=", Value: val}
		}
	}
	return nil
}

func (p *Parser) startsExprChar() bool {
	c := p.peek()
	switch {
	case c == '$' || c == '(' || c == '"' || c == '\'' || isDigit(c):
		return true
	case c == '@':
		return p.at(1) == '(' || p.at(1) == '{'
	case c == '[':
		i := p.pos + 1
		if i >= len(p.s) || !isIdentStart(p.s[i]) {
			return false
		}
		for i < len(p.s) && (isIdentChar(p.s[i]) || p.s[i] == '.' || p.s[i] == '[' || p.s[i] == ']') {
			if p.s[i] == ']' {
				return true
			}
			i++
		}
	}
	return false
}

func (p *Parser) atExprEnd() bool {
	p.skipSpace()
	c := p.peek()
	switch c {
	case 0, '\n', ';', '|', '>', '<', '&':
		return true
	case ')':
		return p.parenDepth > 0
	case '}':
		return p.braceDepth > 0
	}
	return false
}

// parseRHS parses the right side of an assignment: an expression, or a pipeline.
func (p *Parser) parseRHS() Expr {
	save := p.pos
	if p.startsExprChar() {
		var e Expr
		if p.try(func() { e = p.parseExpr() }) && p.atExprEnd() && p.peek() != '|' {
			return e
		}
		p.pos = save
	}
	pl := p.parsePipeline()
	return &SubExpr{Stmts: []Stmt{pl}}
}

func (p *Parser) parseCommand() *Command {
	p.skipSpace()
	cmd := &Command{}
	if p.peek() == '&' && isSpace(p.at(1)) {
		p.pos++
		p.skipSpace()
	}
	if p.startsExprChar() {
		save := p.pos
		var e Expr
		if p.try(func() { e = p.parseExpr() }) && p.atExprEnd() {
			cmd.Expr = e
			p.parseRedirsInto(cmd)
			return cmd
		}
		p.pos = save
	}
	for {
		p.skipSpace()
		if p.atCmdEnd() {
			break
		}
		if r := p.tryRedirect(); r != nil {
			cmd.Redirs = append(cmd.Redirs, r)
			continue
		}
		cmd.Words = append(cmd.Words, p.parseWord())
	}
	if len(cmd.Words) == 0 && len(cmd.Redirs) == 0 {
		p.fail("expected a command")
	}
	return cmd
}

func (p *Parser) parseRedirsInto(cmd *Command) {
	for {
		p.skipSpace()
		r := p.tryRedirect()
		if r == nil {
			return
		}
		cmd.Redirs = append(cmd.Redirs, r)
	}
}

func (p *Parser) atCmdEnd() bool {
	switch p.peek() {
	case 0, '\n', ';', '|':
		return true
	case '&':
		return !(p.at(1) == '>')
	case ')':
		return p.parenDepth > 0
	case '}':
		return p.braceDepth > 0
	}
	return false
}

func (p *Parser) tryRedirect() *Redirect {
	save := p.pos
	fd := -2
	c := p.peek()
	switch {
	case c == '&' && p.at(1) == '>':
		fd = -1
		p.pos++
	case (c == '1' || c == '2') && (p.at(1) == '>'):
		fd = int(c - '0')
		p.pos++
	case c == '>' || c == '<':
	default:
		return nil
	}
	op := ""
	switch {
	case p.has(">>"):
		op = ">>"
	case p.has("<<-"):
		op = "<<-"
	case p.has("<<"):
		op = "<<"
	case p.has(">"):
		op = ">"
	case p.has("<"):
		op = "<"
	default:
		p.pos = save
		return nil
	}
	p.pos += len(op)
	if fd == -2 {
		if op[0] == '<' {
			fd = 0
		} else {
			fd = 1
		}
	}
	r := &Redirect{Fd: fd, Op: op}
	if op == ">" && p.peek() == '&' && isDigit(p.at(1)) { // 2>&1
		r.Op = "dup"
		r.Dup = int(p.at(1) - '0')
		p.pos += 2
		return r
	}
	p.skipSpace()
	if op == "<<" || op == "<<-" {
		quote := false
		i := p.pos
		if c := p.peek(); c == '\'' || c == '"' {
			quote = true
			p.pos++
			i = p.pos
			for p.pos < len(p.s) && p.s[p.pos] != c {
				p.pos++
			}
			r.Op = "<<"
			p.pending = append(p.pending, &hereDoc{r: r, delim: p.s[i:p.pos], quote: quote, strip: op == "<<-"})
			p.pos++
			return r
		}
		for p.pos < len(p.s) && !isSpace(p.s[p.pos]) && p.s[p.pos] != '\n' && p.s[p.pos] != ';' {
			p.pos++
		}
		r.Op = "<<"
		p.pending = append(p.pending, &hereDoc{r: r, delim: p.s[i:p.pos], quote: false, strip: op == "<<-"})
		return r
	}
	if p.atCmdEnd() {
		p.fail("expected redirect target")
	}
	r.Target = p.parseWord()
	return r
}

// ------------------------------------------------------------ words

func (p *Parser) parseWord() *Word {
	w := &Word{}
	var lit strings.Builder
	glob := false
	flush := func() {
		if lit.Len() > 0 {
			w.Parts = append(w.Parts, &WPart{Lit: lit.String(), Glob: glob})
			lit.Reset()
			glob = false
		}
	}
	atStart := func() bool { return len(w.Parts) == 0 && lit.Len() == 0 }
loop:
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch c {
		case ' ', '\t', '\r', '\n', ';', '|', '<', '>', '&':
			break loop
		case ')':
			if p.parenDepth > 0 {
				break loop
			}
			lit.WriteByte(c)
			p.pos++
		case '}':
			if p.braceDepth > 0 {
				break loop
			}
			lit.WriteByte(c)
			p.pos++
		case '(':
			if atStart() {
				p.pos++
				p.parenDepth++
				e := p.parseParenInner()
				p.parenDepth--
				w.Parts = append(w.Parts, &WPart{E: p.wordChain(e)})
			} else {
				lit.WriteByte(c)
				p.pos++
			}
		case '@':
			if atStart() && (p.at(1) == '(' || p.at(1) == '{') {
				flush()
				w.Parts = append(w.Parts, &WPart{E: p.parsePrimary()})
			} else {
				lit.WriteByte(c)
				p.pos++
			}
		case '{':
			if atStart() && p.at(1) != '}' && p.at(1) != 0 {
				w.Parts = append(w.Parts, &WPart{E: &BlockExpr{B: p.parseBlock()}})
			} else {
				lit.WriteByte(c)
				p.pos++
			}
		case '\'':
			flush()
			p.pos++
			i := p.pos
			for p.pos < len(p.s) && p.s[p.pos] != '\'' {
				p.pos++
			}
			if p.pos >= len(p.s) {
				p.fail("unterminated string")
			}
			w.Parts = append(w.Parts, &WPart{Lit: p.s[i:p.pos], Quoted: true})
			p.pos++
		case '"':
			flush()
			p.pos++
			parts := p.parseDQBody('"')
			p.pos++
			if len(parts) == 0 {
				parts = []*WPart{{Lit: "", Quoted: true}}
			}
			w.Parts = append(w.Parts, parts...)
		case '$':
			if e := p.parseDollar(true); e != nil {
				flush()
				w.Parts = append(w.Parts, &WPart{E: e})
			} else {
				lit.WriteByte('$')
				p.pos++
			}
		case '`':
			p.pos++
			if p.pos < len(p.s) {
				lit.WriteByte(bt(p.s[p.pos]))
				p.pos++
			}
		case '\\':
			n := p.at(1)
			if n != 0 && strings.IndexByte(" \"'$*?[]&|;<>(){}#~`!", n) >= 0 {
				lit.WriteByte(n)
				p.pos += 2
			} else {
				lit.WriteByte('\\')
				p.pos++
			}
		case '*', '?':
			glob = true
			lit.WriteByte(c)
			p.pos++
		case '[':
			glob = true
			lit.WriteByte(c)
			p.pos++
		case '~':
			if atStart() && (p.at(1) == 0 || p.at(1) == '/' || p.at(1) == '\\' || isSpace(p.at(1)) || p.at(1) == '\n') {
				w.Parts = append(w.Parts, &WPart{Tilde: true})
				p.pos++
			} else {
				lit.WriteByte(c)
				p.pos++
			}
		default:
			lit.WriteByte(c)
			p.pos++
		}
	}
	flush()
	if len(w.Parts) == 0 {
		p.fail("expected a word")
	}
	return w
}

func bt(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	case 'r':
		return '\r'
	case '0':
		return 0
	}
	return c
}

// parseDQBody parses text up to the terminator (0 = end of input), producing parts.
// The terminator itself is not consumed.
func (p *Parser) parseDQBody(term byte) []*WPart {
	var parts []*WPart
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			parts = append(parts, &WPart{Lit: lit.String(), Quoted: true})
			lit.Reset()
		}
	}
	for {
		if p.pos >= len(p.s) {
			if term != 0 {
				p.fail("unterminated string")
			}
			flush()
			return parts
		}
		c := p.s[p.pos]
		if term != 0 && c == term {
			flush()
			return parts
		}
		switch c {
		case '$':
			if e := p.parseDollar(false); e != nil {
				flush()
				parts = append(parts, &WPart{E: e, Quoted: true})
			} else {
				lit.WriteByte('$')
				p.pos++
			}
		case '`':
			p.pos++
			if p.pos < len(p.s) {
				lit.WriteByte(bt(p.s[p.pos]))
				p.pos++
			}
		case '\\':
			n := p.at(1)
			if n == '"' || n == '\\' || n == '$' || n == '`' {
				lit.WriteByte(n)
				p.pos += 2
			} else {
				lit.WriteByte('\\')
				p.pos++
			}
		default:
			lit.WriteByte(c)
			p.pos++
		}
	}
}

// parseDollar parses a variable reference or $( ) at '$'. Returns nil for a lone '$'.
func (p *Parser) parseDollar(allowChain bool) Expr {
	n := p.at(1)
	var e Expr
	switch {
	case n == '(' && p.at(2) == '(':
		depth := 0
		for i := p.pos + 3; i < len(p.s); i++ {
			switch p.s[i] {
			case '(':
				depth++
			case ')':
				if depth == 0 && i+1 < len(p.s) && p.s[i+1] == ')' {
					text := bareVarsToDollar(p.s[p.pos+3 : i])
					sub := &Parser{s: text}
					expr := sub.parseExpr()
					sub.skipSpace()
					if sub.pos < len(sub.s) {
						p.fail("bad arithmetic expression")
					}
					p.pos = i + 2
					return &ArithExpr{E: expr}
				}
				depth--
			}
		}
		p.fail("unterminated $((")
	case n == '(':
		p.pos += 2
		p.parenDepth++
		stmts := p.parseStmtList()
		p.expect(')')
		p.parenDepth--
		return &SubExpr{Stmts: stmts}
	case n == '{':
		end := strings.IndexByte(p.s[p.pos:], '}')
		if end < 0 {
			p.pos++
			p.fail("unterminated ${")
		}
		name := p.s[p.pos+2 : p.pos+end]
		p.pos += end + 1
		e = &VarExpr{Name: name}
	case n == '?' || n == '$' || n == '#' || n == '@' || n == '*':
		p.pos += 2
		e = &VarExpr{Name: string(n)}
	case isDigit(n):
		i := p.pos + 1
		for i < len(p.s) && isDigit(p.s[i]) {
			i++
		}
		e = &VarExpr{Name: p.s[p.pos+1 : i]}
		p.pos = i
	case isIdentStart(n):
		i := p.pos + 1
		for i < len(p.s) && isIdentChar(p.s[i]) {
			i++
		}
		if i+1 < len(p.s) && p.s[i] == ':' && isIdentStart(p.s[i+1]) {
			j := i + 1
			for j < len(p.s) && isIdentChar(p.s[j]) {
				j++
			}
			switch strings.ToLower(p.s[p.pos+1 : i]) {
			case "env", "global", "script", "local", "private":
				i = j
			}
		}
		e = &VarExpr{Name: p.s[p.pos+1 : i]}
		p.pos = i
	default:
		return nil
	}
	if allowChain {
		e = p.wordChain(e)
	}
	return e
}

// ------------------------------------------------------------ expressions

func (p *Parser) parseExpr() Expr { return p.parseOrExpr() }

var cmpOps = map[string]bool{
	"eq": true, "ne": true, "gt": true, "ge": true, "lt": true, "le": true,
	"like": true, "notlike": true, "match": true, "notmatch": true,
	"contains": true, "notcontains": true, "in": true, "notin": true,
	"replace": true, "split": true, "join": true, "is": true, "isnot": true, "f": true,
}

// peekDashOp reads -name at the cursor without consuming it.
func (p *Parser) peekDashOp() (string, int) {
	if p.peek() != '-' || !isIdentStart(p.at(1)) {
		return "", 0
	}
	i := p.pos + 1
	for i < len(p.s) && isIdentStart(p.s[i]) {
		i++
	}
	name := strings.ToLower(p.s[p.pos+1 : i])
	return name, i - p.pos
}

func (p *Parser) parseOrExpr() Expr {
	left := p.parseAndExpr()
	for {
		p.skipSpace()
		name, n := p.peekDashOp()
		if name == "or" || name == "xor" {
			p.pos += n
			p.skipNL()
			left = &BinExpr{Op: name, L: left, R: p.parseAndExpr()}
			continue
		}
		return left
	}
}

func (p *Parser) parseAndExpr() Expr {
	left := p.parseNotExpr()
	for {
		p.skipSpace()
		name, n := p.peekDashOp()
		if name == "and" {
			p.pos += n
			p.skipNL()
			left = &BinExpr{Op: "and", L: left, R: p.parseNotExpr()}
			continue
		}
		return left
	}
}

func (p *Parser) parseNotExpr() Expr {
	p.skipSpace()
	if name, n := p.peekDashOp(); name == "not" {
		p.pos += n
		return &UnExpr{Op: "not", X: p.parseNotExpr()}
	}
	if p.peek() == '!' && p.at(1) != '=' {
		p.pos++
		return &UnExpr{Op: "not", X: p.parseNotExpr()}
	}
	return p.parseCmpExpr()
}

func (p *Parser) parseCmpExpr() Expr {
	left := p.parseCommaExpr()
	for {
		p.skipSpace()
		name, n := p.peekDashOp()
		base := name
		cs := false
		if !cmpOps[base] && len(base) > 1 && (base[0] == 'c' || base[0] == 'i') && cmpOps[base[1:]] {
			cs = base[0] == 'c'
			base = base[1:]
		}
		if cmpOps[base] {
			p.pos += n
			p.skipNL()
			op := base
			if cs {
				op = "c" + base
			}
			left = &BinExpr{Op: op, L: left, R: p.parseCommaExpr()}
			continue
		}
		return left
	}
}

func (p *Parser) parseCommaExpr() Expr {
	first := p.parseRange()
	p.skipSpace()
	if p.peek() != ',' {
		return first
	}
	arr := &ArrayExpr{Elems: []Expr{first}}
	for {
		p.skipSpace()
		if p.peek() != ',' {
			return arr
		}
		p.pos++
		p.skipNL()
		arr.Elems = append(arr.Elems, p.parseRange())
	}
}

func (p *Parser) parseRange() Expr {
	left := p.parseAdd()
	p.skipSpace()
	if p.has("..") {
		p.pos += 2
		p.skipSpace()
		return &BinExpr{Op: "..", L: left, R: p.parseAdd()}
	}
	return left
}

func (p *Parser) parseAdd() Expr {
	left := p.parseMul()
	for {
		p.skipSpace()
		c := p.peek()
		if (c == '+' || c == '-') && p.at(1) != '=' && p.at(1) != c && !isIdentStart(p.at(1)) {
			p.pos++
			p.skipNL()
			left = &BinExpr{Op: string(c), L: left, R: p.parseMul()}
			continue
		}
		return left
	}
}

func (p *Parser) parseMul() Expr {
	left := p.parseUnary()
	for {
		p.skipSpace()
		c := p.peek()
		if (c == '*' || c == '/' || c == '%') && p.at(1) != '=' {
			p.pos++
			p.skipNL()
			left = &BinExpr{Op: string(c), L: left, R: p.parseUnary()}
			continue
		}
		return left
	}
}

func (p *Parser) parseUnary() Expr {
	p.skipSpace()
	c := p.peek()
	switch {
	case c == '-' && p.at(1) != '-' && !isIdentStart(p.at(1)):
		p.pos++
		return &UnExpr{Op: "neg", X: p.parseUnary()}
	case c == '+' && p.at(1) != '+':
		p.pos++
		return p.parseUnary()
	case c == '!' && p.at(1) != '=':
		p.pos++
		return &UnExpr{Op: "not", X: p.parseUnary()}
	case c == '-' && isIdentStart(p.at(1)):
		if name, _ := p.peekDashOp(); name == "not" {
			p.pos += 4
			return &UnExpr{Op: "not", X: p.parseUnary()}
		}
	case c == '[':
		save := p.pos
		i := p.pos + 1
		for i < len(p.s) && p.s[i] != ']' && p.s[i] != '\n' {
			i++
		}
		if i < len(p.s) && p.s[i] == ']' {
			typ := strings.ToLower(strings.TrimSpace(p.s[p.pos+1 : i]))
			p.pos = i + 1
			if c2 := p.peek(); c2 == '$' || c2 == '(' || c2 == '"' || c2 == '\'' || isDigit(c2) || c2 == '@' {
				return &CastExpr{Type: typ, X: p.parseUnary()}
			}
		}
		p.pos = save
	}
	return p.parsePostfix(false)
}

func (p *Parser) parsePostfix(lvalueOnly bool) Expr {
	x := p.parsePrimary()
	for {
		switch {
		case p.peek() == '.' && isIdentStart(p.at(1)):
			i := p.pos + 1
			for i < len(p.s) && isIdentChar(p.s[i]) {
				i++
			}
			name := p.s[p.pos+1 : i]
			p.pos = i
			prop := &PropExpr{X: x, Name: name}
			if p.peek() == '(' && !lvalueOnly {
				p.pos++
				p.parenDepth++
				args := p.parseArgList()
				p.parenDepth--
				x = &CallExpr{X: prop, Args: args}
			} else {
				x = prop
			}
		case p.peek() == '[':
			p.pos++
			p.skipNL()
			idx := p.parseOrExpr()
			p.skipNL()
			p.expect(']')
			x = &IndexExpr{X: x, I: idx}
		default:
			return x
		}
	}
}

func (p *Parser) parseArgList() []Expr {
	var args []Expr
	for {
		p.skipNL()
		if p.peek() == ')' {
			p.pos++
			return args
		}
		args = append(args, p.parseOrExpr())
		p.skipNL()
		if p.peek() == ',' {
			p.pos++
		} else if p.peek() != ')' {
			p.fail("expected ',' or ')'")
		}
	}
}

func (p *Parser) parsePrimary() Expr {
	p.skipSpace()
	c := p.peek()
	switch {
	case c == 0:
		p.fail("unexpected end of input")
	case isDigit(c) || (c == '.' && isDigit(p.at(1))):
		return p.parseNumber()
	case c == '\'':
		p.pos++
		var sb strings.Builder
		for {
			if p.pos >= len(p.s) {
				p.fail("unterminated string")
			}
			ch := p.s[p.pos]
			if ch == '\'' {
				if p.at(1) == '\'' {
					sb.WriteByte('\'')
					p.pos += 2
					continue
				}
				p.pos++
				return &LitExpr{V: sb.String()}
			}
			sb.WriteByte(ch)
			p.pos++
		}
	case c == '"':
		p.pos++
		parts := p.parseDQBody('"')
		p.pos++
		return &InterpExpr{Parts: parts}
	case c == '$':
		if e := p.parseDollar(false); e != nil {
			return e
		}
		p.fail("unexpected '$'")
	case c == '(':
		p.pos++
		p.parenDepth++
		e := p.parseParenInner()
		p.parenDepth--
		return e
	case c == '@' && p.at(1) == '(':
		p.pos += 2
		p.parenDepth++
		stmts := p.parseStmtList()
		p.expect(')')
		p.parenDepth--
		return &SubExpr{Stmts: stmts, Array: true}
	case c == '@' && p.at(1) == '{':
		return p.parseHash()
	case c == '{':
		return &BlockExpr{B: p.parseBlock()}
	}
	p.fail("unexpected '" + string(c) + "' in expression")
	return nil
}

func (p *Parser) parseNumber() Expr {
	i := p.pos
	if p.has("0x") || p.has("0X") {
		j := i + 2
		for j < len(p.s) && strings.IndexByte("0123456789abcdefABCDEF", p.s[j]) >= 0 {
			j++
		}
		n, _ := strconv.ParseInt(p.s[i+2:j], 16, 64)
		p.pos = j
		return &LitExpr{V: n}
	}
	for i < len(p.s) && isDigit(p.s[i]) {
		i++
	}
	isF := false
	if i < len(p.s) && p.s[i] == '.' && i+1 < len(p.s) && isDigit(p.s[i+1]) {
		isF = true
		i++
		for i < len(p.s) && isDigit(p.s[i]) {
			i++
		}
	}
	text := p.s[p.pos:i]
	p.pos = i
	// size suffixes
	mult := int64(1)
	for _, sfx := range []struct {
		s string
		m int64
	}{{"kb", 1 << 10}, {"mb", 1 << 20}, {"gb", 1 << 30}, {"tb", 1 << 40}} {
		if len(p.s) >= p.pos+2 && strings.EqualFold(p.s[p.pos:p.pos+2], sfx.s) && !isIdentChar(p.at(2)) {
			mult = sfx.m
			p.pos += 2
			break
		}
	}
	if isIdentChar(p.peek()) {
		p.fail("invalid number")
	}
	if isF {
		f, _ := strconv.ParseFloat(text, 64)
		return &LitExpr{V: f * float64(mult)}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		f, _ := strconv.ParseFloat(text, 64)
		return &LitExpr{V: f}
	}
	return &LitExpr{V: n * mult}
}

func (p *Parser) parseHash() Expr {
	p.pos += 2
	p.braceDepth++
	h := &HashExpr{}
	for {
		p.skipWS()
		if p.peek() == '}' {
			p.pos++
			p.braceDepth--
			return h
		}
		if p.peek() == 0 {
			p.fail("expected '}'")
		}
		var key Expr
		if c := p.peek(); c == '"' || c == '\'' {
			key = p.parsePrimary()
		} else {
			i := p.pos
			for p.pos < len(p.s) && !isSpace(p.s[p.pos]) && p.s[p.pos] != '=' && p.s[p.pos] != '\n' {
				p.pos++
			}
			if i == p.pos {
				p.fail("expected key")
			}
			key = &LitExpr{V: p.s[i:p.pos]}
		}
		p.skipSpace()
		if p.peek() != '=' {
			p.fail("expected '=' in hashtable")
		}
		p.pos++
		p.skipSpace()
		h.Keys = append(h.Keys, key)
		h.Vals = append(h.Vals, p.parseRHS())
	}
}

// bareVarsToDollar prefixes bare identifiers in a bash arithmetic expression with '$'.
func bareVarsToDollar(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isIdentStart(c) && (i == 0 || (s[i-1] != '$' && s[i-1] != '.' && !isIdentChar(s[i-1]))) {
			sb.WriteByte('$')
		}
		if c == '*' && i+1 < len(s) && s[i+1] == '*' {
			sb.WriteString("*")
			i++
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// wordChain applies .property and [index] suffixes directly attached to a value in a command word.
func (p *Parser) wordChain(e Expr) Expr {
	for {
		if p.peek() == '.' && isIdentStart(p.at(1)) {
			i := p.pos + 1
			for i < len(p.s) && isIdentChar(p.s[i]) {
				i++
			}
			e = &PropExpr{X: e, Name: p.s[p.pos+1 : i], Fallback: true}
			p.pos = i
			continue
		}
		if p.peek() == '[' {
			end := strings.IndexByte(p.s[p.pos:], ']')
			if end > 1 {
				inner := p.s[p.pos+1 : p.pos+end]
				if !strings.ContainsAny(inner, " \t\n*?/") || strings.HasPrefix(inner, "'") || strings.HasPrefix(inner, "\"") {
					sub := &Parser{s: inner}
					var ix Expr
					ok := sub.try(func() {
						ix = sub.parseExpr()
						sub.skipSpace()
						if sub.pos < len(sub.s) {
							sub.fail("trailing")
						}
					})
					if ok {
						e = &IndexExpr{X: e, I: ix}
						p.pos += end + 1
						continue
					}
				}
			}
		}
		return e
	}
}
