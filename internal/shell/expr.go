package shell

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case int64:
		return "int"
	case float64:
		return "double"
	case bool:
		return "bool"
	case []any:
		return "array"
	case *Record:
		return "object"
	case *Block:
		return "scriptblock"
	case time.Time:
		return "datetime"
	}
	return fmt.Sprintf("%T", v)
}

func throwf(format string, a ...any) { panic(throwSig{val: fmt.Sprintf(format, a...)}) }

func (sh *Shell) eval(e Expr, fr *Frame) any {
	switch n := e.(type) {
	case nil:
		return nil
	case *LitExpr:
		return n.V
	case *InterpExpr:
		var sb strings.Builder
		for _, p := range n.Parts {
			if p.E != nil {
				sb.WriteString(ToStr(sh.eval(p.E, fr)))
			} else {
				sb.WriteString(p.Lit)
			}
		}
		return sb.String()
	case *VarExpr:
		return sh.lookupVar(n.Name, fr)
	case *SubExpr:
		cs := &collectSink{}
		sub := &Frame{sc: fr.sc, out: cs}
		for _, s := range n.Stmts {
			if c := sh.execStmt(s, sub); c != ctlNone {
				break
			}
		}
		cs.Close()
		if n.Array {
			if cs.vals == nil {
				return []any{}
			}
			return cs.vals
		}
		switch len(cs.vals) {
		case 0:
			return nil
		case 1:
			return cs.vals[0]
		}
		return cs.vals
	case *ArrayExpr:
		out := []any{}
		for _, el := range n.Elems {
			if w, ok := el.(*WordExpr); ok {
				out = append(out, sh.evalWord(w.W, fr)...)
				continue
			}
			out = append(out, sh.eval(el, fr))
		}
		return out
	case *HashExpr:
		r := NewRecord()
		for i := range n.Keys {
			r.Set(ToStr(sh.eval(n.Keys[i], fr)), sh.eval(n.Vals[i], fr))
		}
		return r
	case *BlockExpr:
		cp := *n.B
		cp.Scope = fr.sc
		return &cp
	case *ArithExpr:
		prev := sh.arith
		sh.arith = true
		v := sh.eval(n.E, fr)
		sh.arith = prev
		if f, ok := v.(float64); ok {
			return int64(f)
		}
		if num, ok := ToNum(v); ok {
			if f, isF := num.(float64); isF {
				return int64(f)
			}
			return num
		}
		return v
	case *WordExpr:
		vals := sh.evalWord(n.W, fr)
		switch len(vals) {
		case 0:
			return nil
		case 1:
			return vals[0]
		}
		return vals
	case *BinExpr:
		return sh.evalBin(n, fr)
	case *UnExpr:
		x := sh.eval(n.X, fr)
		switch n.Op {
		case "not":
			return !ToBool(x)
		case "neg":
			num, ok := ToNum(x)
			if !ok {
				throwf("cannot negate %s", typeName(x))
			}
			if i, isI := num.(int64); isI {
				return -i
			}
			return -num.(float64)
		}
		return x
	case *PropExpr:
		obj := sh.eval(n.X, fr)
		v, ok := sh.getProp(obj, n.Name)
		if !ok && n.Fallback {
			return ToStr(obj) + "." + n.Name
		}
		return v
	case *IndexExpr:
		return sh.index(sh.eval(n.X, fr), sh.eval(n.I, fr))
	case *CallExpr:
		pe := n.X.(*PropExpr)
		obj := sh.eval(pe.X, fr)
		args := make([]any, len(n.Args))
		for i, a := range n.Args {
			args[i] = sh.eval(a, fr)
		}
		return sh.callMethod(obj, pe.Name, args, fr)
	case *CastExpr:
		return sh.cast(n.Type, sh.eval(n.X, fr))
	}
	panic(fmt.Sprintf("badcrab: cannot evaluate %T", e))
}

// ---- words

func (sh *Shell) evalWord(w *Word, fr *Frame) []any {
	if len(w.Parts) == 1 && w.Parts[0].E != nil && !w.Parts[0].Quoted {
		v := sh.eval(w.Parts[0].E, fr)
		switch x := v.(type) {
		case nil:
			return nil
		case []any:
			return x
		}
		return []any{v}
	}
	var sb strings.Builder
	glob := false
	quotedAny := false
	for _, p := range w.Parts {
		switch {
		case p.Tilde:
			sb.WriteString(os.Getenv("HOME"))
		case p.E != nil:
			sb.WriteString(ToStr(sh.eval(p.E, fr)))
			quotedAny = quotedAny || p.Quoted
		default:
			if p.Glob && !p.Quoted {
				glob = true
			}
			sb.WriteString(p.Lit)
		}
	}
	s := sb.String()
	if glob {
		if m := globExpand(s); len(m) > 0 {
			out := make([]any, len(m))
			for i, x := range m {
				out[i] = x
			}
			return out
		}
	}
	_ = quotedAny
	return []any{s}
}

func hasGlobMeta(s string) bool { return strings.ContainsAny(s, "*?[") }

func globExpand(pat string) []string {
	if !hasGlobMeta(pat) {
		return nil
	}
	matches, err := filepath.Glob(pat)
	if err != nil || len(matches) == 0 {
		return nil
	}
	// hide dotfiles unless the pattern's final segment asks for them
	base := filepath.Base(pat)
	var out []string
	for _, m := range matches {
		b := filepath.Base(m)
		if strings.HasPrefix(b, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// ---- operators

func (sh *Shell) evalBin(n *BinExpr, fr *Frame) any {
	switch n.Op {
	case "and":
		return ToBool(sh.eval(n.L, fr)) && ToBool(sh.eval(n.R, fr))
	case "or":
		return ToBool(sh.eval(n.L, fr)) || ToBool(sh.eval(n.R, fr))
	}
	return sh.binop(n.Op, sh.eval(n.L, fr), sh.eval(n.R, fr))
}

func (sh *Shell) binop(op string, l, r any) any {
	if sh.arith {
		if ls, ok := l.(string); ok {
			if n, ok := ToNum(ls); ok {
				l = n
			}
		}
		if rs, ok := r.(string); ok {
			if n, ok := ToNum(rs); ok {
				r = n
			}
		}
	}
	cs := false
	if len(op) > 2 && op[0] == 'c' && cmpOps[op[1:]] {
		cs = true
		op = op[1:]
	}
	switch op {
	case "xor":
		return ToBool(l) != ToBool(r)
	case "+":
		if _, ok := l.(string); ok {
			return ToStr(l) + ToStr(r)
		}
		if la, ok := l.([]any); ok {
			return append(append([]any{}, la...), ToList(r)...)
		}
		if l == nil {
			return r
		}
		return arith('+', l, r)
	case "-", "*", "/", "%":
		if op == "*" {
			if s, ok := l.(string); ok {
				return strings.Repeat(s, int(ToInt(r)))
			}
			if la, ok := l.([]any); ok {
				var out []any
				for i := int64(0); i < ToInt(r); i++ {
					out = append(out, la...)
				}
				return out
			}
		}
		return arith(op[0], l, r)
	case "..":
		a, b := ToInt(l), ToInt(r)
		var out []any
		if a <= b {
			for i := a; i <= b; i++ {
				out = append(out, i)
			}
		} else {
			for i := a; i >= b; i-- {
				out = append(out, i)
			}
		}
		return out
	case "eq", "ne", "gt", "ge", "lt", "le":
		if la, ok := l.([]any); ok {
			out := []any{}
			for _, x := range la {
				if cmpTest(op, x, r, cs) {
					out = append(out, x)
				}
			}
			return out
		}
		return cmpTest(op, l, r, cs)
	case "like", "notlike":
		res := false
		if la, ok := l.([]any); ok {
			out := []any{}
			for _, x := range la {
				if wildcardMatch(ToStr(r), ToStr(x), cs) == (op == "like") {
					out = append(out, x)
				}
			}
			return out
		}
		res = wildcardMatch(ToStr(r), ToStr(l), cs)
		return res == (op == "like")
	case "match", "notmatch":
		pat := ToStr(r)
		if !cs {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			throwf("invalid regex: %v", err)
		}
		if la, ok := l.([]any); ok {
			out := []any{}
			for _, x := range la {
				if re.MatchString(ToStr(x)) == (op == "match") {
					out = append(out, x)
				}
			}
			return out
		}
		s := ToStr(l)
		m := re.FindStringSubmatch(s)
		if op == "match" && m != nil {
			mr := NewRecord()
			for i, g := range m {
				mr.Set(strconv.Itoa(i), g)
			}
			for i, name := range re.SubexpNames() {
				if name != "" {
					mr.Set(name, m[i])
				}
			}
			sh.Global.SetLocal("matches", mr)
		}
		return (m != nil) == (op == "match")
	case "contains", "notcontains", "in", "notin":
		list, item := l, r
		if op == "in" || op == "notin" {
			list, item = r, l
		}
		found := false
		for _, x := range ToList(list) {
			if cmpTest("eq", x, item, cs) {
				found = true
				break
			}
		}
		return found == (op == "contains" || op == "in")
	case "replace":
		args := ToList(r)
		pat := ToStr(args[0])
		rep := ""
		if len(args) > 1 {
			rep = ToStr(args[1])
		}
		if !cs {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			throwf("invalid regex: %v", err)
		}
		rep = regexp.MustCompile(`\$(\d+)`).ReplaceAllString(rep, "${$1}")
		if la, ok := l.([]any); ok {
			out := make([]any, len(la))
			for i, x := range la {
				out[i] = re.ReplaceAllString(ToStr(x), rep)
			}
			return out
		}
		return re.ReplaceAllString(ToStr(l), rep)
	case "split":
		pat := ToStr(ToList(r)[0])
		re, err := regexp.Compile(pat)
		if err != nil {
			throwf("invalid regex: %v", err)
		}
		var out []any
		for _, x := range ToList(l) {
			for _, part := range re.Split(ToStr(x), -1) {
				out = append(out, part)
			}
		}
		return out
	case "join":
		parts := make([]string, 0)
		for _, x := range ToList(l) {
			parts = append(parts, ToStr(x))
		}
		return strings.Join(parts, ToStr(r))
	case "is", "isnot":
		t := strings.ToLower(ToStr(r))
		res := typeMatches(l, t)
		return res == (op == "is")
	case "f":
		return formatString(ToStr(l), ToList(r))
	}
	throwf("unknown operator -%s", op)
	return nil
}

func typeMatches(v any, t string) bool {
	switch strings.TrimSpace(t) {
	case "int", "int32", "int64", "long":
		_, ok := v.(int64)
		return ok
	case "double", "float", "single", "decimal":
		_, ok := v.(float64)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "bool", "boolean":
		_, ok := v.(bool)
		return ok
	case "array", "object[]":
		_, ok := v.([]any)
		return ok
	case "hashtable", "pscustomobject":
		_, ok := v.(*Record)
		return ok
	case "scriptblock":
		_, ok := v.(*Block)
		return ok
	case "datetime":
		_, ok := v.(time.Time)
		return ok
	}
	return false
}

func cmpTest(op string, a, b any, cs bool) bool {
	var c int
	if cs {
		if sa, ok := a.(string); ok {
			c = strings.Compare(sa, ToStr(b))
		} else {
			c = Compare(a, b)
		}
	} else {
		c = Compare(a, b)
	}
	switch op {
	case "eq":
		return c == 0
	case "ne":
		return c != 0
	case "gt":
		return c > 0
	case "ge":
		return c >= 0
	case "lt":
		return c < 0
	case "le":
		return c <= 0
	}
	return false
}

func arith(op byte, l, r any) any {
	ln, ok1 := ToNum(l)
	rn, ok2 := ToNum(r)
	if !ok1 || !ok2 {
		throwf("cannot apply '%c' to %s and %s", op, typeName(l), typeName(r))
	}
	li, lInt := ln.(int64)
	ri, rInt := rn.(int64)
	if lInt && rInt {
		switch op {
		case '+':
			return li + ri
		case '-':
			return li - ri
		case '*':
			return li * ri
		case '/':
			if ri == 0 {
				throwf("division by zero")
			}
			if li%ri == 0 {
				return li / ri
			}
			return float64(li) / float64(ri)
		case '%':
			if ri == 0 {
				throwf("division by zero")
			}
			return li % ri
		}
	}
	lf, rf := toFloat(ln), toFloat(rn)
	switch op {
	case '+':
		return lf + rf
	case '-':
		return lf - rf
	case '*':
		return lf * rf
	case '/':
		if rf == 0 {
			throwf("division by zero")
		}
		return lf / rf
	case '%':
		return math.Mod(lf, rf)
	}
	return nil
}

// wildcardMatch implements PowerShell/shell wildcards: * ? [set].
func wildcardMatch(pattern, s string, caseSensitive bool) bool {
	if !caseSensitive {
		pattern, s = strings.ToLower(pattern), strings.ToLower(s)
	}
	ok, err := wildMatch(pattern, s)
	return err == nil && ok
}

func wildMatch(pat, s string) (bool, error) {
	var sb strings.Builder
	sb.WriteString("^")
	pr := []rune(pat)
	for i := 0; i < len(pr); i++ {
		switch c := pr[i]; c {
		case '*':
			sb.WriteString(".*")
		case '?':
			sb.WriteString(".")
		case '[':
			j := i + 1
			for j < len(pr) && pr[j] != ']' {
				j++
			}
			if j >= len(pr) {
				sb.WriteString(`\[`)
			} else {
				set := string(pr[i+1 : j])
				if strings.HasPrefix(set, "!") {
					set = "^" + set[1:]
				}
				sb.WriteString("[" + set + "]")
				i = j
			}
		default:
			sb.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	sb.WriteString("$")
	re, err := regexp.Compile("(?s)" + sb.String())
	if err != nil {
		return false, err
	}
	return re.MatchString(s), nil
}

func formatString(f string, args []any) string {
	re := regexp.MustCompile(`\{(\d+)(?:,(-?\d+))?(?::([^}]*))?\}`)
	return re.ReplaceAllStringFunc(f, func(m string) string {
		g := re.FindStringSubmatch(m)
		i, _ := strconv.Atoi(g[1])
		if i >= len(args) {
			return m
		}
		v := args[i]
		s := ToStr(v)
		if g[3] != "" {
			spec := g[3]
			switch {
			case spec[0] == 'N' || spec[0] == 'n':
				d, _ := strconv.Atoi(spec[1:])
				pw := math.Pow(10, float64(d))
				s = strconv.FormatFloat(math.Round(toFloat2(v)*pw)/pw, 'f', d, 64)
			case spec[0] == 'X' || spec[0] == 'x':
				s = fmt.Sprintf("%"+string(spec[0]), ToInt(v))
			case spec[0] == 'D' || spec[0] == 'd':
				w, _ := strconv.Atoi(spec[1:])
				s = fmt.Sprintf("%0*d", w, ToInt(v))
			case spec[0] == 'P' || spec[0] == 'p':
				s = strconv.FormatFloat(toFloat2(v)*100, 'f', 0, 64) + " %"
			default:
				if t, ok := v.(time.Time); ok {
					s = t.Format(dotnetTimeLayout(spec))
				}
			}
		}
		if g[2] != "" {
			w, _ := strconv.Atoi(g[2])
			if w < 0 {
				s = fmt.Sprintf("%-*s", -w, s)
			} else {
				s = fmt.Sprintf("%*s", w, s)
			}
		}
		return s
	})
}

func toFloat2(v any) float64 {
	n, _ := ToNum(v)
	return toFloat(n)
}

func dotnetTimeLayout(spec string) string {
	r := strings.NewReplacer("yyyy", "2006", "yy", "06", "MMMM", "January", "MMM", "Jan", "MM", "01",
		"dddd", "Monday", "ddd", "Mon", "dd", "02", "HH", "15", "hh", "03", "mm", "04", "ss", "05", "tt", "PM")
	return r.Replace(spec)
}

// ---- properties, indexing, methods

func (sh *Shell) getProp(obj any, name string) (any, bool) {
	lname := strings.ToLower(name)
	switch o := obj.(type) {
	case *Record:
		if v, ok := o.Get(name); ok {
			return v, true
		}
		if lname == "count" || lname == "length" {
			return int64(len(o.Keys)), true
		}
		if lname == "keys" {
			ks := make([]any, len(o.Keys))
			for i, k := range o.Keys {
				ks[i] = k
			}
			return ks, true
		}
		if lname == "values" {
			vs := make([]any, len(o.Keys))
			for i, k := range o.Keys {
				vs[i] = o.Vals[k]
			}
			return vs, true
		}
		return nil, false
	case []any:
		if lname == "count" || lname == "length" {
			return int64(len(o)), true
		}
		out := []any{}
		for _, e := range o {
			if v, ok := sh.getProp(e, name); ok {
				out = append(out, v)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	case string:
		if lname == "length" || lname == "count" {
			return int64(len([]rune(o))), true
		}
	case time.Time:
		switch lname {
		case "year":
			return int64(o.Year()), true
		case "month":
			return int64(o.Month()), true
		case "day":
			return int64(o.Day()), true
		case "hour":
			return int64(o.Hour()), true
		case "minute":
			return int64(o.Minute()), true
		case "second":
			return int64(o.Second()), true
		case "dayofweek":
			return o.Weekday().String(), true
		case "ticks":
			return o.UnixNano() / 100, true
		}
	case int64, float64, bool:
		if lname == "count" || lname == "length" {
			return int64(1), true
		}
	case nil:
		if lname == "count" || lname == "length" {
			return int64(0), true
		}
	}
	return nil, false
}

func (sh *Shell) index(obj, idx any) any {
	switch o := obj.(type) {
	case []any:
		if il, ok := idx.([]any); ok {
			out := make([]any, 0, len(il))
			for _, i := range il {
				out = append(out, sh.index(o, i))
			}
			return out
		}
		i := int(ToInt(idx))
		if i < 0 {
			i += len(o)
		}
		if i < 0 || i >= len(o) {
			return nil
		}
		return o[i]
	case string:
		rs := []rune(o)
		i := int(ToInt(idx))
		if i < 0 {
			i += len(rs)
		}
		if i < 0 || i >= len(rs) {
			return nil
		}
		return string(rs[i])
	case *Record:
		v, _ := o.Get(ToStr(idx))
		return v
	}
	return nil
}

func (sh *Shell) callMethod(obj any, name string, args []any, fr *Frame) any {
	lname := strings.ToLower(name)
	arg := func(i int) any {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	switch o := obj.(type) {
	case string:
		switch lname {
		case "toupper":
			return strings.ToUpper(o)
		case "tolower":
			return strings.ToLower(o)
		case "trim":
			if len(args) > 0 {
				return strings.Trim(o, ToStr(arg(0)))
			}
			return strings.TrimSpace(o)
		case "trimstart":
			if len(args) > 0 {
				return strings.TrimLeft(o, ToStr(arg(0)))
			}
			return strings.TrimLeftFunc(o, unicode.IsSpace)
		case "trimend":
			if len(args) > 0 {
				return strings.TrimRight(o, ToStr(arg(0)))
			}
			return strings.TrimRightFunc(o, unicode.IsSpace)
		case "contains":
			return strings.Contains(o, ToStr(arg(0)))
		case "startswith":
			return strings.HasPrefix(o, ToStr(arg(0)))
		case "endswith":
			return strings.HasSuffix(o, ToStr(arg(0)))
		case "replace":
			return strings.ReplaceAll(o, ToStr(arg(0)), ToStr(arg(1)))
		case "split":
			sep := ToStr(arg(0))
			var out []any
			for _, p := range strings.Split(o, sep) {
				out = append(out, p)
			}
			return out
		case "substring":
			rs := []rune(o)
			start := int(ToInt(arg(0)))
			if start < 0 || start > len(rs) {
				throwf("Substring: index out of range")
			}
			end := len(rs)
			if len(args) > 1 {
				end = start + int(ToInt(arg(1)))
				if end > len(rs) {
					throwf("Substring: length out of range")
				}
			}
			return string(rs[start:end])
		case "indexof":
			return int64(strings.Index(o, ToStr(arg(0))))
		case "lastindexof":
			return int64(strings.LastIndex(o, ToStr(arg(0))))
		case "padleft":
			return fmt.Sprintf("%*s", int(ToInt(arg(0))), o)
		case "padright":
			return fmt.Sprintf("%-*s", int(ToInt(arg(0))), o)
		case "tostring":
			return o
		case "tochararray":
			var out []any
			for _, r := range o {
				out = append(out, string(r))
			}
			return out
		case "equals":
			return o == ToStr(arg(0))
		case "insert":
			i := int(ToInt(arg(0)))
			return o[:i] + ToStr(arg(1)) + o[i:]
		case "remove":
			i := int(ToInt(arg(0)))
			if len(args) > 1 {
				return o[:i] + o[i+int(ToInt(arg(1))):]
			}
			return o[:i]
		}
	case []any:
		switch lname {
		case "contains":
			for _, x := range o {
				if Equal(x, arg(0)) {
					return true
				}
			}
			return false
		case "indexof":
			for i, x := range o {
				if Equal(x, arg(0)) {
					return int64(i)
				}
			}
			return int64(-1)
		case "join":
			parts := make([]string, len(o))
			for i, x := range o {
				parts[i] = ToStr(x)
			}
			return strings.Join(parts, ToStr(arg(0)))
		case "reverse":
			out := make([]any, len(o))
			for i, x := range o {
				out[len(o)-1-i] = x
			}
			return out
		case "tostring":
			return ToStr(o)
		case "foreach":
			if b, ok := arg(0).(*Block); ok {
				var out []any
				for _, x := range o {
					out = append(out, sh.callBlock(b, fr, x)...)
				}
				return out
			}
		case "where":
			if b, ok := arg(0).(*Block); ok {
				out := []any{}
				for _, x := range o {
					if ToBool(lastOf(sh.callBlock(b, fr, x))) {
						out = append(out, x)
					}
				}
				return out
			}
		}
	case *Record:
		switch lname {
		case "containskey", "haskey":
			_, ok := o.Get(ToStr(arg(0)))
			return ok
		case "remove":
			o.Delete(ToStr(arg(0)))
			return nil
		case "add":
			o.Set(ToStr(arg(0)), arg(1))
			return nil
		case "tostring":
			return ToStr(o)
		}
	case time.Time:
		switch lname {
		case "tostring":
			if len(args) > 0 {
				return o.Format(dotnetTimeLayout(ToStr(arg(0))))
			}
			return ToStr(o)
		case "adddays":
			return o.AddDate(0, 0, int(ToInt(arg(0))))
		case "addhours":
			return o.Add(time.Duration(toFloat2(arg(0)) * float64(time.Hour)))
		case "addminutes":
			return o.Add(time.Duration(toFloat2(arg(0)) * float64(time.Minute)))
		case "addseconds":
			return o.Add(time.Duration(toFloat2(arg(0)) * float64(time.Second)))
		}
	case *Block:
		if lname == "invoke" {
			return lastOrAll(sh.callBlock(o, fr, nil, args...))
		}
	}
	if lname == "tostring" {
		return ToStr(obj)
	}
	if lname == "gettype" {
		return typeName(obj)
	}
	throwf("method '%s' not found on %s", name, typeName(obj))
	return nil
}

func lastOrAll(v []any) any {
	switch len(v) {
	case 0:
		return nil
	case 1:
		return v[0]
	}
	return v
}

func (sh *Shell) cast(t string, v any) any {
	switch t {
	case "int", "int32", "int64", "long", "byte", "uint32", "uint64":
		if s, ok := v.(string); ok {
			if n, ok := ToNum(s); ok {
				return int64(toFloat(n))
			}
			throwf("cannot convert '%s' to int", s)
		}
		if f, ok := v.(float64); ok {
			return int64(math.Round(f))
		}
		return ToInt(v)
	case "double", "float", "single", "decimal":
		n, ok := ToNum(v)
		if !ok {
			throwf("cannot convert '%s' to double", ToStr(v))
		}
		return toFloat(n)
	case "string":
		return ToStr(v)
	case "bool", "boolean":
		if s, ok := v.(string); ok {
			switch strings.ToLower(s) {
			case "false", "0", "no", "":
				return false
			}
			return true
		}
		return ToBool(v)
	case "char":
		return string(rune(ToInt(v)))
	case "array", "object[]", "string[]", "int[]":
		return append([]any{}, ToList(v)...)
	case "datetime":
		s := ToStr(v)
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02", "01/02/2006", "15:04"} {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t
			}
		}
		throwf("cannot convert '%s' to datetime", s)
	case "regex":
		return ToStr(v)
	case "hashtable", "pscustomobject", "ordered":
		return v
	}
	throwf("unknown type [%s]", t)
	return nil
}
