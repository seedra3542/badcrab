package shell

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const Version = "0.1.0"

// ---- scopes

type Scope struct {
	vars   map[string]any
	parent *Scope
}

func NewScope(parent *Scope) *Scope { return &Scope{vars: map[string]any{}, parent: parent} }

func (s *Scope) Lookup(name string) (any, bool) {
	key := strings.ToLower(name)
	for sc := s; sc != nil; sc = sc.parent {
		if v, ok := sc.vars[key]; ok {
			return v, true
		}
	}
	return nil, false
}

// Set updates the nearest existing variable, or creates it in this scope.
func (s *Scope) Set(name string, v any) {
	key := strings.ToLower(name)
	for sc := s; sc != nil; sc = sc.parent {
		if _, ok := sc.vars[key]; ok {
			sc.vars[key] = v
			return
		}
	}
	s.vars[key] = v
}

func (s *Scope) SetLocal(name string, v any) { s.vars[strings.ToLower(name)] = v }

func (s *Scope) Unset(name string) {
	key := strings.ToLower(name)
	for sc := s; sc != nil; sc = sc.parent {
		if _, ok := sc.vars[key]; ok {
			delete(sc.vars, key)
			return
		}
	}
}

// ---- control flow

type ctl int

const (
	ctlNone ctl = iota
	ctlBreak
	ctlContinue
	ctlReturn
)

type throwSig struct{ val any }
type exitSig struct{ code int }
type interruptSig struct{}

// Frame is the dynamic context a statement runs in.
type Frame struct {
	sc  *Scope
	out Sink
}

// ---- shell

type Job struct {
	ID     int
	Cmd    string
	Done   bool
	Status int
	wait   chan struct{}
}

type Shell struct {
	Global   *Scope
	Funcs    map[string]*Block
	Aliases  map[string]string
	History  []string
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Color    bool
	Interact bool
	ScriptNm string

	timedOut atomic.Bool
	arith    bool
	exited   bool
	status   int
	retVal   any
	intr     int32
	mu       sync.Mutex
	jobs     []*Job
	prevDir  string
	widthFn  func() int
	startAt  time.Time
	depth    int
}

func New() *Shell {
	sh := &Shell{
		Global:  NewScope(nil),
		Funcs:   map[string]*Block{},
		Aliases: map[string]string{},
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		startAt: time.Now(),
	}
	wd, _ := os.Getwd()
	sh.prevDir = wd
	if os.Getenv("HOME") == "" {
		if h, err := os.UserHomeDir(); err == nil {
			os.Setenv("HOME", h)
		}
	}
	sh.Global.SetLocal("PSVersion", Version)
	sh.Global.SetLocal("BADCRAB_VERSION", Version)
	sh.defaultAliases()
	return sh
}

func (sh *Shell) Status() int           { return sh.status }
func (sh *Shell) SetWidth(f func() int) { sh.widthFn = f }
func (sh *Shell) Interrupt()            { atomic.StoreInt32(&sh.intr, 1) }
func (sh *Shell) ClearInterrupt()       { atomic.StoreInt32(&sh.intr, 0) }
func (sh *Shell) Interrupted() bool     { return atomic.LoadInt32(&sh.intr) != 0 }
func (sh *Shell) checkInterrupt() {
	if sh.Interrupted() {
		panic(interruptSig{})
	}
}

func (sh *Shell) width() int {
	if sh.widthFn != nil {
		if w := sh.widthFn(); w > 0 {
			return w
		}
	}
	return 80
}

func (sh *Shell) defaultAliases() {
	for k, v := range map[string]string{
		"ll": "ls -l", "la": "ls -a", "l": "ls -CF",
		"..": "cd ..", "...": "cd ../..",
		"cls": "clear", "md": "mkdir", "rd": "rmdir",
	} {
		sh.Aliases[k] = v
	}
}

// NewSink returns a terminal sink writing to the shell's stdout.
func (sh *Shell) NewTermSink() *writerSink {
	return &writerSink{w: sh.Stdout, width: sh.width, color: sh.Color}
}

// ---- running source

// Eval parses and runs source text, printing output to the shell's stdout.
// It returns the exit status of the last command.
func (sh *Shell) Eval(src string) (status int, err error) {
	stmts, perr := Parse(src)
	if perr != nil {
		return 2, perr
	}
	return sh.runStmts(stmts, sh.Global, nil), nil
}

// RunTop runs parsed statements with a fresh terminal sink, handling
// exit/throw/interrupt. Returns status and whether the shell should exit.
func (sh *Shell) runStmts(stmts []Stmt, sc *Scope, sink Sink) (status int) {
	own := false
	if sink == nil {
		sink = sh.NewTermSink()
		own = true
	}
	fr := &Frame{sc: sc, out: sink}
	defer func() {
		if own {
			sink.Close()
		}
		if r := recover(); r != nil {
			switch x := r.(type) {
			case exitSig:
				sh.exited = true
				sh.status = x.code
				status = x.code
			case interruptSig:
				fmt.Fprintln(sh.Stderr)
				sh.ClearInterrupt()
				status = 130
				sh.status = 130
			case throwSig:
				fmt.Fprintf(sh.Stderr, "badcrab: %s\n", ToStr(x.val))
				status = 1
				sh.status = 1
			default:
				panic(r)
			}
		}
	}()
	for _, s := range stmts {
		if c := sh.execStmt(s, fr); c != ctlNone {
			break
		}
		if own {
			sink.Close()
		}
	}
	return sh.status
}

// RunFile executes a script file in a child scope with positional args.
func (sh *Shell) RunFile(path string, args []string, out Sink) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 1, err
	}
	stmts, perr := Parse(string(data))
	if perr != nil {
		return 2, fmt.Errorf("%s: %v", path, perr)
	}
	sc := NewScope(sh.Global)
	sh.bindArgs(sc, path, toAnys(args))
	return sh.runStmts(stmts, sc, out), nil
}

func toAnys(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (sh *Shell) bindArgs(sc *Scope, name string, args []any) {
	sc.SetLocal("0", name)
	for i := 1; i <= 9; i++ {
		sc.SetLocal(fmt.Sprint(i), nil)
	}
	for i, a := range args {
		sc.SetLocal(fmt.Sprint(i+1), a)
	}
	sc.SetLocal("#", int64(len(args)))
	sc.SetLocal("@", args)
	sc.SetLocal("*", args)
	sc.SetLocal("args", args)
}

// ---- statements

func (sh *Shell) execBlock(b *Block, fr *Frame) ctl {
	for _, s := range b.Stmts {
		if c := sh.execStmt(s, fr); c != ctlNone {
			return c
		}
	}
	return ctlNone
}

func (sh *Shell) execStmt(s Stmt, fr *Frame) ctl {
	sh.checkInterrupt()
	switch n := s.(type) {
	case *Pipeline:
		sh.runPipeline(n, fr)
	case *AndOr:
		if c := sh.execStmt(n.L, fr); c != ctlNone {
			return c
		}
		if (n.Op == "&&" && sh.status == 0) || (n.Op == "||" && sh.status != 0) {
			return sh.execStmt(n.R, fr)
		}
	case *Assign:
		sh.execAssign(n, fr)
	case *IfStmt:
		for i, c := range n.Conds {
			if sh.evalCond(c, fr) {
				return sh.execBlock(n.Blocks[i], fr)
			}
		}
		if n.Else != nil {
			return sh.execBlock(n.Else, fr)
		}
	case *WhileStmt:
		for {
			sh.checkInterrupt()
			t := sh.evalCond(n.Cond, fr)
			if t == n.Until {
				break
			}
			c := sh.execBlock(n.Body, fr)
			if c == ctlBreak {
				break
			}
			if c == ctlReturn {
				return c
			}
		}
	case *ForStmt:
		if n.Init != nil {
			sh.execStmt(n.Init, fr)
		}
		for {
			sh.checkInterrupt()
			if n.Cond != nil && !ToBool(sh.eval(n.Cond, fr)) {
				break
			}
			c := sh.execBlock(n.Body, fr)
			if c == ctlBreak {
				break
			}
			if c == ctlReturn {
				return c
			}
			if n.Step != nil {
				sh.execStmt(n.Step, fr)
			}
		}
	case *ForeachStmt:
		for _, item := range ToList(sh.eval(n.Iter, fr)) {
			sh.checkInterrupt()
			fr.sc.Set(n.Var, item)
			c := sh.execBlock(n.Body, fr)
			if c == ctlBreak {
				break
			}
			if c == ctlReturn {
				return c
			}
		}
	case *ParamStmt:
		sh.bindParams(fr.sc, n.Params, ToList(sh.lookupVar("args", fr)))
	case *FuncDef:
		sh.Funcs[strings.ToLower(n.Name)] = n.Body
	case *TryStmt:
		return sh.execTry(n, fr)
	case *SwitchStmt:
		return sh.execSwitch(n, fr)
	case *ReturnStmt:
		if n.E != nil {
			v := sh.eval(n.E, fr)
			for _, x := range ToList(v) {
				fr.out.Emit(x)
			}
		}
		return ctlReturn
	case *BreakStmt:
		return ctlBreak
	case *ContinueStmt:
		return ctlContinue
	case *ThrowStmt:
		var v any = "ScriptHalted"
		if n.E != nil {
			v = sh.eval(n.E, fr)
		}
		panic(throwSig{val: v})
	default:
		panic(fmt.Sprintf("badcrab: unknown statement %T", s))
	}
	return ctlNone
}

func (sh *Shell) evalCond(c *Cond, fr *Frame) bool {
	if c.E != nil {
		v := sh.eval(c.E, fr)
		if _, isSub := c.E.(*SubExpr); isSub && v == nil {
			return sh.status == 0
		}
		return ToBool(v)
	}
	sh.execStmt(c.S, fr)
	return sh.status == 0
}

func (sh *Shell) execTry(n *TryStmt, fr *Frame) (res ctl) {
	if n.Finally != nil {
		defer func() { sh.execBlock(n.Finally, fr) }()
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t, ok := r.(throwSig)
				if !ok || n.Catch == nil {
					panic(r)
				}
				fr.sc.SetLocal("_", t.val)
				fr.sc.SetLocal("error", t.val)
				res = sh.execBlock(n.Catch, fr)
			}
		}()
		res = sh.execBlock(n.Body, fr)
	}()
	return res
}

func (sh *Shell) execSwitch(n *SwitchStmt, fr *Frame) ctl {
	subj := sh.eval(n.Subject, fr)
	for _, item := range ToList(subj) {
		matched := false
		old, hadOld := fr.sc.Lookup("_")
		fr.sc.SetLocal("_", item)
		for _, c := range n.Cases {
			ok := false
			if u, isU := c.Match.(*UnExpr); isU && u.Op == "glob" {
				ok = wildcardMatch(ToStr(sh.eval(u.X, fr)), ToStr(item), false)
			} else if be, isB := c.Match.(*BlockExpr); isB {
				ok = ToBool(lastOf(sh.callBlock(be.B, fr, item)))
			} else {
				ok = Equal(item, sh.eval(c.Match, fr))
			}
			if ok {
				matched = true
				r := sh.execBlock(c.Body, fr)
				if r == ctlBreak {
					break
				}
				if r == ctlReturn {
					return r
				}
				if n.Default == nil && len(n.Cases) > 0 {
					// case/esac executes only the first match
					if _, glob := c.Match.(*UnExpr); glob {
						break
					}
				}
			}
		}
		if !matched && n.Default != nil {
			sh.execBlock(n.Default, fr)
		}
		if hadOld {
			fr.sc.SetLocal("_", old)
		}
	}
	return ctlNone
}

func lastOf(v []any) any {
	if len(v) == 0 {
		return nil
	}
	return v[len(v)-1]
}

// callBlock runs a script block with $_ bound, collecting its output.
func (sh *Shell) callBlock(b *Block, fr *Frame, item any, args ...any) []any {
	scope := b.Scope
	if scope == nil {
		scope = fr.sc
	}
	sc := NewScope(scope)
	sc.SetLocal("_", item)
	for i, p := range b.Params {
		if i < len(args) {
			sc.SetLocal(p.Name, args[i])
		} else if p.Default != nil {
			sc.SetLocal(p.Name, sh.eval(p.Default, &Frame{sc: sc, out: discardSink{}}))
		} else if i == 0 {
			sc.SetLocal(p.Name, item)
		}
	}
	sc.SetLocal("args", args)
	cs := &collectSink{}
	sh.execBlock(b, &Frame{sc: sc, out: cs})
	cs.Close()
	return cs.vals
}

// ---- assignment

func (sh *Shell) execAssign(n *Assign, fr *Frame) {
	val := sh.eval(n.Value, fr)
	if _, isWord := n.Value.(*WordExpr); isWord {
		if s, ok := val.(string); ok && plainNumRe.MatchString(s) {
			val, _ = ToNum(s)
		}
	}
	if n.Op != "=" {
		cur := sh.eval(n.Target, fr)
		op := n.Op[:len(n.Op)-1]
		if n.Op == "++" {
			op = "+"
		}
		val = sh.binop(op, cur, val)
	}
	sh.assignTo(n.Target, val, fr)
	sh.status = 0
}

func (sh *Shell) assignTo(target Expr, val any, fr *Frame) {
	switch t := target.(type) {
	case *VarExpr:
		sh.setVar(t.Name, val, fr)
	case *PropExpr:
		obj := sh.eval(t.X, fr)
		if r, ok := obj.(*Record); ok {
			r.Set(t.Name, val)
			return
		}
		panic(throwSig{val: "cannot set property '" + t.Name + "' on " + typeName(obj)})
	case *IndexExpr:
		obj := sh.eval(t.X, fr)
		idx := sh.eval(t.I, fr)
		switch o := obj.(type) {
		case *Record:
			o.Set(ToStr(idx), val)
		case []any:
			i := int(ToInt(idx))
			if i < 0 {
				i += len(o)
			}
			if i < 0 || i >= len(o) {
				panic(throwSig{val: "index out of range"})
			}
			o[i] = val
		default:
			panic(throwSig{val: "cannot index into " + typeName(obj)})
		}
	}
}

func (sh *Shell) setVar(name string, val any, fr *Frame) {
	lname := strings.ToLower(name)
	if i := strings.IndexByte(lname, ':'); i > 0 {
		scope := lname[:i]
		short := name[i+1:]
		switch scope {
		case "env":
			if val == nil {
				os.Unsetenv(short)
			} else {
				os.Setenv(short, ToStr(val))
			}
			return
		case "global":
			sh.Global.Set(short, val)
			return
		default:
			name = short
		}
	}
	fr.sc.Set(name, val)
}

func (sh *Shell) lookupVar(name string, fr *Frame) any {
	if i := strings.IndexByte(name, ':'); i > 0 {
		scope := strings.ToLower(name[:i])
		short := name[i+1:]
		if scope == "env" {
			return os.Getenv(short)
		}
		if scope == "global" {
			v, _ := sh.Global.Lookup(short)
			return v
		}
		name = short
	}
	switch strings.ToLower(name) {
	case "?":
		return int64(sh.status)
	case "lastexitcode":
		return int64(sh.status)
	case "$", "pid":
		return int64(os.Getpid())
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	case "pwd":
		wd, _ := os.Getwd()
		return wd
	case "home":
		return os.Getenv("HOME")
	case "oldpwd":
		return sh.prevDir
	case "random":
		return int64(time.Now().UnixNano() % 32768)
	case "input":
		if v, ok := fr.sc.Lookup("input"); ok {
			return v
		}
		return nil
	case "ofs":
		return " "
	case "psscriptroot":
		return filepath.Dir(sh.ScriptNm)
	}
	if v, ok := fr.sc.Lookup(name); ok {
		return v
	}
	return os.Getenv(name)
}

// ---- jobs

func (sh *Shell) addJob(cmd string) *Job {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	j := &Job{ID: len(sh.jobs) + 1, Cmd: cmd, wait: make(chan struct{})}
	sh.jobs = append(sh.jobs, j)
	return j
}

func (sh *Shell) finishJob(j *Job, status int) {
	sh.mu.Lock()
	j.Done, j.Status = true, status
	sh.mu.Unlock()
	close(j.wait)
}

// AsExit extracts the exit code from an exit panic value.
func AsExit(r any) (int, bool) {
	if e, ok := r.(exitSig); ok {
		return e.code, true
	}
	return 0, false
}

// SetScriptArgs binds $0 and the positional parameters in the global scope.
func (sh *Shell) SetScriptArgs(name string, args []string) {
	sh.ScriptNm = name
	sh.bindArgs(sh.Global, name, toAnys(args))
}
