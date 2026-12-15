package shell

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

func init() {
	reg("awk", "awk [-F fs] [-v var=val] 'program' [file...]", "Pattern scanning and processing language.", biAwk)
	regAlias([]string{"gawk", "mawk", "nawk"}, "awk")
}

// ------------------------------------------------------------ values

type aval struct {
	s    string
	n    float64
	kind int // 0 string, 1 number, 2 numeric-looking string from input
}

func aNum(f float64) aval { return aval{n: f, kind: 1} }
func aStr(s string) aval  { return aval{s: s} }
func aInput(s string) aval {
	t := strings.TrimSpace(s)
	if t != "" && numRe.MatchString(t) {
		f, _ := strconv.ParseFloat(t, 64)
		return aval{s: s, n: f, kind: 2}
	}
	return aval{s: s}
}

func (v aval) num() float64 {
	switch v.kind {
	case 1, 2:
		return v.n
	}
	t := strings.TrimSpace(v.s)
	// leading numeric prefix
	m := leadNumRe.FindString(t)
	if m == "" {
		if strings.HasPrefix(t, "0x") {
			return 0
		}
		return 0
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(m), 64)
	return f
}

func (v aval) str() string {
	if v.kind == 1 {
		if v.n == math.Trunc(v.n) && math.Abs(v.n) < 1e16 {
			return strconv.FormatInt(int64(v.n), 10)
		}
		return strconv.FormatFloat(v.n, 'g', 6, 64)
	}
	return v.s
}

func (v aval) truthy() bool {
	switch v.kind {
	case 1, 2:
		return v.n != 0
	}
	return v.s != ""
}

func aBool(b bool) aval {
	if b {
		return aNum(1)
	}
	return aNum(0)
}

// ------------------------------------------------------------ lexer

type atok struct {
	kind string // num str regex ident func op nl eof
	text string
}

type alexer struct {
	s    string
	pos  int
	prev atok
}

func (l *alexer) next() (atok, error) {
	t, err := l.scan()
	l.prev = t
	return t, err
}

func (l *alexer) regexAllowed() bool {
	switch l.prev.kind {
	case "num", "str", "ident", "regex":
		return false
	case "op":
		return l.prev.text != ")" && l.prev.text != "]" && l.prev.text != "$" || l.prev.text == "$"
	}
	return true
}

var awkKeywords = map[string]bool{"BEGIN": true, "END": true, "if": true, "else": true, "while": true, "for": true, "do": true,
	"break": true, "continue": true, "next": true, "exit": true, "function": true, "func": true, "print": true, "printf": true,
	"delete": true, "return": true, "in": true, "getline": true}

func (l *alexer) scan() (atok, error) {
	for l.pos < len(l.s) {
		c := l.s[l.pos]
		if c == ' ' || c == '\t' || c == '\r' {
			l.pos++
		} else if c == '\\' && l.pos+1 < len(l.s) && l.s[l.pos+1] == '\n' {
			l.pos += 2
		} else if c == '#' {
			for l.pos < len(l.s) && l.s[l.pos] != '\n' {
				l.pos++
			}
		} else {
			break
		}
	}
	if l.pos >= len(l.s) {
		return atok{kind: "eof"}, nil
	}
	c := l.s[l.pos]
	switch {
	case c == '\n':
		l.pos++
		return atok{kind: "nl"}, nil
	case isDigit(c) || (c == '.' && l.pos+1 < len(l.s) && isDigit(l.s[l.pos+1])):
		i := l.pos
		for i < len(l.s) && (isDigit(l.s[i]) || l.s[i] == '.') {
			i++
		}
		if i < len(l.s) && (l.s[i] == 'e' || l.s[i] == 'E') {
			j := i + 1
			if j < len(l.s) && (l.s[j] == '+' || l.s[j] == '-') {
				j++
			}
			if j < len(l.s) && isDigit(l.s[j]) {
				for j < len(l.s) && isDigit(l.s[j]) {
					j++
				}
				i = j
			}
		}
		t := atok{kind: "num", text: l.s[l.pos:i]}
		l.pos = i
		return t, nil
	case c == '"':
		var sb strings.Builder
		i := l.pos + 1
		for i < len(l.s) && l.s[i] != '"' {
			if l.s[i] == '\\' && i+1 < len(l.s) {
				i++
				switch l.s[i] {
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				case 'r':
					sb.WriteByte('\r')
				case '\\':
					sb.WriteByte('\\')
				case '"':
					sb.WriteByte('"')
				case '/':
					sb.WriteByte('/')
				default:
					sb.WriteByte('\\')
					sb.WriteByte(l.s[i])
				}
			} else {
				sb.WriteByte(l.s[i])
			}
			i++
		}
		if i >= len(l.s) {
			return atok{}, fmt.Errorf("unterminated string")
		}
		l.pos = i + 1
		return atok{kind: "str", text: sb.String()}, nil
	case c == '/' && l.regexAllowed():
		i := l.pos + 1
		var sb strings.Builder
		for i < len(l.s) && l.s[i] != '/' {
			if l.s[i] == '\\' && i+1 < len(l.s) {
				if l.s[i+1] == '/' {
					sb.WriteByte('/')
				} else {
					sb.WriteByte('\\')
					sb.WriteByte(l.s[i+1])
				}
				i += 2
				continue
			}
			if l.s[i] == '\n' {
				return atok{}, fmt.Errorf("newline in regex")
			}
			sb.WriteByte(l.s[i])
			i++
		}
		if i >= len(l.s) {
			return atok{}, fmt.Errorf("unterminated regex")
		}
		l.pos = i + 1
		return atok{kind: "regex", text: sb.String()}, nil
	case isIdentStart(c):
		i := l.pos
		for i < len(l.s) && isIdentChar(l.s[i]) {
			i++
		}
		t := atok{kind: "ident", text: l.s[l.pos:i]}
		if awkKeywords[t.text] {
			t.kind = "kw"
		} else if i < len(l.s) && l.s[i] == '(' {
			t.kind = "func"
		}
		l.pos = i
		return t, nil
	}
	for _, op := range []string{"**=", "&&", "||", "==", "!=", "<=", ">=", "++", "--", "+=", "-=", "*=", "/=", "%=", "^=", "!~", "**", ">>"} {
		if strings.HasPrefix(l.s[l.pos:], op) {
			l.pos += len(op)
			if op == "**" {
				op = "^"
			}
			if op == "**=" {
				op = "^="
			}
			return atok{kind: "op", text: op}, nil
		}
	}
	l.pos++
	return atok{kind: "op", text: string(c)}, nil
}

// ------------------------------------------------------------ AST

type anode interface{}

type (
	aNumLit struct{ v float64 }
	aStrLit struct{ v string }
	aRegex  struct{ re *regexp.Regexp }
	aVar    struct{ name string }
	aField  struct{ idx anode }
	aIndex  struct {
		name string
		idx  []anode
	}
	aBin struct {
		op   string
		l, r anode
	}
	aUn struct {
		op string
		x  anode
	}
	aAssign struct {
		op     string
		target anode
		val    anode
	}
	aIncDec struct {
		target anode
		delta  float64
		post   bool
	}
	aTernary struct{ c, a, b anode }
	aCall    struct {
		name string
		args []anode
	}
	aIn struct {
		key  anode
		name string
	}
	aGroup  struct{ x anode }
	aConcat struct{ l, r anode }
	aMatch  struct {
		l   anode
		re  anode
		neg bool
	}

	// statements
	aPrint struct {
		args   []anode
		printf bool
		redir  string
		target anode
	}
	aExprStmt struct{ e anode }
	aIf       struct {
		cond      anode
		then, els anode
	}
	aWhile struct {
		cond anode
		body anode
		do   bool
	}
	aFor struct {
		init, cond, step anode
		body             anode
	}
	aForIn struct {
		v    string
		arr  string
		body anode
	}
	aBlock  struct{ stmts []anode }
	aNext   struct{}
	aBreak  struct{}
	aCont   struct{}
	aExit   struct{ code anode }
	aReturn struct{ v anode }
	aDelete struct {
		name string
		idx  []anode
	}
)

type aItem struct {
	begin, end bool
	pattern    anode
	pattern2   anode // range
	action     anode // nil means print $0
	inRange    bool
}

type aFunc struct {
	name   string
	params []string
	body   anode
}

// ------------------------------------------------------------ parser

type aparser struct {
	lex   *alexer
	tok   atok
	err   error
	funcs map[string]*aFunc
}

func (p *aparser) advance() {
	if p.err != nil {
		return
	}
	t, err := p.lex.next()
	if err != nil {
		p.err = err
	}
	p.tok = t
}

func (p *aparser) fail(f string, a ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(f, a...)
	}
	panic(p.err)
}

func (p *aparser) isOp(s string) bool { return p.tok.kind == "op" && p.tok.text == s }
func (p *aparser) isKw(s string) bool { return p.tok.kind == "kw" && p.tok.text == s }

func (p *aparser) skipNL() {
	for p.tok.kind == "nl" || p.isOp(";") {
		p.advance()
	}
}
func (p *aparser) skipNLOnly() {
	for p.tok.kind == "nl" {
		p.advance()
	}
}

func (p *aparser) expectOp(s string) {
	if !p.isOp(s) {
		p.fail("syntax error: expected '%s' near '%s'", s, p.tok.text)
	}
	p.advance()
}

func parseAwk(src string) (items []*aItem, funcs map[string]*aFunc, err error) {
	p := &aparser{lex: &alexer{s: src}, funcs: map[string]*aFunc{}}
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	p.advance()
	for {
		p.skipNL()
		if p.tok.kind == "eof" {
			break
		}
		if p.isKw("function") || p.isKw("func") {
			p.advance()
			name := p.tok.text
			p.advance()
			p.expectOp("(")
			var params []string
			for !p.isOp(")") {
				params = append(params, p.tok.text)
				p.advance()
				if p.isOp(",") {
					p.advance()
				}
			}
			p.advance()
			p.skipNLOnly()
			p.funcs[name] = &aFunc{name: name, params: params, body: p.parseBlock()}
			continue
		}
		it := &aItem{}
		switch {
		case p.isKw("BEGIN"):
			it.begin = true
			p.advance()
		case p.isKw("END"):
			it.end = true
			p.advance()
		case p.isOp("{"):
		default:
			it.pattern = p.parseExpr()
			if p.isOp(",") {
				p.advance()
				it.pattern2 = p.parseExpr()
			}
		}
		if p.isOp("{") {
			it.action = p.parseBlock()
		} else if it.begin || it.end {
			p.fail("BEGIN/END requires an action")
		}
		items = append(items, it)
	}
	return items, p.funcs, nil
}

func (p *aparser) parseBlock() anode {
	p.expectOp("{")
	b := &aBlock{}
	for {
		p.skipNL()
		if p.isOp("}") {
			p.advance()
			return b
		}
		if p.tok.kind == "eof" {
			p.fail("unexpected end of program")
		}
		b.stmts = append(b.stmts, p.parseStmt())
	}
}

func (p *aparser) endStmt() {
	if p.isOp(";") || p.tok.kind == "nl" {
		p.advance()
		return
	}
	if p.isOp("}") || p.tok.kind == "eof" {
		return
	}
	p.fail("syntax error near '%s'", p.tok.text)
}

func (p *aparser) parseSimpleOrBlock() anode {
	p.skipNLOnly()
	if p.isOp("{") {
		return p.parseBlock()
	}
	return p.parseStmt()
}

func (p *aparser) parseStmt() anode {
	switch {
	case p.isOp("{"):
		return p.parseBlock()
	case p.isOp(";"):
		p.advance()
		return &aBlock{}
	case p.isKw("if"):
		p.advance()
		p.expectOp("(")
		cond := p.parseExpr()
		p.expectOp(")")
		then := p.parseSimpleOrBlock()
		save := *p.lex
		saveTok := p.tok
		p.skipNL()
		if p.isKw("else") {
			p.advance()
			return &aIf{cond: cond, then: then, els: p.parseSimpleOrBlock()}
		}
		*p.lex = save
		p.tok = saveTok
		return &aIf{cond: cond, then: then}
	case p.isKw("while"):
		p.advance()
		p.expectOp("(")
		cond := p.parseExpr()
		p.expectOp(")")
		return &aWhile{cond: cond, body: p.parseSimpleOrBlock()}
	case p.isKw("do"):
		p.advance()
		body := p.parseSimpleOrBlock()
		p.skipNL()
		if !p.isKw("while") {
			p.fail("expected 'while' after do body")
		}
		p.advance()
		p.expectOp("(")
		cond := p.parseExpr()
		p.expectOp(")")
		p.endStmt()
		return &aWhile{cond: cond, body: body, do: true}
	case p.isKw("for"):
		p.advance()
		p.expectOp("(")
		// for (k in arr)
		if p.tok.kind == "ident" {
			save := *p.lex
			saveTok := p.tok
			name := p.tok.text
			p.advance()
			if p.isKw("in") {
				p.advance()
				arr := p.tok.text
				p.advance()
				if p.isOp(")") {
					p.advance()
					return &aForIn{v: name, arr: arr, body: p.parseSimpleOrBlock()}
				}
			}
			*p.lex = save
			p.tok = saveTok
		}
		f := &aFor{}
		if !p.isOp(";") {
			f.init = p.parseSimple()
		}
		p.expectOp(";")
		if !p.isOp(";") {
			f.cond = p.parseExpr()
		}
		p.expectOp(";")
		if !p.isOp(")") {
			f.step = p.parseSimple()
		}
		p.expectOp(")")
		f.body = p.parseSimpleOrBlock()
		return f
	}
	s := p.parseSimple()
	p.endStmt()
	return s
}

func (p *aparser) parseSimple() anode {
	switch {
	case p.isKw("print") || p.isKw("printf"):
		isPrintf := p.tok.text == "printf"
		p.advance()
		pr := &aPrint{printf: isPrintf}
		if !(p.isOp(";") || p.isOp("}") || p.tok.kind == "nl" || p.tok.kind == "eof" || p.isOp(">") || p.isOp(">>") || p.isOp("|")) {
			grouped := false
			if p.isOp("(") {
				// print (a, b) form: try to parse as parenthesized list
				save := *p.lex
				saveTok := p.tok
				p.advance()
				var args []anode
				ok := true
				for {
					args = append(args, p.parseExprNoIn())
					if p.isOp(",") {
						p.advance()
						continue
					}
					break
				}
				if p.isOp(")") {
					p.advance()
					if p.isOp(";") || p.isOp("}") || p.tok.kind == "nl" || p.tok.kind == "eof" || p.isOp(">") || p.isOp(">>") || p.isOp("|") {
						pr.args = args
						grouped = true
					} else {
						ok = false
					}
				} else {
					ok = false
				}
				if !ok {
					*p.lex = save
					p.tok = saveTok
				}
			}
			if !grouped {
				for {
					pr.args = append(pr.args, p.parseExprNoGT())
					if p.isOp(",") {
						p.advance()
						p.skipNLOnly()
						continue
					}
					break
				}
			}
		}
		if p.isOp(">") || p.isOp(">>") || p.isOp("|") {
			pr.redir = p.tok.text
			p.advance()
			pr.target = p.parseConcatNoGT()
		}
		return pr
	case p.isKw("next"):
		p.advance()
		return &aNext{}
	case p.isKw("break"):
		p.advance()
		return &aBreak{}
	case p.isKw("continue"):
		p.advance()
		return &aCont{}
	case p.isKw("exit"):
		p.advance()
		var code anode
		if !(p.isOp(";") || p.isOp("}") || p.tok.kind == "nl" || p.tok.kind == "eof") {
			code = p.parseExpr()
		}
		return &aExit{code: code}
	case p.isKw("return"):
		p.advance()
		var v anode
		if !(p.isOp(";") || p.isOp("}") || p.tok.kind == "nl" || p.tok.kind == "eof") {
			v = p.parseExpr()
		}
		return &aReturn{v: v}
	case p.isKw("delete"):
		p.advance()
		name := p.tok.text
		p.advance()
		d := &aDelete{name: name}
		if p.isOp("[") {
			p.advance()
			for {
				d.idx = append(d.idx, p.parseExpr())
				if p.isOp(",") {
					p.advance()
					continue
				}
				break
			}
			p.expectOp("]")
		}
		return d
	}
	return &aExprStmt{e: p.parseExpr()}
}

var noGT, noIn bool

func (p *aparser) parseExprNoGT() anode {
	old := noGT
	noGT = true
	defer func() { noGT = old }()
	return p.parseExpr()
}
func (p *aparser) parseConcatNoGT() anode {
	old := noGT
	noGT = true
	defer func() { noGT = old }()
	return p.parseConcat()
}
func (p *aparser) parseExprNoIn() anode { return p.parseExpr() }

func (p *aparser) parseExpr() anode { return p.parseTernary() }

func isLvalue(n anode) bool {
	switch n.(type) {
	case *aVar, *aField, *aIndex:
		return true
	}
	return false
}

func (p *aparser) parseTernary() anode {
	c := p.parseOr()
	if p.isOp("?") {
		p.advance()
		p.skipNLOnly()
		a := p.parseTernary()
		p.skipNLOnly()
		p.expectOp(":")
		p.skipNLOnly()
		b := p.parseTernary()
		return &aTernary{c, a, b}
	}
	if p.tok.kind == "op" && isLvalue(c) {
		switch p.tok.text {
		case "=", "+=", "-=", "*=", "/=", "%=", "^=":
			op := p.tok.text
			p.advance()
			p.skipNLOnly()
			return &aAssign{op: op, target: c, val: p.parseTernary()}
		}
	}
	return c
}

func (p *aparser) parseOr() anode {
	l := p.parseAnd()
	for p.isOp("||") {
		p.advance()
		p.skipNLOnly()
		l = &aBin{"||", l, p.parseAnd()}
	}
	return l
}

func (p *aparser) parseAnd() anode {
	l := p.parseIn()
	for p.isOp("&&") {
		p.advance()
		p.skipNLOnly()
		l = &aBin{"&&", l, p.parseIn()}
	}
	return l
}

func (p *aparser) parseIn() anode {
	l := p.parseMatch()
	for p.isKw("in") {
		p.advance()
		name := p.tok.text
		p.advance()
		l = &aIn{key: l, name: name}
	}
	return l
}

func (p *aparser) parseMatch() anode {
	l := p.parseCmp()
	for p.isOp("~") || p.isOp("!~") {
		neg := p.tok.text == "!~"
		p.advance()
		l = &aMatch{l: l, re: p.parseCmp(), neg: neg}
	}
	return l
}

func (p *aparser) parseCmp() anode {
	l := p.parseConcat()
	for p.tok.kind == "op" {
		op := p.tok.text
		if op == ">" && noGT {
			break
		}
		if op != "<" && op != "<=" && op != "==" && op != "!=" && op != ">" && op != ">=" {
			break
		}
		p.advance()
		l = &aBin{op, l, p.parseConcat()}
	}
	return l
}

func (p *aparser) startsOperand() bool {
	switch p.tok.kind {
	case "num", "str", "regex", "ident", "func":
		return true
	case "kw":
		return p.tok.text == "getline"
	case "op":
		switch p.tok.text {
		case "$", "!", "-", "+", "(", "++", "--":
			return p.tok.text != "-" && p.tok.text != "+"
		}
	}
	return false
}

func (p *aparser) parseConcat() anode {
	l := p.parseAdd()
	for p.startsOperand() && !p.isKw("in") {
		l = &aConcat{l, p.parseAdd()}
	}
	return l
}

func (p *aparser) parseAdd() anode {
	l := p.parseMul()
	for p.isOp("+") || p.isOp("-") {
		op := p.tok.text
		p.advance()
		l = &aBin{op, l, p.parseMul()}
	}
	return l
}

func (p *aparser) parseMul() anode {
	l := p.parseUnary()
	for p.isOp("*") || p.isOp("/") || p.isOp("%") {
		op := p.tok.text
		p.advance()
		l = &aBin{op, l, p.parseUnary()}
	}
	return l
}

func (p *aparser) parseUnary() anode {
	if p.isOp("!") {
		p.advance()
		return &aUn{"!", p.parseUnary()}
	}
	if p.isOp("-") {
		p.advance()
		return &aUn{"-", p.parseUnary()}
	}
	if p.isOp("+") {
		p.advance()
		return &aUn{"+", p.parseUnary()}
	}
	return p.parsePow()
}

func (p *aparser) parsePow() anode {
	l := p.parsePostfix()
	if p.isOp("^") {
		p.advance()
		return &aBin{"^", l, p.parseUnaryPow()}
	}
	return l
}

func (p *aparser) parseUnaryPow() anode {
	if p.isOp("-") {
		p.advance()
		return &aUn{"-", p.parseUnaryPow()}
	}
	return p.parsePow()
}

func (p *aparser) parsePostfix() anode {
	if p.isOp("++") || p.isOp("--") {
		d := 1.0
		if p.tok.text == "--" {
			d = -1
		}
		p.advance()
		t := p.parsePrimary()
		return &aIncDec{target: t, delta: d}
	}
	x := p.parsePrimary()
	if (p.isOp("++") || p.isOp("--")) && isLvalue(x) {
		d := 1.0
		if p.tok.text == "--" {
			d = -1
		}
		p.advance()
		return &aIncDec{target: x, delta: d, post: true}
	}
	return x
}

func (p *aparser) parsePrimary() anode {
	t := p.tok
	switch t.kind {
	case "num":
		p.advance()
		f, _ := strconv.ParseFloat(t.text, 64)
		return &aNumLit{f}
	case "str":
		p.advance()
		return &aStrLit{t.text}
	case "regex":
		p.advance()
		re, err := regexp.Compile(erePosix(t.text))
		if err != nil {
			p.fail("bad regex /%s/: %v", t.text, err)
		}
		return &aRegex{re}
	case "func":
		p.advance()
		p.expectOp("(")
		var args []anode
		p.skipNLOnly()
		for !p.isOp(")") {
			args = append(args, p.parseExpr())
			p.skipNLOnly()
			if p.isOp(",") {
				p.advance()
				p.skipNLOnly()
			}
		}
		p.advance()
		return &aCall{t.text, args}
	case "ident":
		p.advance()
		if p.isOp("[") {
			p.advance()
			var idx []anode
			for {
				idx = append(idx, p.parseExpr())
				if p.isOp(",") {
					p.advance()
					continue
				}
				break
			}
			p.expectOp("]")
			return &aIndex{t.text, idx}
		}
		return &aVar{t.text}
	case "kw":
		if t.text == "getline" {
			p.advance()
			return &aCall{"getline", nil}
		}
	case "op":
		switch t.text {
		case "(":
			p.advance()
			p.skipNLOnly()
			x := p.parseExpr()
			p.skipNLOnly()
			p.expectOp(")")
			return &aGroup{x}
		case "$":
			p.advance()
			var idx anode
			if p.isOp("++") || p.isOp("--") {
				idx = p.parsePostfix()
			} else {
				idx = p.parsePrimary()
			}
			return &aField{idx}
		case "-", "+", "!":
			return p.parseUnary()
		}
	}
	p.fail("syntax error near '%s'", t.text)
	return nil
}

// ------------------------------------------------------------ interpreter

type awkCtrl int

const (
	acNone awkCtrl = iota
	acNext
	acBreak
	acCont
	acExit
	acReturn
)

type awkRT struct {
	c               *Ctx
	vars            map[string]aval
	arrays          map[string]map[string]aval
	fields          []string
	rec             string
	nf              int
	nr              int
	fnr             int
	fs, ofs, ors    string
	funcs           map[string]*aFunc
	retVal          aval
	exitCode        int
	reCache         map[string]*regexp.Regexp
	locals          []map[string]aval
	localArr        []map[string]map[string]aval
	files           map[string]*os.File
	lines           []string
	lineIdx         int
	filename        string
	rstart, rlength float64
	randSeed        float64
}

func (rt *awkRT) re(s string) *regexp.Regexp {
	if r, ok := rt.reCache[s]; ok {
		return r
	}
	r, err := regexp.Compile(erePosix(s))
	if err != nil {
		panic(throwSig{val: "awk: bad regex: " + s})
	}
	rt.reCache[s] = r
	return r
}

func (rt *awkRT) setRecord(line string) {
	rt.rec = line
	rt.fields = rt.split(line, rt.fs)
	rt.nf = len(rt.fields)
}

func (rt *awkRT) split(s, fs string) []string {
	if s == "" {
		return nil
	}
	switch {
	case fs == " ":
		return strings.Fields(s)
	case len(fs) == 1 && fs != "\\":
		return strings.Split(s, fs)
	case fs == "\t":
		return strings.Split(s, "\t")
	}
	return rt.re(fs).Split(s, -1)
}

func (rt *awkRT) rebuild() {
	rt.rec = strings.Join(rt.fields, rt.ofs)
}

func (rt *awkRT) getVar(name string) aval {
	for i := len(rt.locals) - 1; i >= 0 && i == len(rt.locals)-1; i-- {
		if v, ok := rt.locals[i][name]; ok {
			return v
		}
	}
	switch name {
	case "NR":
		return aNum(float64(rt.nr))
	case "NF":
		return aNum(float64(rt.nf))
	case "FNR":
		return aNum(float64(rt.fnr))
	case "FS":
		return aStr(rt.fs)
	case "OFS":
		return aStr(rt.ofs)
	case "ORS":
		return aStr(rt.ors)
	case "FILENAME":
		return aStr(rt.filename)
	case "RSTART":
		return aNum(rt.rstart)
	case "RLENGTH":
		return aNum(rt.rlength)
	}
	return rt.vars[name]
}

func (rt *awkRT) setVar(name string, v aval) {
	if len(rt.locals) > 0 {
		if _, ok := rt.locals[len(rt.locals)-1][name]; ok {
			rt.locals[len(rt.locals)-1][name] = v
			return
		}
	}
	switch name {
	case "NR":
		rt.nr = int(v.num())
	case "NF":
		n := int(v.num())
		for len(rt.fields) < n {
			rt.fields = append(rt.fields, "")
		}
		rt.fields = rt.fields[:n]
		rt.nf = n
		rt.rebuild()
	case "FS":
		rt.fs = v.str()
	case "OFS":
		rt.ofs = v.str()
	case "ORS":
		rt.ors = v.str()
	default:
		rt.vars[name] = v
	}
}

func (rt *awkRT) arr(name string) map[string]aval {
	if len(rt.localArr) > 0 {
		if a, ok := rt.localArr[len(rt.localArr)-1][name]; ok {
			return a
		}
	}
	a, ok := rt.arrays[name]
	if !ok {
		a = map[string]aval{}
		rt.arrays[name] = a
	}
	return a
}

func (rt *awkRT) key(idx []anode) string {
	parts := make([]string, len(idx))
	for i, n := range idx {
		parts[i] = rt.eval(n).str()
	}
	return strings.Join(parts, "\x1c")
}

func (rt *awkRT) field(i int) aval {
	if i == 0 {
		return aInput(rt.rec)
	}
	if i < 0 || i > len(rt.fields) {
		return aStr("")
	}
	return aInput(rt.fields[i-1])
}

func (rt *awkRT) setField(i int, v aval) {
	if i == 0 {
		rt.setRecord(v.str())
		return
	}
	for len(rt.fields) < i {
		rt.fields = append(rt.fields, "")
	}
	rt.fields[i-1] = v.str()
	rt.nf = len(rt.fields)
	rt.rebuild()
}

func (rt *awkRT) assign(t anode, v aval) {
	switch x := t.(type) {
	case *aVar:
		rt.setVar(x.name, v)
	case *aField:
		rt.setField(int(rt.eval(x.idx).num()), v)
	case *aIndex:
		rt.arr(x.name)[rt.key(x.idx)] = v
	}
}

func (rt *awkRT) compare(a, b aval) int {
	if (a.kind == 1 || a.kind == 2) && (b.kind == 1 || b.kind == 2) {
		switch {
		case a.n < b.n:
			return -1
		case a.n > b.n:
			return 1
		}
		return 0
	}
	return strings.Compare(a.str(), b.str())
}

func (rt *awkRT) matchRe(n anode) *regexp.Regexp {
	if r, ok := n.(*aRegex); ok {
		return r.re
	}
	return rt.re(rt.eval(n).str())
}

func (rt *awkRT) eval(n anode) aval {
	switch x := n.(type) {
	case *aNumLit:
		return aNum(x.v)
	case *aStrLit:
		return aStr(x.v)
	case *aRegex:
		return aBool(x.re.MatchString(rt.rec))
	case *aGroup:
		return rt.eval(x.x)
	case *aVar:
		return rt.getVar(x.name)
	case *aField:
		return rt.field(int(rt.eval(x.idx).num()))
	case *aIndex:
		a := rt.arr(x.name)
		k := rt.key(x.idx)
		v, ok := a[k]
		if !ok {
			a[k] = aStr("")
		}
		return v
	case *aConcat:
		return aStr(rt.eval(x.l).str() + rt.eval(x.r).str())
	case *aUn:
		v := rt.eval(x.x)
		switch x.op {
		case "!":
			return aBool(!v.truthy())
		case "-":
			return aNum(-v.num())
		}
		return aNum(v.num())
	case *aBin:
		switch x.op {
		case "&&":
			return aBool(rt.eval(x.l).truthy() && rt.eval(x.r).truthy())
		case "||":
			return aBool(rt.eval(x.l).truthy() || rt.eval(x.r).truthy())
		}
		l, r := rt.eval(x.l), rt.eval(x.r)
		switch x.op {
		case "+":
			return aNum(l.num() + r.num())
		case "-":
			return aNum(l.num() - r.num())
		case "*":
			return aNum(l.num() * r.num())
		case "/":
			if r.num() == 0 {
				panic(throwSig{val: "awk: division by zero"})
			}
			return aNum(l.num() / r.num())
		case "%":
			if r.num() == 0 {
				panic(throwSig{val: "awk: division by zero in %"})
			}
			return aNum(math.Mod(l.num(), r.num()))
		case "^":
			return aNum(math.Pow(l.num(), r.num()))
		case "<":
			return aBool(rt.compare(l, r) < 0)
		case "<=":
			return aBool(rt.compare(l, r) <= 0)
		case ">":
			return aBool(rt.compare(l, r) > 0)
		case ">=":
			return aBool(rt.compare(l, r) >= 0)
		case "==":
			return aBool(rt.compare(l, r) == 0)
		case "!=":
			return aBool(rt.compare(l, r) != 0)
		}
	case *aMatch:
		return aBool(rt.matchRe(x.re).MatchString(rt.eval(x.l).str()) != x.neg)
	case *aIn:
		_, ok := rt.arr(x.name)[rt.key([]anode{x.key})]
		return aBool(ok)
	case *aTernary:
		if rt.eval(x.c).truthy() {
			return rt.eval(x.a)
		}
		return rt.eval(x.b)
	case *aAssign:
		v := rt.eval(x.val)
		if x.op != "=" {
			cur := rt.eval(x.target)
			a, b := cur.num(), v.num()
			switch x.op {
			case "+=":
				v = aNum(a + b)
			case "-=":
				v = aNum(a - b)
			case "*=":
				v = aNum(a * b)
			case "/=":
				v = aNum(a / b)
			case "%=":
				v = aNum(math.Mod(a, b))
			case "^=":
				v = aNum(math.Pow(a, b))
			}
		}
		rt.assign(x.target, v)
		return v
	case *aIncDec:
		cur := rt.eval(x.target)
		nv := aNum(cur.num() + x.delta)
		rt.assign(x.target, nv)
		if x.post {
			return aNum(cur.num())
		}
		return nv
	case *aCall:
		return rt.call(x)
	}
	return aStr("")
}

func (rt *awkRT) call(x *aCall) aval {
	arg := func(i int) aval {
		if i < len(x.args) {
			return rt.eval(x.args[i])
		}
		return aStr("")
	}
	if f, ok := rt.funcs[x.name]; ok {
		locals := map[string]aval{}
		larr := map[string]map[string]aval{}
		for i, pn := range f.params {
			if i < len(x.args) {
				if v, isVar := x.args[i].(*aVar); isVar {
					if a, ok := rt.arrays[v.name]; ok {
						larr[pn] = a
						continue
					}
				}
				locals[pn] = rt.eval(x.args[i])
			} else {
				locals[pn] = aStr("")
			}
		}
		rt.locals = append(rt.locals, locals)
		rt.localArr = append(rt.localArr, larr)
		rt.retVal = aStr("")
		rt.exec(f.body)
		rt.locals = rt.locals[:len(rt.locals)-1]
		rt.localArr = rt.localArr[:len(rt.localArr)-1]
		v := rt.retVal
		rt.retVal = aStr("")
		return v
	}
	switch x.name {
	case "length":
		if len(x.args) == 0 {
			return aNum(float64(len([]rune(rt.rec))))
		}
		if v, ok := x.args[0].(*aVar); ok {
			if a, isArr := rt.arrays[v.name]; isArr {
				return aNum(float64(len(a)))
			}
		}
		return aNum(float64(len([]rune(arg(0).str()))))
	case "substr":
		r := []rune(arg(0).str())
		start := int(math.Floor(arg(1).num() + 0.5))
		n := len(r)
		if len(x.args) > 2 {
			n = int(math.Floor(arg(2).num() + 0.5))
		}
		end := start + n
		if start < 1 {
			start = 1
		}
		if end > len(r)+1 {
			end = len(r) + 1
		}
		if start >= end {
			return aStr("")
		}
		return aStr(string(r[start-1 : end-1]))
	case "index":
		i := strings.Index(arg(0).str(), arg(1).str())
		if i < 0 {
			return aNum(0)
		}
		return aNum(float64(len([]rune(arg(0).str()[:i])) + 1))
	case "split":
		s := arg(0).str()
		arrName := ""
		if v, ok := x.args[1].(*aVar); ok {
			arrName = v.name
		}
		fs := rt.fs
		if len(x.args) > 2 {
			if r, ok := x.args[2].(*aRegex); ok {
				fs = r.re.String()
			} else {
				fs = arg(2).str()
			}
		}
		parts := rt.split(s, fs)
		a := rt.arr(arrName)
		for k := range a {
			delete(a, k)
		}
		for i, p := range parts {
			a[strconv.Itoa(i+1)] = aInput(p)
		}
		return aNum(float64(len(parts)))
	case "sub", "gsub":
		re := rt.matchRe(x.args[0])
		repl := arg(1).str()
		var target anode = &aField{&aNumLit{0}}
		if len(x.args) > 2 {
			target = x.args[2]
		}
		src := rt.eval(target).str()
		count := 0
		done := false
		out := re.ReplaceAllStringFunc(src, func(m string) string {
			if x.name == "sub" && done {
				return m
			}
			done = true
			count++
			return strings.ReplaceAll(strings.ReplaceAll(repl, "\\&", "\x00"), "&", m)
		})
		out = strings.ReplaceAll(out, "\x00", "&")
		if count > 0 {
			rt.assign(target, aStr(out))
		}
		return aNum(float64(count))
	case "match":
		re := rt.matchRe(x.args[1])
		loc := re.FindStringIndex(arg(0).str())
		if loc == nil {
			rt.rstart, rt.rlength = 0, -1
			return aNum(0)
		}
		rt.rstart, rt.rlength = float64(loc[0]+1), float64(loc[1]-loc[0])
		return aNum(rt.rstart)
	case "sprintf":
		return aStr(rt.sprintf(x.args))
	case "tolower":
		return aStr(strings.ToLower(arg(0).str()))
	case "toupper":
		return aStr(strings.ToUpper(arg(0).str()))
	case "int":
		return aNum(math.Trunc(arg(0).num()))
	case "sqrt":
		return aNum(math.Sqrt(arg(0).num()))
	case "sin":
		return aNum(math.Sin(arg(0).num()))
	case "cos":
		return aNum(math.Cos(arg(0).num()))
	case "atan2":
		return aNum(math.Atan2(arg(0).num(), arg(1).num()))
	case "exp":
		return aNum(math.Exp(arg(0).num()))
	case "log":
		return aNum(math.Log(arg(0).num()))
	case "rand":
		return aNum(float64(randInt()%1000000) / 1000000)
	case "srand":
		return aNum(0)
	case "system":
		return aNum(0)
	case "getline":
		if rt.lineIdx < len(rt.lines) {
			rt.nr++
			rt.setRecord(rt.lines[rt.lineIdx])
			rt.lineIdx++
			return aNum(1)
		}
		return aNum(0)
	}
	panic(throwSig{val: "awk: calling undefined function " + x.name})
}

func (rt *awkRT) sprintf(args []anode) string {
	if len(args) == 0 {
		return ""
	}
	format := rt.eval(args[0]).str()
	var vals []aval
	for _, a := range args[1:] {
		vals = append(vals, rt.eval(a))
	}
	ai := 0
	var sb strings.Builder
	for i := 0; i < len(format); i++ {
		ch := format[i]
		if ch == '\\' && i+1 < len(format) {
			i++
			switch format[i] {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case '\\':
				sb.WriteByte('\\')
			default:
				sb.WriteByte('\\')
				sb.WriteByte(format[i])
			}
			continue
		}
		if ch != '%' {
			sb.WriteByte(ch)
			continue
		}
		j := i + 1
		for j < len(format) && strings.IndexByte("-+ #0123456789.*", format[j]) >= 0 {
			j++
		}
		if j >= len(format) {
			sb.WriteByte('%')
			continue
		}
		spec := format[i : j+1]
		verb := format[j]
		i = j
		if verb == '%' {
			sb.WriteByte('%')
			continue
		}
		if strings.Contains(spec, "*") {
			if ai < len(vals) {
				spec = strings.Replace(spec, "*", strconv.Itoa(int(vals[ai].num())), 1)
				ai++
			}
		}
		var v aval
		if ai < len(vals) {
			v = vals[ai]
			ai++
		}
		switch verb {
		case 'd', 'i':
			sb.WriteString(fmt.Sprintf(spec[:len(spec)-1]+"d", int64(v.num())))
		case 'o', 'x', 'X':
			sb.WriteString(fmt.Sprintf(spec, int64(v.num())))
		case 'u':
			sb.WriteString(fmt.Sprintf(spec[:len(spec)-1]+"d", uint64(v.num())))
		case 'e', 'E', 'f', 'F', 'g', 'G':
			sb.WriteString(fmt.Sprintf(spec, v.num()))
		case 'c':
			if v.kind == 1 {
				sb.WriteString(string(rune(int(v.n))))
			} else if r := []rune(v.s); len(r) > 0 {
				sb.WriteString(string(r[0]))
			}
		case 's':
			sb.WriteString(fmt.Sprintf(spec, v.str()))
		default:
			sb.WriteString(spec)
		}
	}
	return sb.String()
}

func (rt *awkRT) out(redir string, target anode) func(s string) {
	if redir == "" {
		return nil
	}
	name := rt.eval(target).str()
	return func(s string) {
		if name == "/dev/stderr" {
			fmt.Fprint(rt.c.Err, s)
			return
		}
		if name == "/dev/stdout" || name == "-" {
			fmt.Fprint(rt.c.Writer(), s)
			return
		}
		f, ok := rt.files[name]
		if !ok {
			flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			if redir == ">>" {
				flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
			}
			var err error
			f, err = os.OpenFile(name, flag, 0o644)
			if err != nil {
				return
			}
			rt.files[name] = f
		}
		f.WriteString(s)
	}
}

func (rt *awkRT) exec(n anode) awkCtrl {
	switch x := n.(type) {
	case nil:
	case *aBlock:
		for _, s := range x.stmts {
			if c := rt.exec(s); c != acNone {
				return c
			}
		}
	case *aExprStmt:
		rt.eval(x.e)
	case *aPrint:
		var text string
		if x.printf {
			text = rt.sprintf(x.args)
		} else {
			if len(x.args) == 0 {
				text = rt.rec
			} else {
				parts := make([]string, len(x.args))
				for i, a := range x.args {
					parts[i] = rt.eval(a).str()
				}
				text = strings.Join(parts, rt.ofs)
			}
			text += rt.ors
		}
		if w := rt.out(x.redir, x.target); w != nil {
			w(text)
		} else if x.printf || rt.ors != "\n" {
			fmt.Fprint(rt.c.Writer(), text)
		} else {
			rt.c.Emit(strings.TrimSuffix(text, "\n"))
		}
	case *aIf:
		if rt.eval(x.cond).truthy() {
			return rt.exec(x.then)
		} else if x.els != nil {
			return rt.exec(x.els)
		}
	case *aWhile:
		first := x.do
		for first || rt.eval(x.cond).truthy() {
			first = false
			rt.c.Sh.checkInterrupt()
			c := rt.exec(x.body)
			if c == acBreak {
				break
			}
			if c == acNext || c == acExit || c == acReturn {
				return c
			}
			if x.do && !rt.eval(x.cond).truthy() {
				break
			}
		}
	case *aFor:
		if x.init != nil {
			rt.exec(x.init)
		}
		for x.cond == nil || rt.eval(x.cond).truthy() {
			rt.c.Sh.checkInterrupt()
			c := rt.exec(x.body)
			if c == acBreak {
				break
			}
			if c == acNext || c == acExit || c == acReturn {
				return c
			}
			if x.step != nil {
				rt.exec(x.step)
			}
		}
	case *aForIn:
		keys := make([]string, 0)
		for k := range rt.arr(x.arr) {
			keys = append(keys, k)
		}
		sortAwkKeys(keys)
		for _, k := range keys {
			rt.setVar(x.v, aInput(k))
			c := rt.exec(x.body)
			if c == acBreak {
				break
			}
			if c == acNext || c == acExit || c == acReturn {
				return c
			}
		}
	case *aNext:
		return acNext
	case *aBreak:
		return acBreak
	case *aCont:
		return acCont
	case *aExit:
		if x.code != nil {
			rt.exitCode = int(rt.eval(x.code).num())
		}
		return acExit
	case *aReturn:
		if x.v != nil {
			rt.retVal = rt.eval(x.v)
		}
		return acReturn
	case *aDelete:
		if x.idx == nil {
			a := rt.arr(x.name)
			for k := range a {
				delete(a, k)
			}
		} else {
			delete(rt.arr(x.name), rt.key(x.idx))
		}
	}
	return acNone
}

func sortAwkKeys(keys []string) {
	less := func(a, b string) bool {
		fa, ea := strconv.ParseFloat(a, 64)
		fb, eb := strconv.ParseFloat(b, 64)
		if ea == nil && eb == nil {
			return fa < fb
		}
		return a < b
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && less(keys[j], keys[j-1]); j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
}

func biAwk(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-F,--field-separator= -v,--assign= -f,--file= -e -W= -b -n", false)
	if !ok {
		return 2
	}
	args := o.Args
	var src string
	if o.HasVal("f") {
		var sb strings.Builder
		for _, f := range o.V["f"] {
			data, err := os.ReadFile(f)
			if err != nil {
				return c.Errorf("can't open file %s: %s", f, errText(err))
			}
			sb.Write(data)
			sb.WriteString("\n")
		}
		src = sb.String()
	} else {
		if len(args) == 0 {
			return c.Errorf("usage: awk [-F fs][-v var=value] 'prog' [file ...]")
		}
		src, args = args[0], args[1:]
	}
	items, funcs, err := parseAwk(src)
	if err != nil {
		return c.Errorf("%v", err)
	}
	rt := &awkRT{c: c, vars: map[string]aval{}, arrays: map[string]map[string]aval{}, fs: " ", ofs: " ", ors: "\n",
		funcs: funcs, reCache: map[string]*regexp.Regexp{}, files: map[string]*os.File{}}
	defer func() {
		for _, f := range rt.files {
			f.Close()
		}
	}()
	if o.HasVal("F") {
		fs := o.Val("F", " ")
		if fs == "t" {
			fs = "\t"
		}
		fs, _ = unescape(fs)
		rt.fs = fs
	}
	for _, v := range o.V["v"] {
		if k, val, ok := strings.Cut(v, "="); ok {
			val, _ = unescape(val)
			rt.vars[k] = aInput(val)
		}
	}
	// variable assignments among operands (var=value)
	var files []string
	for _, f := range args {
		if k, val, ok := strings.Cut(f, "="); ok && k != "" && isIdentStart(k[0]) && !strings.ContainsAny(k, "/\\.") {
			rt.vars[k] = aInput(val)
			continue
		}
		files = append(files, f)
	}
	status := 0
	func() {
		defer func() {
			if r := recover(); r != nil {
				if t, ok := r.(throwSig); ok {
					status = c.Errorf("%s", ToStr(t.val))
					return
				}
				panic(r)
			}
		}()
		exited := false
		for _, it := range items {
			if it.begin && !exited {
				if rt.exec(it.action) == acExit {
					exited = true
				}
			}
		}
		hasMain := false
		hasEnd := false
		for _, it := range items {
			if !it.begin && !it.end {
				hasMain = true
			}
			if it.end {
				hasEnd = true
			}
		}
		if !exited && (hasMain || hasEnd) {
			ins, st := c.Inputs(files)
			status = st
		files:
			for _, in := range ins {
				rt.filename = in.Name
				if in.Name == "-" {
					rt.filename = ""
				}
				rt.lines, rt.lineIdx, rt.fnr = in.Lines, 0, 0
				for rt.lineIdx < len(rt.lines) {
					c.Sh.checkInterrupt()
					line := rt.lines[rt.lineIdx]
					rt.lineIdx++
					rt.nr++
					rt.fnr++
					rt.setRecord(line)
				items:
					for _, it := range items {
						if it.begin || it.end {
							continue
						}
						matched := true
						switch {
						case it.pattern2 != nil:
							if !it.inRange {
								if rt.eval(it.pattern).truthy() {
									it.inRange = true
									if rt.eval(it.pattern2).truthy() {
										it.inRange = false
									}
								} else {
									matched = false
								}
							} else if rt.eval(it.pattern2).truthy() {
								it.inRange = false
							}
						case it.pattern != nil:
							matched = rt.eval(it.pattern).truthy()
						}
						if !matched {
							continue
						}
						if it.action == nil {
							c.Emit(rt.rec)
							continue
						}
						switch rt.exec(it.action) {
						case acNext:
							break items
						case acExit:
							exited = true
							break files
						}
					}
				}
			}
		}
		for _, it := range items {
			if it.end {
				if rt.exec(it.action) == acExit {
					break
				}
			}
		}
	}()
	if status == 0 {
		return rt.exitCode
	}
	return status
}
