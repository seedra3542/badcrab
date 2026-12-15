package shell

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/term"
)

var errInterrupt = errors.New("interrupted")

// IsTerminal reports whether f is attached to a terminal.
func IsTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// SourceFile runs a script file in the global scope (used for the profile).
func (sh *Shell) SourceFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	stmts, perr := Parse(string(data))
	if perr != nil {
		return fmt.Errorf("%s: %v", path, perr)
	}
	saved := sh.ScriptNm
	sh.ScriptNm = path
	defer func() { sh.ScriptNm = saved }()
	sh.runStmts(stmts, sh.Global, nil)
	return nil
}

func historyFile() string {
	if p := os.Getenv("BADCRAB_HISTFILE"); p != "" {
		return p
	}
	return filepath.Join(os.Getenv("HOME"), ".badcrab_history")
}

// RunREPL runs the interactive loop (or a non-interactive stdin loop) and returns the exit code.
func (sh *Shell) RunREPL(showBanner bool) (code int) {
	tty := IsTerminal(os.Stdin) && IsTerminal(os.Stdout)
	sh.Interact = tty
	sh.Color = IsTerminal(os.Stdout) && os.Getenv("NO_COLOR") == ""
	if f, ok := sh.Stdout.(*os.File); ok {
		sh.SetWidth(func() int {
			if w, _, err := term.GetSize(int(f.Fd())); err == nil {
				return w
			}
			return 80
		})
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	go func() {
		for range sigs {
			sh.Interrupt()
		}
	}()
	defer signal.Stop(sigs)

	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(exitSig); ok {
				code = e.code
				return
			}
			panic(r)
		}
	}()

	if tty && showBanner {
		fmt.Fprintf(sh.Stdout, "badcrab %s - PowerShell-style shell with Linux commands. Type 'help' for a list of commands.\n", Version)
	}

	hist := loadHistory()
	sh.History = hist
	var ed *editor
	if tty {
		ed = newEditor(sh)
	}
	stdinR := bufio.NewReaderSize(os.Stdin, 1<<16)
	pending := ""
	for {
		sh.ClearInterrupt()
		var line string
		var err error
		if tty {
			prompt := sh.prompt()
			if pending != "" {
				prompt = sh.colorize("\x1b[2m", "> ")
			}
			line, err = ed.readLine(prompt)
			if err == errInterrupt {
				pending = ""
				continue
			}
		} else {
			line, err = stdinR.ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if err == io.EOF && line != "" {
				err = nil
				defer func() {}()
			}
		}
		if err == io.EOF {
			if tty {
				fmt.Fprintln(sh.Stdout, "exit")
			}
			if pending != "" && !tty {
				sh.evalLine(pending, false)
			}
			return sh.status
		}
		if err != nil {
			return 1
		}
		src := line
		if pending != "" {
			src = pending + "\n" + line
		}
		if strings.TrimSpace(src) == "" {
			pending = ""
			continue
		}
		if tty {
			src = sh.expandHistory(src)
		}
		if _, perr := Parse(src); perr != nil {
			if pe, ok := perr.(*ParseError); ok && pe.Incomplete && !strings.HasSuffix(strings.TrimSpace(src), "\\\\") {
				pending = src
				continue
			}
		}
		pending = ""
		if tty {
			sh.addHistory(src)
		}
		sh.evalLine(src, true)
		if sh.exited {
			return sh.status
		}
	}
}

func (sh *Shell) evalLine(src string, show bool) {
	_, err := sh.Eval(src)
	if err != nil {
		fmt.Fprintf(sh.Stderr, "badcrab: %v\n", err)
		sh.status = 2
	}
}

func (sh *Shell) colorize(code, s string) string {
	if !sh.Color {
		return s
	}
	return code + s + "\x1b[0m"
}

func (sh *Shell) prompt() string {
	if fn, ok := sh.Funcs["prompt"]; ok {
		cs := &collectSink{}
		sc := NewScope(sh.Global)
		func() {
			defer func() { recover() }()
			sh.execBlock(fn, &Frame{sc: sc, out: cs})
		}()
		cs.Close()
		if len(cs.vals) > 0 {
			return ToStr(cs.vals[len(cs.vals)-1])
		}
	}
	wd, _ := os.Getwd()
	home := os.Getenv("HOME")
	if home != "" && (wd == home || strings.HasPrefix(wd, home+string(filepath.Separator))) {
		wd = "~" + wd[len(home):]
	}
	wd = filepath.ToSlash(wd)
	host, _ := os.Hostname()
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	sym := "$"
	if isAdmin() {
		sym = "#"
	}
	userHost := currentUser() + "@" + strings.ToLower(host)
	status := ""
	if sh.status != 0 {
		status = sh.colorize("\x1b[31m", fmt.Sprintf("[%d] ", sh.status))
	}
	return status + sh.colorize("\x1b[1;32m", userHost) + ":" + sh.colorize("\x1b[1;34m", wd) + sym + " "
}

func (sh *Shell) expandHistory(src string) string {
	t := strings.TrimSpace(src)
	h := sh.History
	switch {
	case t == "!!" && len(h) > 0:
		fmt.Fprintln(sh.Stdout, h[len(h)-1])
		return h[len(h)-1]
	case strings.HasPrefix(t, "!") && len(t) > 1 && t[1] >= '0' && t[1] <= '9':
		n := int(ToInt(t[1:]))
		if n >= 1 && n <= len(h) {
			fmt.Fprintln(sh.Stdout, h[n-1])
			return h[n-1]
		}
	case strings.HasPrefix(t, "!") && len(t) > 1 && t[1] != ' ' && t[1] != '=':
		for i := len(h) - 1; i >= 0; i-- {
			if strings.HasPrefix(h[i], t[1:]) {
				fmt.Fprintln(sh.Stdout, h[i])
				return h[i]
			}
		}
	}
	return src
}

func loadHistory() []string {
	data, err := os.ReadFile(historyFile())
	if err != nil {
		return nil
	}
	return splitLines(string(data))
}

func (sh *Shell) addHistory(line string) {
	one := strings.ReplaceAll(line, "\n", "; ")
	if n := len(sh.History); n > 0 && sh.History[n-1] == one {
		return
	}
	sh.History = append(sh.History, one)
	if f, err := os.OpenFile(historyFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, one)
		f.Close()
	}
}

// ------------------------------------------------------------ line editor

type editor struct {
	sh  *Shell
	in  *bufio.Reader
	buf []rune
	pos int
}

func newEditor(sh *Shell) *editor {
	return &editor{sh: sh, in: bufio.NewReader(os.Stdin)}
}

func visibleLen(s string) int { return runeLen(s) }

func (e *editor) readRune() (rune, error) {
	r, _, err := e.in.ReadRune()
	return r, err
}

func (e *editor) readLine(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		// fall back to cooked mode
		fmt.Fprint(e.sh.Stdout, prompt)
		s, err := e.in.ReadString('\n')
		return strings.TrimRight(s, "\r\n"), err
	}
	defer term.Restore(fd, old)

	out := os.Stdout
	e.buf, e.pos = nil, 0
	hist := e.sh.History
	hidx := len(hist)
	saved := ""
	lastTab := false

	redraw := func() {
		var sb strings.Builder
		sb.WriteString("\r" + prompt + string(e.buf) + "\x1b[K")
		back := len(e.buf) - e.pos
		if back > 0 {
			fmt.Fprintf(&sb, "\x1b[%dD", back)
		}
		out.WriteString(sb.String())
	}
	redraw()

	for {
		r, err := e.readRune()
		if err != nil {
			return "", io.EOF
		}
		wasTab := false
		switch r {
		case '\r', '\n':
			out.WriteString("\r\n")
			return string(e.buf), nil
		case 3: // ^C
			out.WriteString("^C\r\n")
			return "", errInterrupt
		case 4: // ^D
			if len(e.buf) == 0 {
				return "", io.EOF
			}
			if e.pos < len(e.buf) {
				e.buf = append(e.buf[:e.pos], e.buf[e.pos+1:]...)
			}
		case 127, 8:
			if e.pos > 0 {
				e.buf = append(e.buf[:e.pos-1], e.buf[e.pos:]...)
				e.pos--
			}
		case 1:
			e.pos = 0
		case 5:
			e.pos = len(e.buf)
		case 2:
			if e.pos > 0 {
				e.pos--
			}
		case 6:
			if e.pos < len(e.buf) {
				e.pos++
			}
		case 11:
			e.buf = e.buf[:e.pos]
		case 21:
			e.buf = append([]rune{}, e.buf[e.pos:]...)
			e.pos = 0
		case 23: // ^W
			i := e.pos
			for i > 0 && e.buf[i-1] == ' ' {
				i--
			}
			for i > 0 && e.buf[i-1] != ' ' {
				i--
			}
			e.buf = append(e.buf[:i], e.buf[e.pos:]...)
			e.pos = i
		case 12:
			out.WriteString("\x1b[2J\x1b[H")
		case 20: // ^T transpose
			if e.pos > 0 && len(e.buf) > 1 {
				if e.pos == len(e.buf) {
					e.pos--
				}
				e.buf[e.pos-1], e.buf[e.pos] = e.buf[e.pos], e.buf[e.pos-1]
				e.pos++
			}
		case 18: // ^R reverse search
			if s, ok := e.reverseSearch(out, prompt); ok {
				e.buf, e.pos = []rune(s), len([]rune(s))
			}
		case 9:
			wasTab = true
			e.complete(out, prompt, lastTab)
		case 27:
			e.handleEscape(&hidx, &saved, hist)
		default:
			if r >= 32 {
				e.buf = append(e.buf, 0)
				copy(e.buf[e.pos+1:], e.buf[e.pos:])
				e.buf[e.pos] = r
				e.pos++
			}
		}
		lastTab = wasTab
		redraw()
	}
}

func (e *editor) handleEscape(hidx *int, saved *string, hist []string) {
	r, err := e.readRune()
	if err != nil {
		return
	}
	setHist := func(i int) {
		if *hidx == len(hist) {
			*saved = string(e.buf)
		}
		*hidx = i
		if i == len(hist) {
			e.buf = []rune(*saved)
		} else {
			e.buf = []rune(hist[i])
		}
		e.pos = len(e.buf)
	}
	wordLeft := func() {
		for e.pos > 0 && e.buf[e.pos-1] == ' ' {
			e.pos--
		}
		for e.pos > 0 && e.buf[e.pos-1] != ' ' {
			e.pos--
		}
	}
	wordRight := func() {
		for e.pos < len(e.buf) && e.buf[e.pos] == ' ' {
			e.pos++
		}
		for e.pos < len(e.buf) && e.buf[e.pos] != ' ' {
			e.pos++
		}
	}
	switch r {
	case 'b':
		wordLeft()
	case 'f':
		wordRight()
	case 'd':
		end := e.pos
		for end < len(e.buf) && e.buf[end] == ' ' {
			end++
		}
		for end < len(e.buf) && e.buf[end] != ' ' {
			end++
		}
		e.buf = append(e.buf[:e.pos], e.buf[end:]...)
	case '[', 'O':
		var params []rune
		for {
			c, err := e.readRune()
			if err != nil {
				return
			}
			if (c >= '0' && c <= '9') || c == ';' {
				params = append(params, c)
				continue
			}
			ps := string(params)
			switch c {
			case 'A':
				if *hidx > 0 {
					setHist(*hidx - 1)
				}
			case 'B':
				if *hidx < len(hist) {
					setHist(*hidx + 1)
				}
			case 'C':
				if strings.HasSuffix(ps, "5") || strings.HasSuffix(ps, "3") {
					wordRight()
				} else if e.pos < len(e.buf) {
					e.pos++
				}
			case 'D':
				if strings.HasSuffix(ps, "5") || strings.HasSuffix(ps, "3") {
					wordLeft()
				} else if e.pos > 0 {
					e.pos--
				}
			case 'H':
				e.pos = 0
			case 'F':
				e.pos = len(e.buf)
			case '~':
				switch ps {
				case "3":
					if e.pos < len(e.buf) {
						e.buf = append(e.buf[:e.pos], e.buf[e.pos+1:]...)
					}
				case "1", "7":
					e.pos = 0
				case "4", "8":
					e.pos = len(e.buf)
				}
			}
			return
		}
	}
}

func (e *editor) reverseSearch(out *os.File, prompt string) (string, bool) {
	query := ""
	match := ""
	hist := e.sh.History
	for {
		fmt.Fprintf(out, "\r\x1b[K(reverse-i-search)`%s': %s", query, match)
		r, err := e.readRune()
		if err != nil {
			return "", false
		}
		switch {
		case r == '\r' || r == '\n':
			return match, true
		case r == 7 || r == 3 || r == 27:
			return "", false
		case r == 127 || r == 8:
			if query != "" {
				query = query[:len(query)-1]
			}
		case r == 18:
			// next older match
		default:
			if r >= 32 {
				query += string(r)
			}
		}
		match = ""
		if query != "" {
			for i := len(hist) - 1; i >= 0; i-- {
				if strings.Contains(hist[i], query) {
					match = hist[i]
					break
				}
			}
		}
	}
}

// ---- tab completion

var (
	pathCmdsOnce sync.Once
	pathCmds     []string
)

func pathCommands() []string {
	pathCmdsOnce.Do(func() {
		seen := map[string]bool{}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			ents, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, en := range ents {
				name := en.Name()
				if en.IsDir() {
					continue
				}
				if runtime.GOOS == "windows" {
					ext := strings.ToLower(filepath.Ext(name))
					switch ext {
					case ".exe", ".bat", ".cmd", ".com", ".ps1", ".bc":
						name = strings.TrimSuffix(name, filepath.Ext(name))
					default:
						continue
					}
				} else if info, err := en.Info(); err != nil || info.Mode()&0o111 == 0 {
					continue
				}
				if !seen[name] {
					seen[name] = true
					pathCmds = append(pathCmds, name)
				}
			}
		}
		sort.Strings(pathCmds)
	})
	return pathCmds
}

func (e *editor) complete(out *os.File, prompt string, second bool) {
	line := string(e.buf[:e.pos])
	// find the word being completed
	start := len(line)
	for start > 0 && line[start-1] != ' ' && line[start-1] != '\t' && line[start-1] != '|' && line[start-1] != ';' && line[start-1] != '(' && line[start-1] != '=' {
		start--
	}
	word := line[start:]
	head := strings.TrimSpace(line[:start])
	isCmd := head == "" || strings.HasSuffix(head, "|") || strings.HasSuffix(head, ";") || strings.HasSuffix(head, "&&") || strings.HasSuffix(head, "||") || strings.HasSuffix(head, "(")
	var cands []string
	switch {
	case strings.HasPrefix(word, "$"):
		prefix := strings.ToLower(word[1:])
		set := map[string]bool{}
		for sc := e.sh.Global; sc != nil; sc = sc.parent {
			for k := range sc.vars {
				set[k] = true
			}
		}
		for _, kv := range os.Environ() {
			if i := strings.IndexByte(kv, '='); i > 0 {
				set[kv[:i]] = true
			}
		}
		for k := range set {
			if strings.HasPrefix(strings.ToLower(k), prefix) && k != "" {
				cands = append(cands, "$"+k)
			}
		}
	case isCmd && !strings.ContainsAny(word, "/\\"):
		set := map[string]bool{}
		for k := range builtins {
			set[k] = true
		}
		for k := range e.sh.Aliases {
			set[k] = true
		}
		for k := range e.sh.Funcs {
			set[k] = true
		}
		for _, k := range pathCommands() {
			set[k] = true
		}
		for k := range set {
			if strings.HasPrefix(strings.ToLower(k), strings.ToLower(word)) {
				cands = append(cands, k)
			}
		}
		// also files in cwd for ./ style
	default:
		cands = fileCandidates(word, isCmd)
	}
	if len(cands) == 0 {
		fmt.Fprint(out, "\a")
		return
	}
	sort.Strings(cands)
	prefix := commonPrefix(cands)
	repl := prefix
	if len(cands) == 1 {
		repl = cands[0]
		if !strings.HasSuffix(repl, "/") && !strings.HasSuffix(repl, "\\") {
			repl += " "
		}
	}
	if len(repl) > len(word) || len(cands) == 1 {
		newBuf := append([]rune(line[:start]+repl), e.buf[e.pos:]...)
		e.pos = len([]rune(line[:start] + repl))
		e.buf = newBuf
		return
	}
	if second || len(cands) > 0 {
		fmt.Fprint(out, "\r\n")
		display := make([]string, len(cands))
		for i, c := range cands {
			display[i] = filepath.Base(strings.TrimRight(c, "/\\"))
			if strings.HasSuffix(c, "/") {
				display[i] += "/"
			}
			if strings.HasPrefix(c, "$") {
				display[i] = c
			}
			if isCmd && !strings.ContainsAny(word, "/\\") {
				display[i] = c
			}
		}
		text := columnize(display, e.sh.width())
		fmt.Fprint(out, strings.ReplaceAll(text, "\n", "\r\n"))
	}
}

func commonPrefix(s []string) string {
	if len(s) == 0 {
		return ""
	}
	p := s[0]
	for _, x := range s[1:] {
		for !strings.HasPrefix(strings.ToLower(x), strings.ToLower(p)) {
			p = p[:len(p)-1]
		}
	}
	return p
}

func fileCandidates(word string, execOnly bool) []string {
	w := strings.ReplaceAll(word, "\\ ", " ")
	dirPart, base := "", w
	if i := strings.LastIndexAny(w, "/\\"); i >= 0 {
		dirPart, base = w[:i+1], w[i+1:]
	}
	listDir := dirPart
	if listDir == "" {
		listDir = "."
	}
	if strings.HasPrefix(listDir, "~") {
		listDir = os.Getenv("HOME") + listDir[1:]
	}
	ents, err := os.ReadDir(listDir)
	if err != nil {
		return nil
	}
	var out []string
	sep := "/"
	if strings.Contains(word, "\\") {
		sep = "\\"
	}
	for _, en := range ents {
		name := en.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(base)) {
			continue
		}
		isDir := en.IsDir()
		if !isDir && en.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(listDir, name)); err == nil && st.IsDir() {
				isDir = true
			}
		}
		full := dirPart + strings.ReplaceAll(name, " ", "\\ ")
		if isDir {
			full += sep
		}
		out = append(out, full)
	}
	return out
}

var _ = exec.Command
var _ = utf8.RuneLen
