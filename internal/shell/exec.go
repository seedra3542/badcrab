package shell

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// BuiltinFunc is the signature of every built-in command.
type BuiltinFunc func(c *Ctx, args []any) int

type builtinInfo struct {
	fn    BuiltinFunc
	usage string
	desc  string
}

var builtins = map[string]*builtinInfo{}

// reg registers a built-in command. usage/desc feed the help system.
func reg(name, usage, desc string, fn BuiltinFunc) {
	builtins[name] = &builtinInfo{fn: fn, usage: usage, desc: desc}
}

// alias registers extra names for an existing built-in.
func regAlias(names []string, target string) {
	for _, n := range names {
		builtins[n] = builtins[target]
	}
}

// Ctx is what a built-in sees while it runs.
type Ctx struct {
	Sh    *Shell
	Fr    *Frame
	Name  string
	In    []any
	HasIn bool
	Out   Sink
	Err   io.Writer
	Stdin io.Reader
}

func (c *Ctx) Emit(v any)               { c.Out.Emit(v) }
func (c *Ctx) Emitf(f string, a ...any) { c.Out.Emit(fmt.Sprintf(f, a...)) }
func (c *Ctx) Writer() io.Writer        { return c.Out.Writer() }

// Errorf prints "name: message" to stderr and returns status 1.
func (c *Ctx) Errorf(f string, a ...any) int {
	fmt.Fprintf(c.Err, "%s: %s\n", c.Name, fmt.Sprintf(f, a...))
	return 1
}

// Lines returns the piped-in values (or stdin) as text lines.
func (c *Ctx) Lines() []string {
	if c.HasIn {
		return valuesToLines(c.In)
	}
	return readLines(c.stdin())
}

func (c *Ctx) stdin() io.Reader {
	if c.Stdin != nil {
		return c.Stdin
	}
	return c.Sh.Stdin
}

func valuesToLines(vals []any) []string {
	var out []string
	for _, v := range vals {
		if l, ok := v.([]any); ok {
			out = append(out, valuesToLines(l)...)
			continue
		}
		s := ToStr(v)
		for _, ln := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
			out = append(out, strings.TrimSuffix(ln, "\r"))
		}
	}
	return out
}

func readLines(r io.Reader) []string {
	var out []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		out = append(out, strings.TrimSuffix(sc.Text(), "\r"))
	}
	return out
}

// Input is a named chunk of text (a file or stdin).
type Input struct {
	Name  string
	Lines []string
}

// Inputs reads the given files, or the pipeline/stdin when none are given.
func (c *Ctx) Inputs(files []string) ([]Input, int) {
	if len(files) == 0 {
		return []Input{{Name: "-", Lines: c.Lines()}}, 0
	}
	var out []Input
	status := 0
	for _, f := range files {
		if f == "-" {
			out = append(out, Input{Name: "-", Lines: c.Lines()})
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintf(c.Err, "%s: %s: %s\n", c.Name, f, errText(err))
			status = 1
			continue
		}
		out = append(out, Input{Name: f, Lines: splitLines(string(data))})
	}
	return out, status
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func errText(err error) string {
	if pe, ok := err.(*os.PathError); ok {
		err = pe.Err
	}
	if le, ok := err.(*os.LinkError); ok {
		err = le.Err
	}
	s := err.Error()
	if len(s) > 0 {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

// ---- pipelines

func (sh *Shell) runPipeline(pl *Pipeline, fr *Frame) {
	if pl.Bg {
		sh.runBackground(pl, fr)
		return
	}
	var in []any
	hasIn := false
	status := 0
	for i, cmd := range pl.Cmds {
		last := i == len(pl.Cmds)-1
		var sink Sink
		var cs *collectSink
		if last {
			sink = fr.out
		} else {
			cs = &collectSink{}
			sink = cs
		}
		status = sh.runCommand(cmd, in, hasIn, sink, fr)
		if cs != nil {
			cs.Close()
			in, hasIn = cs.vals, true
		}
	}
	if pl.Not {
		if status == 0 {
			status = 1
		} else {
			status = 0
		}
	}
	sh.status = status
}

func (sh *Shell) runBackground(pl *Pipeline, fr *Frame) {
	job := sh.addJob(pl.Src)
	cp := *pl
	cp.Bg = false
	job.Cmd = strings.TrimSpace(strings.TrimSuffix(job.Cmd, "&"))
	sc := NewScope(fr.sc)
	fmt.Fprintf(sh.Stderr, "[%d] started\n", job.ID)
	go func() {
		status := 0
		func() {
			defer func() {
				if r := recover(); r != nil {
					status = 1
				}
			}()
			sink := sh.NewTermSink()
			bf := &Frame{sc: sc, out: sink}
			sh.runPipeline(&cp, bf)
			sink.Close()
			status = sh.status
		}()
		sh.finishJob(job, status)
	}()
	sh.status = 0
}

// runCommand executes one pipeline stage and returns its exit status.
func (sh *Shell) runCommand(cmd *Command, in []any, hasIn bool, sink Sink, fr *Frame) int {
	c := &Ctx{Sh: sh, Fr: fr, In: in, HasIn: hasIn, Out: sink, Err: sh.Stderr}
	var closers []func()
	defer func() {
		for _, f := range closers {
			f()
		}
	}()

	// redirections
	for _, r := range cmd.Redirs {
		switch r.Op {
		case "<<":
			text := sh.joinWord(r.Here, fr)
			c.Stdin = strings.NewReader(text)
			c.HasIn = false
		case "<":
			path := sh.wordString(r.Target, fr)
			f, err := os.Open(path)
			if err != nil {
				fmt.Fprintf(sh.Stderr, "badcrab: %s: %s\n", path, errText(err))
				return 1
			}
			closers = append(closers, func() { f.Close() })
			c.Stdin = f
			c.HasIn = false
		case "dup":
			if r.Fd == 2 && r.Dup == 1 {
				c.Err = c.Out.Writer()
			} else if r.Fd == 1 && r.Dup == 2 {
				ws := &writerSink{w: c.Err, width: sh.width}
				c.Out = ws
				closers = append(closers, ws.Close)
			}
		default: // > >>
			path := sh.wordString(r.Target, fr)
			flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			if r.Op == ">>" {
				flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
			}
			var f *os.File
			var err error
			if path == "/dev/null" || path == "NUL" || path == "$null" {
				f, err = os.OpenFile(os.DevNull, flag, 0o644)
			} else {
				f, err = os.OpenFile(path, flag, 0o644)
			}
			if err != nil {
				fmt.Fprintf(sh.Stderr, "badcrab: %s: %s\n", path, errText(err))
				return 1
			}
			closers = append(closers, func() { f.Close() })
			switch r.Fd {
			case 2:
				c.Err = f
			case -1:
				ws := &writerSink{w: f, width: sh.width}
				c.Out, c.Err = ws, f
				closers = append(closers, ws.Close)
			default:
				ws := &writerSink{w: f, width: sh.width}
				c.Out = ws
				closers = append(closers, ws.Close)
			}
		}
	}

	// expression stage
	if cmd.Expr != nil {
		v := sh.eval(cmd.Expr, fr)
		for _, x := range ToList(v) {
			c.Out.Emit(x)
		}
		return 0
	}

	// expand words
	var args []any
	for _, w := range cmd.Words {
		args = append(args, sh.evalWord(w, fr)...)
	}
	if len(args) == 0 {
		return 0
	}
	if blk, ok := args[0].(*Block); ok {
		for _, x := range sh.callBlock(blk, fr, nil, args[1:]...) {
			c.Out.Emit(x)
		}
		return sh.status
	}
	name := ToStr(args[0])
	rest := args[1:]
	c.Name = name

	return sh.dispatch(c, name, rest)
}

// dispatch resolves and runs a command name: alias, function, built-in, or program.
func (sh *Shell) dispatch(c *Ctx, name string, rest []any) int {
	c.Name = name
	// aliases (non-recursive)
	if exp, ok := sh.Aliases[name]; ok {
		parts := strings.Fields(exp)
		if len(parts) > 0 && parts[0] != name {
			name = parts[0]
			c.Name = name
			pre := make([]any, 0, len(parts)-1+len(rest))
			for _, p := range parts[1:] {
				pre = append(pre, p)
			}
			rest = append(pre, rest...)
		}
	}

	lname := strings.ToLower(name)
	if fn, ok := sh.Funcs[lname]; ok {
		return sh.callFunc(fn, name, rest, c)
	}
	if b, ok := builtins[lname]; ok && !strings.ContainsAny(name, "/\\") {
		sh.checkInterrupt()
		return b.fn(c, rest)
	}
	return sh.runExternal(c, name, rest)
}

func (sh *Shell) wordString(w *Word, fr *Frame) string {
	vals := sh.evalWord(w, fr)
	if len(vals) == 0 {
		return ""
	}
	return ToStr(vals[0])
}

func (sh *Shell) joinWord(w *Word, fr *Frame) string {
	var sb strings.Builder
	for _, p := range w.Parts {
		if p.E != nil {
			sb.WriteString(ToStr(sh.eval(p.E, fr)))
		} else {
			sb.WriteString(p.Lit)
		}
	}
	return sb.String()
}

// ---- functions

func (sh *Shell) callFunc(fn *Block, name string, args []any, c *Ctx) int {
	sh.depth++
	if sh.depth > 400 {
		sh.depth = 0
		throwf("call depth exceeded in function %s", name)
	}
	defer func() { sh.depth-- }()
	sc := NewScope(c.Fr.sc)
	args = numericArgs(args)
	sh.bindArgs(sc, name, args)
	if c.HasIn {
		sc.SetLocal("input", c.In)
	} else {
		sc.SetLocal("input", nil)
	}
	sh.bindParams(sc, fn.Params, args)
	fr := &Frame{sc: sc, out: c.Out}
	sh.execBlock(fn, fr)
	return sh.status
}

// ---- external programs and script files

var winCmdBuiltins = map[string]bool{
	"dir": true, "copy": true, "del": true, "erase": true, "ren": true, "rename": true, "ver": true,
	"vol": true, "assoc": true, "mklink": true, "start": true, "title": true, "color": true,
	"path": true, "pushd": true, "popd": true, "ftype": true, "break": true, "prompt": true,
}

func (sh *Shell) runExternal(c *Ctx, name string, args []any) int {
	sargs := make([]string, len(args))
	for i, a := range args {
		sargs[i] = ToStr(a)
	}
	path := ""
	hasSep := strings.ContainsAny(name, "/\\")
	if hasSep || filepath.IsAbs(name) {
		p := name
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			if runtime.GOOS == "windows" {
				for _, ext := range []string{".exe", ".bat", ".cmd", ".com", ".bc", ".ps1"} {
					if st2, err2 := os.Stat(p + ext); err2 == nil && !st2.IsDir() {
						p = p + ext
						err = nil
						st = st2
						break
					}
				}
			}
			if st == nil || err != nil || st.IsDir() {
				if err == nil && st != nil && st.IsDir() {
					fmt.Fprintf(c.Err, "badcrab: %s: Is a directory\n", name)
					return 126
				}
				fmt.Fprintf(c.Err, "badcrab: %s: No such file or directory\n", name)
				return 127
			}
		}
		path = p
	} else {
		if p, err := exec.LookPath(name); err == nil {
			path = p
		} else if st, err := os.Stat(name); err == nil && !st.IsDir() && strings.EqualFold(filepath.Ext(name), ".bc") {
			path = name
		} else if p := findOnPath(name + ".bc"); p != "" {
			path = p
		} else if runtime.GOOS == "windows" && winCmdBuiltins[strings.ToLower(name)] {
			return sh.spawn(c, "cmd", append([]string{"/c", name}, sargs...))
		} else {
			fmt.Fprintf(c.Err, "badcrab: %s: command not found\n", name)
			return 127
		}
	}

	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".bc":
		return sh.runScript(c, path, sargs)
	case ".ps1":
		for _, ps := range []string{"pwsh", "powershell"} {
			if p, err := exec.LookPath(ps); err == nil {
				return sh.spawn(c, p, append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path}, sargs...))
			}
		}
		fmt.Fprintf(c.Err, "badcrab: %s: no PowerShell found to run .ps1 files\n", name)
		return 127
	case ".bat", ".cmd":
		return sh.spawn(c, "cmd", append([]string{"/c", path}, sargs...))
	case ".sh":
		if p, err := exec.LookPath("bash"); err == nil && runtime.GOOS != "windows" {
			return sh.spawn(c, p, append([]string{path}, sargs...))
		}
		return sh.runScript(c, path, sargs)
	case ".py":
		for _, py := range []string{"python3", "python", "py"} {
			if p, err := exec.LookPath(py); err == nil {
				return sh.spawn(c, p, append([]string{path}, sargs...))
			}
		}
	case ".js":
		if p, err := exec.LookPath("node"); err == nil {
			return sh.spawn(c, p, append([]string{path}, sargs...))
		}
	}
	// shebang naming badcrab -> run internally
	if ext == "" || runtime.GOOS == "windows" {
		if f, err := os.Open(path); err == nil {
			br := bufio.NewReader(f)
			line, _ := br.ReadString('\n')
			f.Close()
			if strings.HasPrefix(line, "#!") {
				if strings.Contains(line, "badcrab") {
					return sh.runScript(c, path, sargs)
				}
				if runtime.GOOS == "windows" {
					f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "#!"))
					if len(f) > 0 {
						interp := filepath.Base(f[0])
						if interp == "env" && len(f) > 1 {
							interp = f[1]
							f = f[1:]
						} else {
							f = f[0:]
						}
						if p, err := exec.LookPath(interp); err == nil {
							return sh.spawn(c, p, append(append([]string{}, f[1:]...), append([]string{path}, sargs...)...))
						}
					}
				}
			}
		}
	}
	return sh.spawn(c, path, sargs)
}

func (sh *Shell) runScript(c *Ctx, path string, args []string) (status int) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(exitSig); ok { // exit inside a child script ends only that script
				status = e.code
				sh.status = e.code
				return
			}
			panic(r)
		}
	}()
	saved := sh.ScriptNm
	sh.ScriptNm = path
	defer func() { sh.ScriptNm = saved }()
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(c.Err, "badcrab: %s: %s\n", path, errText(err))
		return 126
	}
	stmts, perr := Parse(string(data))
	if perr != nil {
		fmt.Fprintf(c.Err, "badcrab: %s: %v\n", path, perr)
		return 2
	}
	sc := NewScope(sh.Global)
	sh.bindArgs(sc, path, toAnys(args))
	if c.HasIn {
		sc.SetLocal("input", c.In)
	}
	fr := &Frame{sc: sc, out: c.Out}
	sh.execBlock(&Block{Stmts: stmts}, fr)
	return sh.status
}

// spawn runs a native process wired to the stage's input and output.
func (sh *Shell) spawn(c *Ctx, path string, args []string) int {
	cmd := exec.Command(path, args...)
	cmd.Env = os.Environ()
	switch {
	case c.HasIn:
		var buf bytes.Buffer
		for _, l := range valuesToLines(c.In) {
			buf.WriteString(l + "\n")
		}
		cmd.Stdin = &buf
	case c.Stdin != nil:
		cmd.Stdin = c.Stdin
	default:
		cmd.Stdin = sh.Stdin
	}
	cmd.Stdout = c.Out.Writer()
	cmd.Stderr = c.Err
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(c.Err, "badcrab: %s: %v\n", path, err)
		return 126
	}
	err := cmd.Wait()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintf(c.Err, "badcrab: %s: %v\n", path, err)
		return 1
	}
	return 0
}

var plainNumRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// numericArgs turns plain numeric strings into numbers so functions can do arithmetic on them.
func numericArgs(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a
		if s, ok := a.(string); ok && plainNumRe.MatchString(s) {
			if n, ok := ToNum(s); ok {
				out[i] = n
			}
		}
	}
	return out
}

// bindParams binds declared parameters from -Name value pairs and positional arguments.
func (sh *Shell) bindParams(sc *Scope, params []Param, args []any) {
	rest := append([]any{}, args...)
	bound := map[string]bool{}
	for i := 0; i < len(rest); i++ {
		s, ok := rest[i].(string)
		if ok && strings.HasPrefix(s, "-") && len(s) > 1 {
			for _, p := range params {
				if strings.EqualFold(s[1:], p.Name) && i+1 < len(rest) {
					sc.SetLocal(p.Name, rest[i+1])
					bound[strings.ToLower(p.Name)] = true
					rest = append(rest[:i], rest[i+2:]...)
					i--
					break
				}
			}
		}
	}
	pi := 0
	for _, p := range params {
		if bound[strings.ToLower(p.Name)] {
			continue
		}
		if pi < len(rest) {
			sc.SetLocal(p.Name, rest[pi])
			pi++
		} else if p.Default != nil {
			sc.SetLocal(p.Name, sh.eval(p.Default, &Frame{sc: sc, out: discardSink{}}))
		} else {
			sc.SetLocal(p.Name, nil)
		}
	}
}

// findOnPath looks for a regular file with exactly this name in $PATH (used for .bc scripts).
func findOnPath(name string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
