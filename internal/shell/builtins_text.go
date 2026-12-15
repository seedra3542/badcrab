package shell

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func init() {
	reg("grep", "grep [-ivncloLrEFwxqsohH] [-A n -B n -C n] [-e pat] pattern [file...]", "Search for patterns in text.", biGrep)
	regAlias([]string{"egrep", "fgrep", "select-string", "sls", "rg", "findstr"}, "grep")
	reg("sed", "sed [-nEi] [-e script] script [file...]", "Stream editor.", biSed)
	reg("cut", "cut -d DELIM -f LIST | -c LIST [file...]", "Remove sections from lines.", biCut)
	reg("sort", "sort [-rnufbhV] [-t SEP] [-k KEY] [file...]", "Sort lines of text.", biSort)
	reg("uniq", "uniq [-cdui] [file]", "Report or omit repeated lines.", biUniq)
	reg("wc", "wc [-lwcmL] [file...]", "Count lines, words and bytes.", biWc)
	reg("tr", "tr [-dsc] SET1 [SET2]", "Translate or delete characters.", biTr)
	reg("tee", "tee [-a] file...", "Copy input to files and output.", biTee)
	reg("xargs", "xargs [-n N] [-I str] [-0] [command [args...]]", "Build and run commands from input.", biXargs)
	reg("diff", "diff [-u|-q|-i|-w] file1 file2", "Compare files line by line.", biDiff)
	reg("comm", "comm [-123] file1 file2", "Compare two sorted files.", biComm)
	reg("paste", "paste [-d DELIMS] [-s] file...", "Merge lines of files.", biPaste)
	reg("fold", "fold [-w N] [-s] [file...]", "Wrap lines to a width.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-w,--width= -s,--spaces", false)
		if !ok {
			return 2
		}
		w, _ := strconv.Atoi(o.Val("w", "80"))
		ins, st := c.Inputs(o.Args)
		for _, in := range ins {
			for _, l := range in.Lines {
				r := []rune(l)
				if len(r) == 0 {
					c.Emit("")
				}
				for len(r) > 0 {
					n := min(w, len(r))
					if o.Has("s") && n < len(r) {
						if i := strings.LastIndex(string(r[:n]), " "); i > 0 {
							n = len([]rune(string(r[:i]))) + 1
						}
					}
					c.Emit(string(r[:n]))
					r = r[n:]
				}
			}
		}
		return st
	})
	reg("rev", "rev [file...]", "Reverse each line.", func(c *Ctx, a []any) int {
		o, _ := parseOpts(a, "", false)
		ins, st := c.Inputs(o.Args)
		for _, in := range ins {
			for _, l := range in.Lines {
				r := []rune(l)
				for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
					r[i], r[j] = r[j], r[i]
				}
				c.Emit(string(r))
			}
		}
		return st
	})
	reg("nl", "nl [file...]", "Number lines.", func(c *Ctx, a []any) int {
		o, _ := parseOpts(a, "-b= -ba -s= -w=", false)
		ins, st := c.Inputs(o.Args)
		n := 0
		for _, in := range ins {
			for _, l := range in.Lines {
				if l == "" {
					c.Emit("")
					continue
				}
				n++
				c.Emitf("%6d\t%s", n, l)
			}
		}
		return st
	})
	reg("column", "column [-t] [-s SEP] [file...]", "Format input into columns.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-t,--table -s,--separator= -o,--output-separator=", false)
		if !ok {
			return 2
		}
		ins, st := c.Inputs(o.Args)
		var rows [][]string
		for _, in := range ins {
			for _, l := range in.Lines {
				if o.HasVal("s") {
					rows = append(rows, strings.Split(l, o.Val("s", "")))
				} else {
					rows = append(rows, strings.Fields(l))
				}
			}
		}
		if !o.Has("t") {
			var names []string
			for _, r := range rows {
				names = append(names, strings.Join(r, " "))
			}
			fmt.Fprint(c.Writer(), columnize(names, c.Sh.width()))
			return st
		}
		var widths []int
		for _, r := range rows {
			for i, f := range r {
				if i >= len(widths) {
					widths = append(widths, 0)
				}
				if l := runeLen(f); l > widths[i] {
					widths[i] = l
				}
			}
		}
		sep := o.Val("o", "  ")
		for _, r := range rows {
			var sb strings.Builder
			for i, f := range r {
				if i == len(r)-1 {
					sb.WriteString(f)
				} else {
					sb.WriteString(f + strings.Repeat(" ", widths[i]-runeLen(f)) + sep)
				}
			}
			c.Emit(sb.String())
		}
		return st
	})
	reg("seq", "seq [-s SEP] [-w] [first [step]] last", "Print a sequence of numbers.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-s,--separator= -w,--equal-width -f,--format=", false)
		if !ok {
			return 2
		}
		nums := make([]float64, 0, 3)
		for _, s := range o.Args {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return c.Errorf("invalid floating point argument: '%s'", s)
			}
			nums = append(nums, f)
		}
		first, step, last := 1.0, 1.0, 0.0
		switch len(nums) {
		case 1:
			last = nums[0]
		case 2:
			first, last = nums[0], nums[1]
		case 3:
			first, step, last = nums[0], nums[1], nums[2]
		default:
			return c.Errorf("missing operand")
		}
		if step == 0 {
			return c.Errorf("invalid Zero increment value")
		}
		var out []string
		for v := first; (step > 0 && v <= last+1e-9) || (step < 0 && v >= last-1e-9); v += step {
			out = append(out, ToStr(roundFloat(v)))
			if len(out) > 5000000 {
				break
			}
		}
		if o.Has("w") {
			w := 0
			for _, s := range out {
				w = max(w, len(s))
			}
			for i, s := range out {
				out[i] = strings.Repeat("0", w-len(s)) + s
			}
		}
		if o.HasVal("s") {
			c.Emit(strings.Join(out, o.Val("s", "\n")))
			return 0
		}
		for _, s := range out {
			c.Emit(s)
		}
		return 0
	})
	reg("yes", "yes [string]", "Repeatedly output a line.", func(c *Ctx, a []any) int {
		s := "y"
		if len(a) > 0 {
			s = strings.Join(strs(a), " ")
		}
		limit := 1 << 62
		if _, piped := c.Out.(*collectSink); piped {
			limit = 10000
		}
		for i := 0; i < limit; i++ {
			c.Sh.checkInterrupt()
			c.Emit(s)
		}
		return 0
	})
	reg("expr", "expr ARG1 OP ARG2 ...", "Evaluate expressions.", biExpr)
	reg("bc", "bc [expression]", "Arbitrary expression calculator.", func(c *Ctx, a []any) int {
		var lines []string
		if len(a) > 0 {
			lines = []string{strings.Join(strs(a), " ")}
		} else {
			lines = c.Lines()
		}
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l == "" || l == "quit" {
				continue
			}
			p := &Parser{s: l}
			var v any
			err := func() (err error) {
				defer func() {
					if r := recover(); r != nil {
						switch x := r.(type) {
						case *ParseError:
							err = x
						case throwSig:
							err = fmt.Errorf("%s", ToStr(x.val))
						default:
							panic(r)
						}
					}
				}()
				e := p.parseExpr()
				v = c.Sh.eval(e, c.Fr)
				return nil
			}()
			if err != nil {
				return c.Errorf("%v", err)
			}
			c.Emit(v)
		}
		return 0
	})
	regAlias([]string{"calc"}, "bc")
	reg("strings", "strings [file...]", "Print printable strings in files.", func(c *Ctx, a []any) int {
		o, _ := parseOpts(a, "-n= -a", false)
		min := 4
		if o.HasVal("n") {
			min, _ = strconv.Atoi(o.Val("n", "4"))
		}
		for _, f := range o.Args {
			data, err := os.ReadFile(f)
			if err != nil {
				c.Errorf("%s: %s", f, errText(err))
				continue
			}
			var cur []byte
			flush := func() {
				if len(cur) >= min {
					c.Emit(string(cur))
				}
				cur = cur[:0]
			}
			for _, b := range data {
				if b >= 32 && b < 127 || b == '\t' {
					cur = append(cur, b)
				} else {
					flush()
				}
			}
			flush()
		}
		return 0
	})
}

func roundFloat(f float64) any {
	if f == float64(int64(f)) {
		return int64(f)
	}
	return f
}

// breToGo converts a POSIX basic regular expression to Go (RE2) syntax.
func breToGo(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case '(', ')', '{', '}', '|', '+', '?':
				sb.WriteByte(s[i])
			case '<', '>':
				sb.WriteString(`\b`)
			default:
				sb.WriteByte('\\')
				sb.WriteByte(s[i])
			}
			continue
		}
		switch ch {
		case '(', ')', '{', '}', '|', '+', '?':
			sb.WriteByte('\\')
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

func erePosix(s string) string {
	r := strings.NewReplacer("[[:alpha:]]", `[a-zA-Z]`, "[[:digit:]]", `\d`, "[[:space:]]", `\s`, "[[:upper:]]", `[A-Z]`,
		"[[:lower:]]", `[a-z]`, "[[:alnum:]]", `[a-zA-Z0-9]`, "[[:punct:]]", `[[:punct:]]`, `\<`, `\b`, `\>`, `\b`)
	return r.Replace(s)
}

// ---- grep

type grepOpts struct {
	re                    []*regexp.Regexp
	invert, only, count   bool
	listFiles, listNoFile bool
	quiet, lineNum        bool
	before, after         int
	max                   int
	color                 bool
}

func compileGrep(c *Ctx, pats []string, o *Opts, ere, fixed, ci bool) ([]*regexp.Regexp, error) {
	var res []*regexp.Regexp
	for _, p := range pats {
		for _, sub := range strings.Split(p, "\n") {
			s := sub
			switch {
			case fixed:
				s = regexp.QuoteMeta(s)
			case ere || o.Has("P"):
				s = erePosix(s)
			default:
				s = breToGo(erePosix(s))
			}
			if o.Has("x") {
				s = "^(?:" + s + ")$"
			} else if o.Has("w") {
				s = `\b(?:` + s + `)\b`
			}
			if ci {
				s = "(?i)" + s
			}
			re, err := regexp.Compile(s)
			if err != nil {
				return nil, fmt.Errorf("invalid regex '%s': %v", sub, err)
			}
			res = append(res, re)
		}
	}
	return res, nil
}

func biGrep(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-i,--ignore-case -y -v,--invert-match -n,--line-number -c,--count -l,--files-with-matches -L,--files-without-match -r,--recursive -R -E,--extended-regexp -F,--fixed-strings -P -w,--word-regexp -x,--line-regexp -q,--quiet,--silent -s,--no-messages -o,--only-matching -H,--with-filename -h,--no-filename -A,--after-context= -B,--before-context= -C,--context= -e,--regexp= -m,--max-count= --color= --colour= --include= --exclude= --exclude-dir= -a,--text -I -N -S --no-ignore -z -U", true)
	if !ok {
		return 2
	}
	args := o.Args
	var pats []string
	if o.HasVal("e") {
		pats = o.V["e"]
	} else {
		if len(args) == 0 {
			return c.Errorf("usage: grep [OPTION]... PATTERNS [FILE]...")
		}
		pats, args = []string{args[0]}, args[1:]
	}
	ere := o.Has("E") || c.Name == "egrep" || c.Name == "select-string" || c.Name == "sls" || c.Name == "rg" || c.Name == "findstr"
	fixed := o.Has("F") || c.Name == "fgrep"
	res, err := compileGrep(c, pats, o, ere, fixed, o.Has("i") || o.Has("y") || c.Name == "select-string" || c.Name == "sls")
	if err != nil {
		return c.Errorf("%v", err)
	}
	after, before := 0, 0
	if o.HasVal("C") {
		after, _ = strconv.Atoi(o.Val("C", "0"))
		before = after
	}
	if o.Num != "" {
		after, _ = strconv.Atoi(o.Num)
		before = after
	}
	if o.HasVal("A") {
		after, _ = strconv.Atoi(o.Val("A", "0"))
	}
	if o.HasVal("B") {
		before, _ = strconv.Atoi(o.Val("B", "0"))
	}
	maxCount := -1
	if o.HasVal("m") {
		maxCount, _ = strconv.Atoi(o.Val("m", "0"))
	}
	recursive := o.Has("r") || o.Has("R") || c.Name == "rg"
	color := o.Val("color", o.Val("colour", "")) == "always"

	// gather files
	type src struct {
		name  string
		lines []string
		bin   bool
	}
	var srcs []src
	status := 1
	addFile := func(p string) {
		data, err := os.ReadFile(p)
		if err != nil {
			if !o.Has("s") {
				fmt.Fprintf(c.Err, "grep: %s: %s\n", p, errText(err))
			}
			status = 2
			return
		}
		bin := bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
		if bin && (o.Has("I")) {
			return
		}
		srcs = append(srcs, src{name: p, lines: splitLines(string(data)), bin: bin && !o.Has("a")})
	}
	var inc, exc []string
	if o.HasVal("include") {
		inc = o.V["include"]
	}
	if o.HasVal("exclude") {
		exc = o.V["exclude"]
	}
	skipFile := func(name string) bool {
		base := filepath.Base(name)
		for _, e := range exc {
			if wildcardMatch(e, base, true) {
				return true
			}
		}
		if len(inc) > 0 {
			for _, i := range inc {
				if wildcardMatch(i, base, true) {
					return false
				}
			}
			return true
		}
		return false
	}
	if len(args) == 0 {
		if recursive {
			args = []string{"."}
		} else {
			srcs = append(srcs, src{name: "(standard input)", lines: c.Lines()})
		}
	}
	for _, p := range args {
		if p == "-" {
			srcs = append(srcs, src{name: "(standard input)", lines: c.Lines()})
			continue
		}
		fi, err := os.Stat(p)
		if err == nil && fi.IsDir() {
			if !recursive {
				if !o.Has("s") {
					fmt.Fprintf(c.Err, "grep: %s: Is a directory\n", p)
				}
				continue
			}
			filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if path != p && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") && c.Name == "rg" {
						return filepath.SkipDir
					}
					for _, e := range o.V["exclude-dir"] {
						if wildcardMatch(e, d.Name(), true) {
							return filepath.SkipDir
						}
					}
					return nil
				}
				if !skipFile(path) {
					addFile(path)
				}
				return nil
			})
			continue
		}
		if hasGlobMeta(p) {
			if m := globExpand(p); len(m) > 0 {
				for _, mm := range m {
					addFile(mm)
				}
				continue
			}
		}
		addFile(p)
	}
	withName := (len(srcs) > 1 || recursive || o.Has("H")) && !o.Has("h")
	matchAny := func(s string) bool {
		for _, re := range res {
			if re.MatchString(s) {
				return true
			}
		}
		return false
	}
	for _, s := range srcs {
		c.Sh.checkInterrupt()
		count := 0
		lastPrinted := -1
		matchedLines := make([]bool, len(s.lines))
		for i, l := range s.lines {
			matchedLines[i] = matchAny(l) != o.Has("v")
		}
		for i, l := range s.lines {
			if !matchedLines[i] {
				continue
			}
			count++
			if maxCount >= 0 && count > maxCount {
				count--
				break
			}
			if o.Has("q") {
				return 0
			}
			if o.Has("l") || o.Has("L") || o.Has("c") {
				continue
			}
			if s.bin {
				c.Emitf("Binary file %s matches", s.name)
				break
			}
			// context before
			start := i - before
			if start <= lastPrinted {
				start = lastPrinted + 1
			}
			if start < 0 {
				start = 0
			}
			if (before > 0 || after > 0) && lastPrinted >= 0 && start > lastPrinted+1 {
				c.Emit("--")
			}
			for j := start; j <= i; j++ {
				sep := "-"
				if j == i {
					sep = ":"
				}
				text := s.lines[j]
				if j == i && o.Has("o") && !o.Has("v") {
					for _, re := range res {
						for _, m := range re.FindAllString(l, -1) {
							prefix := ""
							if withName {
								prefix += s.name + ":"
							}
							if o.Has("n") {
								prefix += strconv.Itoa(j+1) + ":"
							}
							c.Emit(prefix + m)
						}
					}
					lastPrinted = j
					continue
				}
				if j == i && color && !o.Has("v") {
					for _, re := range res {
						text = re.ReplaceAllStringFunc(text, func(m string) string { return "\x1b[1;31m" + m + "\x1b[0m" })
					}
				}
				prefix := ""
				if withName {
					prefix += s.name + sep
				}
				if o.Has("n") {
					prefix += strconv.Itoa(j+1) + sep
				}
				c.Emit(prefix + text)
				lastPrinted = j
			}
			// context after
			for j := i + 1; j <= i+after && j < len(s.lines); j++ {
				if matchedLines[j] {
					break
				}
				prefix := ""
				if withName {
					prefix += s.name + "-"
				}
				if o.Has("n") {
					prefix += strconv.Itoa(j+1) + "-"
				}
				c.Emit(prefix + s.lines[j])
				lastPrinted = j
			}
		}
		if count > 0 && status == 1 {
			status = 0
		}
		switch {
		case o.Has("c"):
			if withName {
				c.Emitf("%s:%d", s.name, count)
			} else {
				c.Emit(count)
			}
		case o.Has("l") && count > 0:
			c.Emit(s.name)
		case o.Has("L") && count == 0:
			c.Emit(s.name)
		}
	}
	return status
}

// ---- sed

type sedAddr struct {
	kind byte // 'n' line, '$' last, 'r' regex, 0 none
	n    int
	re   *regexp.Regexp
}

type sedCmd struct {
	a1, a2   sedAddr
	neg      bool
	op       byte
	re       *regexp.Regexp
	repl     string
	global   bool
	print    bool
	nth      int
	text     string
	ytab     map[rune]rune
	inRange  bool
	rangeEnd int
}

func parseSed(script string, ere, ci bool) ([]*sedCmd, error) {
	var cmds []*sedCmd
	i := 0
	n := len(script)
	skipWS := func() {
		for i < n && (script[i] == ' ' || script[i] == '\t' || script[i] == '\n' || script[i] == ';') {
			i++
		}
	}
	compile := func(p string, ci bool) (*regexp.Regexp, error) {
		if !ere {
			p = breToGo(p)
		}
		p = erePosix(p)
		if ci {
			p = "(?i)" + p
		}
		return regexp.Compile(p)
	}
	readDelim := func(d byte) string {
		var sb strings.Builder
		for i < n && script[i] != d {
			if script[i] == '\\' && i+1 < n {
				if script[i+1] == d {
					sb.WriteByte(d)
					i += 2
					continue
				}
				sb.WriteByte(script[i])
				sb.WriteByte(script[i+1])
				i += 2
				continue
			}
			sb.WriteByte(script[i])
			i++
		}
		i++
		return sb.String()
	}
	readAddr := func() (sedAddr, error) {
		if i >= n {
			return sedAddr{}, nil
		}
		switch {
		case script[i] >= '0' && script[i] <= '9':
			j := i
			for j < n && script[j] >= '0' && script[j] <= '9' {
				j++
			}
			v, _ := strconv.Atoi(script[i:j])
			i = j
			return sedAddr{kind: 'n', n: v}, nil
		case script[i] == '$':
			i++
			return sedAddr{kind: '$'}, nil
		case script[i] == '/':
			i++
			p := readDelim('/')
			fci := false
			if i < n && script[i] == 'I' {
				fci = true
				i++
			}
			re, err := compile(p, ci || fci)
			return sedAddr{kind: 'r', re: re}, err
		}
		return sedAddr{}, nil
	}
	for {
		skipWS()
		if i >= n {
			break
		}
		cmd := &sedCmd{}
		var err error
		if cmd.a1, err = readAddr(); err != nil {
			return nil, err
		}
		if cmd.a1.kind != 0 && i < n && script[i] == ',' {
			i++
			if cmd.a2, err = readAddr(); err != nil {
				return nil, err
			}
		}
		for i < n && script[i] == ' ' {
			i++
		}
		if i < n && script[i] == '!' {
			cmd.neg = true
			i++
		}
		for i < n && script[i] == ' ' {
			i++
		}
		if i >= n {
			return nil, fmt.Errorf("missing command")
		}
		cmd.op = script[i]
		i++
		switch cmd.op {
		case 's':
			d := script[i]
			i++
			pat := readDelim(d)
			rep := readDelim(d)
			fci := false
			for i < n && strings.IndexByte("gpiI0123456789", script[i]) >= 0 {
				switch script[i] {
				case 'g':
					cmd.global = true
				case 'p':
					cmd.print = true
				case 'i', 'I':
					fci = true
				default:
					j := i
					for j < n && script[j] >= '0' && script[j] <= '9' {
						j++
					}
					cmd.nth, _ = strconv.Atoi(script[i:j])
					i = j - 1
				}
				i++
			}
			if cmd.re, err = compile(pat, ci || fci); err != nil {
				return nil, err
			}
			cmd.repl = convertSedRepl(rep)
		case 'y':
			d := script[i]
			i++
			src := []rune(readDelim(d))
			dst := []rune(readDelim(d))
			if len(src) != len(dst) {
				return nil, fmt.Errorf("strings for `y' command are different lengths")
			}
			cmd.ytab = map[rune]rune{}
			for k := range src {
				cmd.ytab[src[k]] = dst[k]
			}
		case 'a', 'i', 'c':
			for i < n && (script[i] == ' ' || script[i] == '\\') {
				i++
			}
			j := i
			for j < n && script[j] != '\n' {
				j++
			}
			cmd.text = script[i:j]
			i = j
		case 'd', 'p', 'q', 'n', 'N', '=', 'D', 'P', 'h', 'H', 'g', 'G', 'x', 'l':
		case '{', '}':
			return nil, fmt.Errorf("blocks are not supported")
		default:
			return nil, fmt.Errorf("unknown command: `%c'", cmd.op)
		}
		cmds = append(cmds, cmd)
	}
	return cmds, nil
}

var sedGroupRe = regexp.MustCompile(`\\([0-9])`)

func convertSedRepl(r string) string {
	var sb strings.Builder
	for i := 0; i < len(r); i++ {
		switch {
		case r[i] == '\\' && i+1 < len(r):
			i++
			switch r[i] {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case '&':
				sb.WriteString("&")
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				sb.WriteString("${" + string(r[i]) + "}")
			default:
				sb.WriteByte(r[i])
			}
		case r[i] == '&':
			sb.WriteString("${0}")
		case r[i] == '$':
			sb.WriteString("$$")
		default:
			sb.WriteByte(r[i])
		}
	}
	return sb.String()
}

func (cmd *sedCmd) matches(line string, num int, last bool) bool {
	test := func(a sedAddr) bool {
		switch a.kind {
		case 'n':
			return num == a.n
		case '$':
			return last
		case 'r':
			return a.re.MatchString(line)
		}
		return true
	}
	var res bool
	switch {
	case cmd.a1.kind == 0:
		res = true
	case cmd.a2.kind == 0:
		res = test(cmd.a1)
	default:
		if cmd.inRange {
			res = true
			if cmd.a2.kind == 'n' && num >= cmd.a2.n || (cmd.a2.kind != 'n' && test(cmd.a2)) {
				cmd.inRange = false
			}
		} else if test(cmd.a1) {
			res = true
			if !(cmd.a2.kind == 'n' && cmd.a2.n <= num) && !(cmd.a2.kind == '$' && last) {
				cmd.inRange = true
			}
		}
	}
	return res != cmd.neg
}

func biSed(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-n,--quiet,--silent -e,--expression= -f,--file= -E,--regexp-extended -r -i,--in-place -s -z", false)
	if !ok {
		return 2
	}
	args := o.Args
	var scripts []string
	scripts = append(scripts, o.V["e"]...)
	for _, f := range o.V["f"] {
		if data, err := os.ReadFile(f); err == nil {
			scripts = append(scripts, string(data))
		}
	}
	if len(scripts) == 0 {
		if len(args) == 0 {
			return c.Errorf("no script specified")
		}
		scripts, args = []string{args[0]}, args[1:]
	}
	cmds, err := parseSed(strings.Join(scripts, "\n"), o.Has("E") || o.Has("r"), false)
	if err != nil {
		return c.Errorf("-e expression #1: %v", err)
	}
	process := func(lines []string, emit func(string)) {
		var hold string
		quit := false
		for idx := 0; idx < len(lines) && !quit; idx++ {
			line := lines[idx]
			last := idx == len(lines)-1
			deleted := false
			var appends []string
			for _, cmd := range cmds {
				if !cmd.matches(line, idx+1, last) {
					continue
				}
				switch cmd.op {
				case 's':
					count := 0
					done := false
					out := cmd.re.ReplaceAllStringFunc(line, func(m string) string {
						count++
						if done || (cmd.nth > 0 && count != cmd.nth) {
							return m
						}
						if !cmd.global {
							done = true
						}
						sub := cmd.re.FindStringSubmatchIndex(m)
						var dst []byte
						return string(cmd.re.ExpandString(dst, cmd.repl, m, sub))
					})
					if out != line {
						line = out
						if cmd.print {
							emit(line)
						}
					}
				case 'd':
					deleted = true
				case 'p':
					emit(line)
				case 'q':
					quit = true
				case '=':
					emit(strconv.Itoa(idx + 1))
				case 'y':
					line = strings.Map(func(r rune) rune {
						if t, ok := cmd.ytab[r]; ok {
							return t
						}
						return r
					}, line)
				case 'a':
					appends = append(appends, cmd.text)
				case 'i':
					emit(cmd.text)
				case 'c':
					line = cmd.text
				case 'h':
					hold = line
				case 'H':
					hold += "\n" + line
				case 'g':
					line = hold
				case 'G':
					line += "\n" + hold
				case 'x':
					line, hold = hold, line
				case 'n':
					if !o.Has("n") {
						emit(line)
					}
					idx++
					if idx < len(lines) {
						line = lines[idx]
					}
				}
				if deleted || quit {
					break
				}
			}
			if !deleted && !o.Has("n") {
				emit(line)
			}
			for _, t := range appends {
				emit(t)
			}
		}
	}
	if o.Has("i") {
		st := 0
		for _, f := range args {
			data, err := os.ReadFile(f)
			if err != nil {
				fmt.Fprintf(c.Err, "sed: can't read %s: %s\n", f, errText(err))
				st = 2
				continue
			}
			var out []string
			process(splitLines(string(data)), func(s string) { out = append(out, s) })
			text := strings.Join(out, "\n")
			if len(out) > 0 {
				text += "\n"
			}
			os.WriteFile(f, []byte(text), 0o644)
		}
		return st
	}
	ins, st := c.Inputs(args)
	for _, in := range ins {
		process(in.Lines, func(s string) { c.Emit(s) })
	}
	return st
}

// ---- cut

func parseRanges(spec string) (func(i int) bool, error) {
	type rng struct{ lo, hi int }
	var rs []rng
	for _, part := range strings.Split(spec, ",") {
		lo, hi := 1, 1<<30
		if i := strings.Index(part, "-"); i >= 0 {
			if part[:i] != "" {
				v, err := strconv.Atoi(part[:i])
				if err != nil {
					return nil, fmt.Errorf("invalid field value '%s'", part)
				}
				lo = v
			}
			if part[i+1:] != "" {
				v, err := strconv.Atoi(part[i+1:])
				if err != nil {
					return nil, fmt.Errorf("invalid field value '%s'", part)
				}
				hi = v
			}
		} else {
			v, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("invalid field value '%s'", part)
			}
			lo, hi = v, v
		}
		rs = append(rs, rng{lo, hi})
	}
	return func(i int) bool {
		for _, r := range rs {
			if i >= r.lo && i <= r.hi {
				return true
			}
		}
		return false
	}, nil
}

func biCut(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-d,--delimiter= -f,--fields= -c,--characters= -b,--bytes= -s,--only-delimited --complement --output-delimiter=", false)
	if !ok {
		return 2
	}
	delim := o.Val("d", "\t")
	outDelim := o.Val("output-delimiter", delim)
	ins, st := c.Inputs(o.Args)
	if o.HasVal("f") {
		sel, err := parseRanges(o.Val("f", ""))
		if err != nil {
			return c.Errorf("%v", err)
		}
		for _, in := range ins {
			for _, l := range in.Lines {
				if !strings.Contains(l, delim) {
					if !o.Has("s") {
						c.Emit(l)
					}
					continue
				}
				var out []string
				for i, f := range strings.Split(l, delim) {
					if sel(i+1) != o.Has("complement") {
						out = append(out, f)
					}
				}
				c.Emit(strings.Join(out, outDelim))
			}
		}
		return st
	}
	spec := o.Val("c", o.Val("b", ""))
	if spec == "" {
		return c.Errorf("you must specify a list of bytes, characters, or fields")
	}
	sel, err := parseRanges(spec)
	if err != nil {
		return c.Errorf("%v", err)
	}
	for _, in := range ins {
		for _, l := range in.Lines {
			var sb strings.Builder
			for i, r := range []rune(l) {
				if sel(i+1) != o.Has("complement") {
					sb.WriteRune(r)
				}
			}
			c.Emit(sb.String())
		}
	}
	return st
}

// ---- sort

type sortKey struct {
	start, end int
	num, rev   bool
	fold, hum  bool
	ver        bool
	ignoreBl   bool
}

var leadNumRe = regexp.MustCompile(`^\s*[-+]?(\d+\.?\d*|\.\d+)`)

func sortNumVal(s string) float64 {
	m := leadNumRe.FindString(s)
	if m == "" {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(m), 64)
	return f
}

func humanVal(s string) float64 {
	s = strings.TrimSpace(s)
	f := sortNumVal(s)
	m := leadNumRe.FindString(s)
	rest := strings.TrimSpace(s[len(m):])
	if rest != "" {
		switch strings.ToUpper(rest[:1]) {
		case "K":
			f *= 1 << 10
		case "M":
			f *= 1 << 20
		case "G":
			f *= 1 << 30
		case "T":
			f *= 1 << 40
		}
	}
	return f
}

var chunkRe = regexp.MustCompile(`\d+|\D+`)

func versionCmp(a, b string) int {
	ca, cb := chunkRe.FindAllString(a, -1), chunkRe.FindAllString(b, -1)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		x, y := ca[i], cb[i]
		if x[0] >= '0' && x[0] <= '9' && y[0] >= '0' && y[0] <= '9' {
			nx, _ := strconv.ParseInt(x, 10, 64)
			ny, _ := strconv.ParseInt(y, 10, 64)
			if nx != ny {
				if nx < ny {
					return -1
				}
				return 1
			}
		} else if x != y {
			return strings.Compare(x, y)
		}
	}
	return len(ca) - len(cb)
}

func parseSortKey(spec string) sortKey {
	k := sortKey{start: 1}
	i := 0
	readNum := func() int {
		j := i
		for j < len(spec) && spec[j] >= '0' && spec[j] <= '9' {
			j++
		}
		v, _ := strconv.Atoi(spec[i:j])
		i = j
		return v
	}
	k.start = readNum()
	flags := func() {
		for i < len(spec) && spec[i] != ',' {
			switch spec[i] {
			case 'n':
				k.num = true
			case 'r':
				k.rev = true
			case 'f':
				k.fold = true
			case 'h':
				k.hum = true
			case 'V':
				k.ver = true
			case 'b':
				k.ignoreBl = true
			}
			i++
		}
	}
	flags()
	if i < len(spec) && spec[i] == ',' {
		i++
		k.end = readNum()
		flags()
	}
	return k
}

func biSort(c *Ctx, a []any) int {
	if c.HasIn && len(c.In) > 0 {
		if _, isRec := c.In[0].(*Record); isRec {
			return biSortObject(c, a)
		}
	}
	o, ok := c.opts(a, "-r,--reverse -n,--numeric-sort -u,--unique -f,--ignore-case -b,--ignore-leading-blanks -h,--human-numeric-sort -V,--version-sort -t,--field-separator= -k,--key= -o,--output= -c,--check -s,--stable -R,--random-sort -m -z -d -M", false)
	if !ok {
		return 2
	}
	ins, st := c.Inputs(o.Args)
	var lines []string
	for _, in := range ins {
		lines = append(lines, in.Lines...)
	}
	var keys []sortKey
	for _, k := range o.V["k"] {
		keys = append(keys, parseSortKey(k))
	}
	global := sortKey{num: o.Has("n"), rev: o.Has("r"), fold: o.Has("f"), hum: o.Has("h"), ver: o.Has("V")}
	sep := o.Val("t", "")
	field := func(line string, k sortKey) string {
		var fields []string
		if sep != "" {
			fields = strings.Split(line, sep)
		} else {
			fields = splitBlankFields(line)
		}
		if k.start < 1 {
			return line
		}
		if k.start > len(fields) {
			return ""
		}
		end := k.end
		if end == 0 || end > len(fields) {
			end = len(fields)
			if k.end == 0 {
				end = len(fields)
			}
		}
		join := sep
		if join == "" {
			join = ""
		}
		out := strings.Join(fields[k.start-1:end], join)
		if sep == "" && k.ignoreBl {
			out = strings.TrimLeft(out, " \t")
		}
		return out
	}
	cmpOne := func(x, y string, k sortKey) int {
		var r int
		switch {
		case k.hum:
			r = cmpFloat(humanVal(x), humanVal(y))
		case k.num:
			r = cmpFloat(sortNumVal(x), sortNumVal(y))
		case k.ver:
			r = versionCmp(x, y)
		default:
			if k.fold {
				x, y = strings.ToLower(x), strings.ToLower(y)
			}
			if o.Has("b") || k.ignoreBl {
				x, y = strings.TrimLeft(x, " \t"), strings.TrimLeft(y, " \t")
			}
			r = strings.Compare(x, y)
		}
		if k.rev {
			r = -r
		}
		return r
	}
	less := func(x, y string) int {
		if len(keys) == 0 {
			return cmpOne(x, y, global)
		}
		for _, k := range keys {
			kk := k
			kk.num = k.num || global.num && !k.fold
			kk.rev = k.rev || global.rev
			kk.fold = k.fold || global.fold
			kk.hum = k.hum || global.hum
			kk.ver = k.ver || global.ver
			if r := cmpOne(field(x, k), field(y, k), kk); r != 0 {
				return r
			}
		}
		if !o.Has("s") {
			r := strings.Compare(x, y)
			if global.rev {
				r = -r
			}
			return r
		}
		return 0
	}
	if o.Has("c") {
		for i := 1; i < len(lines); i++ {
			if less(lines[i-1], lines[i]) > 0 {
				fmt.Fprintf(c.Err, "sort: -:%d: disorder: %s\n", i+1, lines[i])
				return 1
			}
		}
		return 0
	}
	sort.SliceStable(lines, func(i, j int) bool { return less(lines[i], lines[j]) < 0 })
	if o.Has("R") {
		for i := range lines {
			j := int(randInt() % int64(i+1))
			lines[i], lines[j] = lines[j], lines[i]
		}
	}
	if o.Has("u") {
		var out []string
		for i, l := range lines {
			if i == 0 || less(lines[i-1], l) != 0 {
				out = append(out, l)
			}
		}
		lines = out
	}
	if o.HasVal("o") {
		os.WriteFile(o.Val("o", ""), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		return st
	}
	for _, l := range lines {
		c.Emit(l)
	}
	return st
}

func splitBlankFields(s string) []string {
	// like sort's default: fields are separated by blank->nonblank transitions, whitespace kept with the next field
	var out []string
	start := 0
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		out = append(out, s[start:i])
		start = i
	}
	return out
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

var randState int64 = 88172645463325252

func randInt() int64 {
	randState ^= randState << 13
	randState ^= randState >> 7
	randState ^= randState << 17
	if randState < 0 {
		return -randState
	}
	return randState
}

// ---- uniq / wc / tr / tee / xargs

func biUniq(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-c,--count -d,--repeated -u,--unique -i,--ignore-case -f= -s= -w=", false)
	if !ok {
		return 2
	}
	var files []string
	if len(o.Args) > 0 {
		files = o.Args[:1]
	}
	ins, st := c.Inputs(files)
	key := func(s string) string {
		if o.Has("i") {
			return strings.ToLower(s)
		}
		return s
	}
	for _, in := range ins {
		i := 0
		for i < len(in.Lines) {
			j := i + 1
			for j < len(in.Lines) && key(in.Lines[j]) == key(in.Lines[i]) {
				j++
			}
			n := j - i
			if (!o.Has("d") || n > 1) && (!o.Has("u") || n == 1) {
				if o.Has("c") {
					c.Emitf("%7d %s", n, in.Lines[i])
				} else {
					c.Emit(in.Lines[i])
				}
			}
			i = j
		}
	}
	return st
}

func biWc(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-l,--lines -w,--words -c,--bytes -m,--chars -L,--max-line-length", false)
	if !ok {
		return 2
	}
	showAll := !o.Has("l") && !o.Has("w") && !o.Has("c") && !o.Has("m") && !o.Has("L")
	type counts struct {
		name              string
		l, w, b, ch, maxl int
	}
	var rows []counts
	var total counts
	var ins []Input
	st := 0
	if len(o.Args) == 0 {
		var text string
		if c.HasIn {
			text = strings.Join(valuesToLines(c.In), "\n")
			if len(c.In) > 0 {
				text += "\n"
			}
		} else {
			var buf bytes.Buffer
			buf.ReadFrom(c.stdin())
			text = buf.String()
		}
		ins = []Input{{Name: "", Lines: []string{text}}}
	} else {
		for _, f := range o.Args {
			data, err := os.ReadFile(f)
			if err != nil {
				fmt.Fprintf(c.Err, "wc: %s: %s\n", f, errText(err))
				st = 1
				continue
			}
			ins = append(ins, Input{Name: f, Lines: []string{string(data)}})
		}
	}
	for _, in := range ins {
		text := in.Lines[0]
		cn := counts{name: in.Name, l: strings.Count(text, "\n"), w: len(strings.Fields(text)), b: len(text), ch: utf8.RuneCountInString(text)}
		for _, ln := range strings.Split(text, "\n") {
			cn.maxl = max(cn.maxl, utf8.RuneCountInString(ln))
		}
		rows = append(rows, cn)
		total.l += cn.l
		total.w += cn.w
		total.b += cn.b
		total.ch += cn.ch
		total.maxl = max(total.maxl, cn.maxl)
	}
	if len(rows) > 1 {
		total.name = "total"
		rows = append(rows, total)
	}
	width := 1
	multi := len(rows) > 1
	for _, r := range rows {
		var shown []int
		if showAll || o.Has("l") {
			shown = append(shown, r.l)
		}
		if showAll || o.Has("w") {
			shown = append(shown, r.w)
		}
		if showAll || o.Has("c") {
			shown = append(shown, r.b)
		}
		if o.Has("m") {
			shown = append(shown, r.ch)
		}
		if o.Has("L") {
			shown = append(shown, r.maxl)
		}
		if len(shown) > 1 || multi {
			for _, v := range shown {
				width = max(width, len(strconv.Itoa(v)))
			}
		}
	}
	for _, r := range rows {
		var parts []string
		add := func(v int) { parts = append(parts, fmt.Sprintf("%*d", width, v)) }
		if showAll || o.Has("l") {
			add(r.l)
		}
		if showAll || o.Has("w") {
			add(r.w)
		}
		if showAll || o.Has("c") {
			add(r.b)
		}
		if o.Has("m") {
			add(r.ch)
		}
		if o.Has("L") {
			add(r.maxl)
		}
		line := strings.Join(parts, " ")
		if r.name != "" {
			line += " " + r.name
		}
		c.Emit(line)
	}
	return st
}

var trClasses = map[string]string{
	"alpha": "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", "digit": "0123456789",
	"upper": "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "lower": "abcdefghijklmnopqrstuvwxyz",
	"alnum": "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", "space": " \t\n\r\v\f",
	"blank": " \t", "punct": "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", "xdigit": "0123456789abcdefABCDEF",
}

func expandTrSet(s string) []rune {
	s, _ = unescape(s)
	for name, set := range trClasses {
		s = strings.ReplaceAll(s, "[:"+name+":]", set)
	}
	r := []rune(s)
	var out []rune
	for i := 0; i < len(r); i++ {
		if i+2 < len(r) && r[i+1] == '-' {
			for ch := r[i]; ch <= r[i+2]; ch++ {
				out = append(out, ch)
			}
			i += 2
			continue
		}
		out = append(out, r[i])
	}
	return out
}

func biTr(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-d,--delete -s,--squeeze-repeats -c,-C,--complement -t,--truncate-set1", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("missing operand")
	}
	set1 := expandTrSet(o.Args[0])
	var set2 []rune
	if len(o.Args) > 1 {
		set2 = expandTrSet(o.Args[1])
	}
	if !o.Has("d") && len(set2) == 0 && !o.Has("s") {
		return c.Errorf("missing operand after '%s'", o.Args[0])
	}
	in1 := func(r rune) bool {
		found := false
		for _, x := range set1 {
			if x == r {
				found = true
				break
			}
		}
		return found != o.Has("c")
	}
	lines := c.Lines()
	text := strings.Join(lines, "\n")
	if len(lines) > 0 {
		text += "\n"
	}
	var sb strings.Builder
	var last rune = -1
	for _, r := range text {
		if o.Has("d") && in1(r) {
			continue
		}
		if len(set2) > 0 && !o.Has("d") && in1(r) {
			if o.Has("c") {
				r = set2[len(set2)-1]
			} else {
				idx := 0
				for i, x := range set1 {
					if x == r {
						idx = i
						break
					}
				}
				if idx >= len(set2) {
					idx = len(set2) - 1
				}
				r = set2[idx]
			}
		}
		if o.Has("s") && r == last && (in1(r) || contains(set2, r)) {
			continue
		}
		sb.WriteRune(r)
		last = r
	}
	fmt.Fprint(c.Writer(), sb.String())
	return 0
}

func contains(set []rune, r rune) bool {
	for _, x := range set {
		if x == r {
			return true
		}
	}
	return false
}

func biTee(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-a,--append -i", false)
	if !ok {
		return 2
	}
	var files []*os.File
	for _, f := range o.Args {
		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if o.Has("a") {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		fh, err := os.OpenFile(f, flag, 0o644)
		if err != nil {
			fmt.Fprintf(c.Err, "tee: %s: %s\n", f, errText(err))
			continue
		}
		files = append(files, fh)
	}
	vals := c.In
	if !c.HasIn {
		for _, l := range c.Lines() {
			vals = append(vals, l)
		}
	}
	for _, v := range vals {
		for _, fh := range files {
			fmt.Fprintln(fh, ToStr(v))
		}
		c.Emit(v)
	}
	for _, fh := range files {
		fh.Close()
	}
	return 0
}

func splitXargs(s string) []string {
	var out []string
	var cur strings.Builder
	in := false
	var q byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case q != 0:
			if ch == q {
				q = 0
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			q = ch
			in = true
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			if in || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(ch)
			in = true
		}
	}
	if in || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func biXargs(c *Ctx, a []any) int {
	// manual option parsing: options end at the first non-option (the command)
	n := 0
	repl := ""
	null := false
	delim := ""
	trace := false
	noRunEmpty := false
	i := 0
loop:
	for ; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case s == "-n" && i+1 < len(a):
			i++
			n = int(ToInt(a[i]))
		case strings.HasPrefix(s, "-n") && len(s) > 2 && isDigit(s[2]):
			n, _ = strconv.Atoi(s[2:])
		case s == "-I" && i+1 < len(a):
			i++
			repl = ToStr(a[i])
		case strings.HasPrefix(s, "-I") && len(s) > 2:
			repl = s[2:]
		case s == "-i":
			repl = "{}"
		case s == "-0" || s == "--null":
			null = true
		case s == "-d" && i+1 < len(a):
			i++
			delim, _ = unescape(ToStr(a[i]))
		case s == "-t" || s == "--verbose":
			trace = true
		case s == "-r" || s == "--no-run-if-empty":
			noRunEmpty = true
		case s == "-P" && i+1 < len(a):
			i++
		case s == "-L" && i+1 < len(a):
			i++
			n = int(ToInt(a[i]))
		default:
			break loop
		}
	}
	cmdArgs := a[i:]
	if len(cmdArgs) == 0 {
		cmdArgs = []any{"echo"}
	}
	var items []string
	if null || delim != "" {
		d := "\x00"
		if delim != "" {
			d = delim
		}
		text := strings.Join(c.Lines(), "\n")
		for _, s := range strings.Split(text, d) {
			if s != "" {
				items = append(items, strings.TrimSuffix(s, "\n"))
			}
		}
	} else if repl != "" {
		items = c.Lines()
	} else {
		items = splitXargs(strings.Join(c.Lines(), "\n"))
	}
	if len(items) == 0 && noRunEmpty {
		return 0
	}
	run := func(extra []string) int {
		var args []any
		if repl != "" {
			for _, t := range cmdArgs {
				args = append(args, strings.ReplaceAll(ToStr(t), repl, strings.Join(extra, " ")))
			}
		} else {
			args = append(args, cmdArgs...)
			for _, e := range extra {
				args = append(args, e)
			}
		}
		if trace {
			fmt.Fprintln(c.Err, strings.Join(strs(args), " "))
		}
		cc := *c
		cc.HasIn, cc.In = false, nil
		cc.Stdin = strings.NewReader("")
		return c.Sh.dispatch(&cc, ToStr(args[0]), args[1:])
	}
	status := 0
	switch {
	case repl != "":
		for _, it := range items {
			if st := run([]string{it}); st != 0 {
				status = 123
			}
		}
	case n > 0:
		for k := 0; k < len(items); k += n {
			if st := run(items[k:min(k+n, len(items))]); st != 0 {
				status = 123
			}
		}
	default:
		if st := run(items); st != 0 {
			status = 123
		}
	}
	return status
}

// ---- comm / paste

func biComm(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-1 -2 -3", false)
	if !ok {
		return 2
	}
	if len(o.Args) != 2 {
		return c.Errorf("usage: comm [-123] FILE1 FILE2")
	}
	ins, st := c.Inputs(o.Args)
	if len(ins) != 2 {
		return 1
	}
	x, y := ins[0].Lines, ins[1].Lines
	i, j := 0, 0
	out := func(col int, s string) {
		if o.Has(strconv.Itoa(col)) {
			return
		}
		prefix := ""
		for k := 1; k < col; k++ {
			if !o.Has(strconv.Itoa(k)) {
				prefix += "\t"
			}
		}
		c.Emit(prefix + s)
	}
	for i < len(x) || j < len(y) {
		switch {
		case j >= len(y) || (i < len(x) && x[i] < y[j]):
			out(1, x[i])
			i++
		case i >= len(x) || y[j] < x[i]:
			out(2, y[j])
			j++
		default:
			out(3, x[i])
			i++
			j++
		}
	}
	return st
}

func biPaste(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-d,--delimiters= -s,--serial", false)
	if !ok {
		return 2
	}
	delims := []rune(o.Val("d", "\t"))
	ins, st := c.Inputs(o.Args)
	dl := func(i int) string { return string(delims[i%len(delims)]) }
	if o.Has("s") {
		for _, in := range ins {
			var sb strings.Builder
			for i, l := range in.Lines {
				if i > 0 {
					sb.WriteString(dl(i - 1))
				}
				sb.WriteString(l)
			}
			c.Emit(sb.String())
		}
		return st
	}
	maxL := 0
	for _, in := range ins {
		maxL = max(maxL, len(in.Lines))
	}
	for r := 0; r < maxL; r++ {
		var sb strings.Builder
		for k, in := range ins {
			if k > 0 {
				sb.WriteString(dl(k - 1))
			}
			if r < len(in.Lines) {
				sb.WriteString(in.Lines[r])
			}
		}
		c.Emit(sb.String())
	}
	return st
}

// ---- expr

func biExpr(c *Ctx, a []any) int {
	args := strs(a)
	if len(args) == 0 {
		return c.Errorf("missing operand")
	}
	if args[0] == "length" && len(args) == 2 {
		c.Emit(utf8.RuneCountInString(args[1]))
		return 0
	}
	if args[0] == "substr" && len(args) == 4 {
		r := []rune(args[1])
		pos, ln := int(ToInt(args[2])), int(ToInt(args[3]))
		if pos < 1 || pos > len(r) {
			c.Emit("")
			return 1
		}
		end := min(pos-1+ln, len(r))
		c.Emit(string(r[pos-1 : end]))
		return 0
	}
	pos := 0
	var parseOrE func() any
	var parseTerm func() any
	parseTerm = func() any {
		if pos >= len(args) {
			return ""
		}
		v := args[pos]
		pos++
		if v == "(" {
			r := parseOrE()
			if pos < len(args) && args[pos] == ")" {
				pos++
			}
			return r
		}
		if n, ok := ToNum(v); ok && v != "" {
			return n
		}
		return v
	}
	var parseMulE, parseAddE, parseCmpE, parseAndE func() any
	parseMulE = func() any {
		l := parseTerm()
		for pos < len(args) && (args[pos] == "*" || args[pos] == "/" || args[pos] == "%") {
			op := args[pos][0]
			pos++
			r := parseTerm()
			l = arith(op, l, r)
		}
		return l
	}
	parseAddE = func() any {
		l := parseMulE()
		for pos < len(args) && (args[pos] == "+" || args[pos] == "-") {
			op := args[pos][0]
			pos++
			r := parseMulE()
			l = arith(op, l, r)
		}
		return l
	}
	parseCmpE = func() any {
		l := parseAddE()
		for pos < len(args) {
			var op string
			switch args[pos] {
			case "=", "==":
				op = "eq"
			case "!=":
				op = "ne"
			case "<":
				op = "lt"
			case "<=":
				op = "le"
			case ">":
				op = "gt"
			case ">=":
				op = "ge"
			case ":":
				pos++
				pat := ToStr(parseAddE())
				re, err := regexp.Compile("^" + breToGo(pat))
				if err != nil {
					return ""
				}
				m := re.FindStringSubmatch(ToStr(l))
				switch {
				case m == nil:
					l = int64(0)
				case len(m) > 1:
					l = m[1]
				default:
					l = int64(len(m[0]))
				}
				continue
			default:
				return l
			}
			pos++
			r := parseAddE()
			if cmpTest(op, l, r, false) {
				l = int64(1)
			} else {
				l = int64(0)
			}
		}
		return l
	}
	parseAndE = func() any {
		l := parseCmpE()
		for pos < len(args) && args[pos] == "&" {
			pos++
			r := parseCmpE()
			if ToBool(l) && ToBool(r) && ToStr(l) != "0" && ToStr(l) != "" {
				continue
			}
			l = int64(0)
		}
		return l
	}
	parseOrE = func() any {
		l := parseAndE()
		for pos < len(args) && args[pos] == "|" {
			pos++
			r := parseAndE()
			if ToStr(l) == "" || ToStr(l) == "0" {
				l = r
			}
		}
		return l
	}
	var result any
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				if t, ok := r.(throwSig); ok {
					err = fmt.Errorf("%s", ToStr(t.val))
					return
				}
				panic(r)
			}
		}()
		result = parseOrE()
		return nil
	}()
	if err != nil {
		return c.Errorf("%v", err)
	}
	c.Emit(result)
	if s := ToStr(result); s == "" || s == "0" {
		return 1
	}
	return 0
}
