package shell

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

var dirStack []string

func strs(args []any) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = ToStr(a)
	}
	return out
}

func init() {
	reg("cd", "cd [dir | -]", "Change the current directory.", biCd)
	regAlias([]string{"chdir", "set-location", "sl"}, "cd")
	reg("pwd", "pwd", "Print the current directory.", func(c *Ctx, a []any) int {
		wd, _ := os.Getwd()
		c.Emit(wd)
		return 0
	})
	regAlias([]string{"get-location", "gl"}, "pwd")
	reg("echo", "echo [-neE] [text...]", "Print text.", biEcho)
	reg("printf", "printf FORMAT [args...]", "Formatted output.", biPrintf)
	reg("true", "true", "Succeed.", func(c *Ctx, a []any) int { return 0 })
	reg(":", ":", "No-op.", func(c *Ctx, a []any) int { return 0 })
	reg("false", "false", "Fail.", func(c *Ctx, a []any) int { return 1 })
	reg("exit", "exit [code]", "Exit the shell.", func(c *Ctx, a []any) int {
		code := c.Sh.status
		if len(a) > 0 {
			code = int(ToInt(a[0]))
		}
		panic(exitSig{code: code})
	})
	regAlias([]string{"logout", "quit"}, "exit")
	reg("export", "export [NAME[=value]...]", "Set environment variables.", biExport)
	reg("unset", "unset NAME...", "Remove variables.", func(c *Ctx, a []any) int {
		for _, n := range strs(a) {
			if strings.HasPrefix(n, "-") {
				continue
			}
			c.Fr.sc.Unset(n)
			os.Unsetenv(n)
			delete(c.Sh.Funcs, strings.ToLower(n))
		}
		return 0
	})
	reg("local", "local NAME[=value]...", "Declare local variables.", func(c *Ctx, a []any) int {
		for _, n := range strs(a) {
			k, v, ok := strings.Cut(n, "=")
			if ok {
				c.Fr.sc.SetLocal(k, v)
			} else {
				c.Fr.sc.SetLocal(k, nil)
			}
		}
		return 0
	})
	regAlias([]string{"declare", "typeset"}, "local")
	reg("set", "set [-e|-x|+e...]", "List variables, or accept shell option flags.", func(c *Ctx, a []any) int {
		if len(a) > 0 {
			return 0
		}
		var names []string
		for k := range c.Fr.sc.vars {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			c.Emitf("%s=%s", k, ToStr(c.Fr.sc.vars[k]))
		}
		return 0
	})
	reg("shift", "shift [n]", "Shift positional parameters.", func(c *Ctx, a []any) int {
		n := 1
		if len(a) > 0 {
			n = int(ToInt(a[0]))
		}
		cur, _ := c.Fr.sc.Lookup("args")
		args := ToList(cur)
		if n > len(args) {
			return 1
		}
		c.Sh.bindArgs(c.Fr.sc, ToStr(lookup(c.Fr.sc, "0")), append([]any{}, args[n:]...))
		return 0
	})
	reg("alias", "alias [name[=value]...]", "Define or list aliases.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			var names []string
			for k := range c.Sh.Aliases {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				c.Emitf("alias %s='%s'", k, c.Sh.Aliases[k])
			}
			return 0
		}
		for _, s := range strs(a) {
			if k, v, ok := strings.Cut(s, "="); ok {
				c.Sh.Aliases[k] = v
			} else if v, ok := c.Sh.Aliases[s]; ok {
				c.Emitf("alias %s='%s'", s, v)
			} else {
				return c.Errorf("%s: not found", s)
			}
		}
		return 0
	})
	reg("unalias", "unalias [-a] name...", "Remove aliases.", func(c *Ctx, a []any) int {
		for _, s := range strs(a) {
			if s == "-a" {
				c.Sh.Aliases = map[string]string{}
			}
			delete(c.Sh.Aliases, s)
		}
		return 0
	})
	reg("source", "source file [args...]", "Run a script in the current shell.", biSource)
	regAlias([]string{"."}, "source")
	reg("eval", "eval command...", "Evaluate text as a command.", func(c *Ctx, a []any) int {
		src := strings.Join(strs(a), " ")
		stmts, err := Parse(src)
		if err != nil {
			return c.Errorf("%v", err)
		}
		c.Sh.execBlock(&Block{Stmts: stmts}, c.Fr)
		return c.Sh.status
	})
	reg("invoke-expression", "invoke-expression text", "Alias of eval.", builtins["eval"].fn)
	regAlias([]string{"iex"}, "invoke-expression")
	reg("exec", "exec command [args...]", "Run a command, then exit the shell.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return 0
		}
		st := c.Sh.dispatch(c, ToStr(a[0]), a[1:])
		panic(exitSig{code: st})
	})
	reg("command", "command [-v] name [args...]", "Run a command bypassing functions, or locate one.", func(c *Ctx, a []any) int {
		if len(a) > 0 && ToStr(a[0]) == "-v" {
			return biType(c, a[1:])
		}
		if len(a) == 0 {
			return 0
		}
		name := ToStr(a[0])
		if b, ok := builtins[strings.ToLower(name)]; ok {
			return b.fn(c, a[1:])
		}
		return c.Sh.runExternal(c, name, a[1:])
	})
	reg("builtin", "builtin name [args...]", "Run a built-in command.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return 0
		}
		b, ok := builtins[strings.ToLower(ToStr(a[0]))]
		if !ok {
			return c.Errorf("%s: not a shell builtin", ToStr(a[0]))
		}
		return b.fn(c, a[1:])
	})
	reg("type", "type name...", "Describe how a name would be interpreted.", biType)
	regAlias([]string{"which", "get-command", "gcm", "whence"}, "type")
	reg("history", "history [-c] [n]", "Show command history.", func(c *Ctx, a []any) int {
		h := c.Sh.History
		if len(a) > 0 && ToStr(a[0]) == "-c" {
			c.Sh.History = nil
			return 0
		}
		start := 0
		if len(a) > 0 {
			if n := int(ToInt(a[0])); n > 0 && n < len(h) {
				start = len(h) - n
			}
		}
		for i := start; i < len(h); i++ {
			c.Emitf("%5d  %s", i+1, h[i])
		}
		return 0
	})
	reg("clear", "clear", "Clear the screen.", func(c *Ctx, a []any) int {
		fmt.Fprint(c.Writer(), "\x1b[2J\x1b[3J\x1b[H")
		return 0
	})
	reg("sleep", "sleep SECONDS[smhd]", "Pause for a while.", biSleep)
	reg("test", "test EXPR", "Evaluate a conditional expression.", biTest)
	regAlias([]string{"[", "[["}, "test")
	reg("read", "read [-p prompt] [-r] [-s] var...", "Read a line of input into variables.", biRead)
	reg("pushd", "pushd dir", "Push directory onto the stack and cd.", func(c *Ctx, a []any) int {
		wd, _ := os.Getwd()
		if len(a) == 0 {
			return c.Errorf("no other directory")
		}
		if st := biCd(c, a[:1]); st != 0 {
			return st
		}
		dirStack = append(dirStack, wd)
		return biDirs(c, nil)
	})
	reg("popd", "popd", "Pop the directory stack and cd.", func(c *Ctx, a []any) int {
		if len(dirStack) == 0 {
			return c.Errorf("directory stack empty")
		}
		d := dirStack[len(dirStack)-1]
		dirStack = dirStack[:len(dirStack)-1]
		if st := biCd(c, []any{d}); st != 0 {
			return st
		}
		return biDirs(c, nil)
	})
	reg("dirs", "dirs", "Show the directory stack.", biDirs)
	reg("help", "help [command]", "List commands or show help for one.", biHelp)
	regAlias([]string{"man", "get-help", "info"}, "help")
	reg("jobs", "jobs", "List background jobs.", func(c *Ctx, a []any) int {
		c.Sh.mu.Lock()
		defer c.Sh.mu.Unlock()
		for _, j := range c.Sh.jobs {
			state := "Running"
			if j.Done {
				state = "Done"
			}
			c.Emitf("[%d]  %-8s %s", j.ID, state, j.Cmd)
		}
		return 0
	})
	reg("wait", "wait [%job]", "Wait for background jobs.", func(c *Ctx, a []any) int {
		c.Sh.mu.Lock()
		jobs := append([]*Job{}, c.Sh.jobs...)
		c.Sh.mu.Unlock()
		for _, j := range jobs {
			<-j.wait
		}
		return 0
	})
	regAlias([]string{"fg", "bg"}, "wait")
	reg("time", "time command [args...]", "Run a command and report elapsed time.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return 0
		}
		t0 := time.Now()
		st := c.Sh.dispatch(c, ToStr(a[0]), a[1:])
		fmt.Fprintf(c.Err, "\nreal\t%s\n", time.Since(t0).Round(time.Millisecond))
		return st
	})
	reg("measure-command", "measure-command {block}", "Time a script block.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return 0
		}
		t0 := time.Now()
		if b, ok := a[0].(*Block); ok {
			c.Sh.callBlock(b, c.Fr, nil)
		}
		c.Emitf("%s", time.Since(t0))
		return 0
	})
	reg("env", "env [NAME=value]... [command]", "Show or modify the environment for a command.", func(c *Ctx, a []any) int {
		i := 0
		saved := map[string]*string{}
		for ; i < len(a); i++ {
			k, v, ok := strings.Cut(ToStr(a[i]), "=")
			if !ok {
				break
			}
			if old, had := os.LookupEnv(k); had {
				o := old
				saved[k] = &o
			} else {
				saved[k] = nil
			}
			os.Setenv(k, v)
		}
		defer func() {
			for k, v := range saved {
				if v == nil {
					os.Unsetenv(k)
				} else {
					os.Setenv(k, *v)
				}
			}
		}()
		if i >= len(a) {
			env := os.Environ()
			sort.Strings(env)
			for _, e := range env {
				c.Emit(e)
			}
			return 0
		}
		return c.Sh.dispatch(c, ToStr(a[i]), a[i+1:])
	})
	regAlias([]string{"printenv"}, "env")
	reg("nohup", "nohup command...", "Run a command (no hangup handling on this platform).", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return 0
		}
		return c.Sh.dispatch(c, ToStr(a[0]), a[1:])
	})
	regAlias([]string{"sudo", "doas", "start-process"}, "nohup")
}

func lookup(sc *Scope, n string) any { v, _ := sc.Lookup(n); return v }

func biCd(c *Ctx, a []any) int {
	args := strs(a)
	for len(args) > 0 && (args[0] == "-L" || args[0] == "-P") {
		args = args[1:]
	}
	target := os.Getenv("HOME")
	if len(args) > 0 {
		target = args[0]
	}
	if target == "-" {
		target = c.Sh.prevDir
		defer c.Emit(target)
	}
	if target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, "~\\") {
		target = os.Getenv("HOME") + target[1:]
	}
	old, _ := os.Getwd()
	if err := os.Chdir(target); err != nil {
		return c.Errorf("%s: %s", target, errText(err))
	}
	c.Sh.prevDir = old
	if wd, err := os.Getwd(); err == nil {
		os.Setenv("PWD", wd)
	}
	return 0
}

func biDirs(c *Ctx, a []any) int {
	wd, _ := os.Getwd()
	parts := []string{wd}
	for i := len(dirStack) - 1; i >= 0; i-- {
		parts = append(parts, dirStack[i])
	}
	c.Emit(strings.Join(parts, " "))
	return 0
}

func biEcho(c *Ctx, a []any) int {
	nl, esc := true, false
	i := 0
	for ; i < len(a); i++ {
		s, ok := a[i].(string)
		if !ok || len(s) < 2 || s[0] != '-' || strings.Trim(s[1:], "neE") != "" {
			break
		}
		for _, f := range s[1:] {
			switch f {
			case 'n':
				nl = false
			case 'e':
				esc = true
			case 'E':
				esc = false
			}
		}
	}
	parts := make([]string, 0, len(a)-i)
	for _, x := range a[i:] {
		parts = append(parts, ToStr(x))
	}
	s := strings.Join(parts, " ")
	if esc {
		var stop bool
		s, stop = unescape(s)
		if stop {
			nl = false
		}
	}
	if nl {
		c.Emit(s)
	} else {
		fmt.Fprint(c.Writer(), s)
	}
	return 0
}

// unescape handles backslash escapes for echo -e and printf.
func unescape(s string) (string, bool) {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			sb.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			sb.WriteByte('\n')
		case 't':
			sb.WriteByte('\t')
		case 'r':
			sb.WriteByte('\r')
		case 'a':
			sb.WriteByte(7)
		case 'b':
			sb.WriteByte(8)
		case 'f':
			sb.WriteByte(12)
		case 'v':
			sb.WriteByte(11)
		case 'e', 'E':
			sb.WriteByte(27)
		case '\\':
			sb.WriteByte('\\')
		case 'c':
			return sb.String(), true
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			n, _ := strconv.ParseInt(s[i:j], 8, 32)
			sb.WriteByte(byte(n))
			i = j - 1
		case 'x':
			j := i + 1
			for j < len(s) && j < i+3 && strings.IndexByte("0123456789abcdefABCDEF", s[j]) >= 0 {
				j++
			}
			n, _ := strconv.ParseInt(s[i+1:j], 16, 32)
			sb.WriteByte(byte(n))
			i = j - 1
		default:
			sb.WriteByte('\\')
			sb.WriteByte(s[i])
		}
	}
	return sb.String(), false
}

var fmtRe = regexp.MustCompile(`%(%|[-+ #0]*\d*(?:\.\d+)?[a-zA-Z])`)

func biPrintf(c *Ctx, a []any) int {
	if len(a) == 0 {
		return c.Errorf("usage: printf FORMAT [ARGS...]")
	}
	format, _ := unescape(ToStr(a[0]))
	args := a[1:]
	var sb strings.Builder
	ai := 0
	for {
		used := false
		out := fmtRe.ReplaceAllStringFunc(format, func(m string) string {
			if m == "%%" {
				return "%"
			}
			verb := m[len(m)-1]
			var arg any
			if ai < len(args) {
				arg = args[ai]
				ai++
				used = true
			}
			switch verb {
			case 'd', 'i':
				return fmt.Sprintf(m[:len(m)-1]+"d", ToInt(arg))
			case 'x', 'X', 'o', 'c':
				if verb == 'c' {
					return fmt.Sprintf(m, []rune(ToStr(arg) + " ")[0])
				}
				return fmt.Sprintf(m, ToInt(arg))
			case 'f', 'e', 'g', 'F', 'E', 'G':
				return fmt.Sprintf(m, toFloat2(arg))
			case 'q':
				return strconv.Quote(ToStr(arg))
			case 'b':
				s, _ := unescape(ToStr(arg))
				return s
			default:
				return fmt.Sprintf(m[:len(m)-1]+"s", ToStr(arg))
			}
		})
		sb.WriteString(out)
		if ai >= len(args) || !used {
			break
		}
	}
	fmt.Fprint(c.Writer(), sb.String())
	return 0
}

func biExport(c *Ctx, a []any) int {
	if len(a) == 0 {
		env := os.Environ()
		sort.Strings(env)
		for _, e := range env {
			c.Emit("export " + e)
		}
		return 0
	}
	for _, s := range strs(a) {
		if s == "-n" || s == "-p" {
			continue
		}
		if k, v, ok := strings.Cut(s, "="); ok {
			os.Setenv(k, v)
		} else if v, ok := c.Fr.sc.Lookup(s); ok {
			os.Setenv(s, ToStr(v))
		}
	}
	return 0
}

func biSource(c *Ctx, a []any) int {
	if len(a) == 0 {
		return c.Errorf("filename argument required")
	}
	path := ToStr(a[0])
	data, err := os.ReadFile(path)
	if err != nil {
		return c.Errorf("%s: %s", path, errText(err))
	}
	stmts, perr := Parse(string(data))
	if perr != nil {
		return c.Errorf("%s: %v", path, perr)
	}
	sc := c.Fr.sc
	if len(a) > 1 {
		sc = NewScope(c.Fr.sc)
		c.Sh.bindArgs(sc, path, a[1:])
	}
	saved := c.Sh.ScriptNm
	c.Sh.ScriptNm = path
	defer func() { c.Sh.ScriptNm = saved }()
	c.Sh.execBlock(&Block{Stmts: stmts}, &Frame{sc: sc, out: c.Out})
	return c.Sh.status
}

func biType(c *Ctx, a []any) int {
	status := 0
	for _, n := range strs(a) {
		if strings.HasPrefix(n, "-") {
			continue
		}
		ln := strings.ToLower(n)
		switch {
		case c.Sh.Aliases[n] != "":
			c.Emitf("%s is aliased to `%s'", n, c.Sh.Aliases[n])
		case c.Sh.Funcs[ln] != nil:
			c.Emitf("%s is a function", n)
		case builtins[ln] != nil:
			c.Emitf("%s is a shell builtin", n)
		default:
			if p, err := exec.LookPath(n); err == nil {
				if abs, e := filepath.Abs(p); e == nil {
					p = abs
				}
				c.Emitf("%s is %s", n, p)
			} else {
				fmt.Fprintf(c.Err, "%s: %s: not found\n", c.Name, n)
				status = 1
			}
		}
	}
	return status
}

func parseDuration(s string) (time.Duration, bool) {
	mult := float64(time.Second)
	if s == "" {
		return 0, false
	}
	switch s[len(s)-1] {
	case 's':
		s = s[:len(s)-1]
	case 'm':
		mult = float64(time.Minute)
		s = s[:len(s)-1]
	case 'h':
		mult = float64(time.Hour)
		s = s[:len(s)-1]
	case 'd':
		mult = float64(24 * time.Hour)
		s = s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(f * mult), true
}

func (c *Ctx) interruptibleSleep(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		c.Sh.checkInterrupt()
		step := 50 * time.Millisecond
		if rem := time.Until(end); rem < step {
			step = rem
		}
		time.Sleep(step)
	}
}

func biSleep(c *Ctx, a []any) int {
	if len(a) == 0 {
		return c.Errorf("missing operand")
	}
	var total time.Duration
	for _, s := range strs(a) {
		if strings.HasPrefix(s, "-") && len(s) > 1 && !strings.HasPrefix(s, "-s") {
			continue
		}
		s = strings.TrimPrefix(strings.TrimPrefix(s, "-s"), "-Seconds")
		d, ok := parseDuration(s)
		if !ok {
			return c.Errorf("invalid time interval '%s'", s)
		}
		total += d
	}
	c.interruptibleSleep(total)
	return 0
}

func biRead(c *Ctx, a []any) int {
	prompt := ""
	var names []string
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case s == "-p" && i+1 < len(a):
			i++
			prompt = ToStr(a[i])
		case s == "-r" || s == "-s":
		default:
			names = append(names, s)
		}
	}
	if prompt != "" {
		fmt.Fprint(c.Err, prompt)
	}
	var line string
	if c.HasIn {
		l := valuesToLines(c.In)
		if len(l) == 0 {
			return 1
		}
		line = l[0]
	} else {
		var r *bufio.Reader
		if c.Stdin != nil {
			r = bufio.NewReader(c.Stdin)
		} else {
			r = bufio.NewReader(c.Sh.Stdin)
		}
		s, err := r.ReadString('\n')
		if err != nil && s == "" {
			return 1
		}
		line = strings.TrimRight(s, "\r\n")
	}
	if len(names) == 0 {
		names = []string{"REPLY"}
	}
	fields := strings.Fields(line)
	for i, n := range names {
		switch {
		case i == len(names)-1 && i < len(fields):
			// last variable takes the remainder
			rest := strings.TrimSpace(line)
			for j := 0; j < i; j++ {
				rest = strings.TrimSpace(strings.TrimPrefix(rest, fields[j]))
			}
			c.Fr.sc.Set(n, rest)
		case i < len(fields):
			c.Fr.sc.Set(n, fields[i])
		default:
			c.Fr.sc.Set(n, "")
		}
	}
	return 0
}

func biHelp(c *Ctx, a []any) int {
	if len(a) > 0 {
		for _, n := range strs(a) {
			if b, ok := builtins[strings.ToLower(n)]; ok {
				c.Emitf("%s: %s", n, b.desc)
				c.Emitf("usage: %s", b.usage)
			} else {
				return c.Errorf("no help topics match '%s'", n)
			}
		}
		return 0
	}
	c.Emitf("badcrab %s - a PowerShell-style shell with Linux commands (%s/%s)", Version, runtime.GOOS, runtime.GOARCH)
	c.Emit("Type 'help <command>' for details. Built-in commands:")
	c.Emit("")
	var names []string
	seen := map[*builtinInfo]string{}
	for k, b := range builtins {
		if old, ok := seen[b]; !ok || len(k) < len(old) || (len(k) == len(old) && k < old) {
			seen[b] = k
		}
	}
	for b, k := range seen {
		_ = b
		names = append(names, k)
	}
	sort.Strings(names)
	var rows []string
	for _, k := range names {
		rows = append(rows, fmt.Sprintf("%-18s %s", k, builtins[k].desc))
	}
	for _, r := range rows {
		c.Emit(r)
	}
	return 0
}

// ---- test / [ ]

func biTest(c *Ctx, a []any) int {
	args := strs(a)
	if n := len(args); n > 0 && (c.Name == "[" && args[n-1] == "]" || c.Name == "[[" && args[n-1] == "]]") {
		args = args[:n-1]
	}
	t := &testParser{args: args}
	ok := t.parseOr()
	if t.err != "" {
		fmt.Fprintf(c.Err, "%s: %s\n", c.Name, t.err)
		return 2
	}
	if t.pos < len(t.args) {
		fmt.Fprintf(c.Err, "%s: too many arguments\n", c.Name)
		return 2
	}
	if ok {
		return 0
	}
	return 1
}

type testParser struct {
	args []string
	pos  int
	err  string
}

func (t *testParser) peek() string {
	if t.pos < len(t.args) {
		return t.args[t.pos]
	}
	return ""
}
func (t *testParser) more() bool { return t.pos < len(t.args) }

func (t *testParser) parseOr() bool {
	v := t.parseAnd()
	for t.more() && (t.peek() == "-o" || t.peek() == "||") {
		t.pos++
		r := t.parseAnd()
		v = v || r
	}
	return v
}

func (t *testParser) parseAnd() bool {
	v := t.parseNot()
	for t.more() && (t.peek() == "-a" || t.peek() == "&&") {
		t.pos++
		r := t.parseNot()
		v = v && r
	}
	return v
}

func (t *testParser) parseNot() bool {
	if t.peek() == "!" && t.pos+1 < len(t.args) {
		t.pos++
		return !t.parseNot()
	}
	return t.parsePrimary()
}

var binTestOps = map[string]bool{"=": true, "==": true, "!=": true, "-eq": true, "-ne": true, "-gt": true,
	"-ge": true, "-lt": true, "-le": true, "=~": true, "-nt": true, "-ot": true, "<": true, ">": true, "-like": true, "-match": true}

func (t *testParser) parsePrimary() bool {
	if !t.more() {
		return false
	}
	tok := t.peek()
	if tok == "(" {
		t.pos++
		v := t.parseOr()
		if t.peek() == ")" {
			t.pos++
		} else {
			t.err = "missing ')'"
		}
		return v
	}
	// binary expression
	if t.pos+2 < len(t.args)+0 && t.pos+1 < len(t.args) && binTestOps[t.args[t.pos+1]] {
		if t.pos+2 >= len(t.args) {
			t.err = "argument expected"
			return false
		}
		l, op, r := t.args[t.pos], t.args[t.pos+1], t.args[t.pos+2]
		t.pos += 3
		return evalBinTest(l, op, r)
	}
	// unary
	if len(tok) == 2 && tok[0] == '-' && t.pos+1 < len(t.args) && strings.Contains("efdrwxszLhnpSbcgukO", tok[1:]) {
		arg := t.args[t.pos+1]
		t.pos += 2
		return evalUnTest(tok[1], arg)
	}
	t.pos++
	return tok != ""
}

func evalBinTest(l, op, r string) bool {
	switch op {
	case "=", "==":
		return wildcardMatch(r, l, true)
	case "!=":
		return !wildcardMatch(r, l, true)
	case "=~":
		re, err := regexp.Compile(r)
		return err == nil && re.MatchString(l)
	case "-like":
		return wildcardMatch(r, l, false)
	case "-match":
		re, err := regexp.Compile("(?i)" + r)
		return err == nil && re.MatchString(l)
	case "<":
		return l < r
	case ">":
		return l > r
	case "-nt", "-ot":
		a, e1 := os.Stat(l)
		b, e2 := os.Stat(r)
		if e1 != nil || e2 != nil {
			return false
		}
		if op == "-nt" {
			return a.ModTime().After(b.ModTime())
		}
		return a.ModTime().Before(b.ModTime())
	}
	a, b := ToInt(l), ToInt(r)
	switch op {
	case "-eq":
		return a == b
	case "-ne":
		return a != b
	case "-gt":
		return a > b
	case "-ge":
		return a >= b
	case "-lt":
		return a < b
	case "-le":
		return a <= b
	}
	return false
}

func evalUnTest(op byte, arg string) bool {
	switch op {
	case 'z':
		return arg == ""
	case 'n':
		return arg != ""
	}
	var st os.FileInfo
	var err error
	if op == 'L' || op == 'h' {
		st, err = os.Lstat(arg)
	} else {
		st, err = os.Stat(arg)
	}
	if err != nil {
		return false
	}
	switch op {
	case 'e':
		return true
	case 'f':
		return st.Mode().IsRegular()
	case 'd':
		return st.IsDir()
	case 's':
		return st.Size() > 0
	case 'L', 'h':
		return st.Mode()&os.ModeSymlink != 0
	case 'r':
		f, err := os.Open(arg)
		if err == nil {
			f.Close()
		}
		return err == nil
	case 'w':
		return st.Mode().Perm()&0o222 != 0
	case 'x':
		if runtime.GOOS == "windows" {
			ext := strings.ToLower(filepath.Ext(arg))
			return st.IsDir() || ext == ".exe" || ext == ".bat" || ext == ".cmd" || ext == ".com" || ext == ".bc" || ext == ".ps1"
		}
		return st.Mode().Perm()&0o111 != 0
	case 'p':
		return st.Mode()&os.ModeNamedPipe != 0
	case 'S':
		return st.Mode()&os.ModeSocket != 0
	case 'b', 'c':
		return st.Mode()&os.ModeDevice != 0
	}
	return false
}
