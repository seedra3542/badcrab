package shell

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

func init() {
	reg("ls", "ls [-alhRdtSrF1] [path...]", "List directory contents.", biLs)
	regAlias([]string{"dir", "get-childitem", "gci"}, "ls")
	reg("cat", "cat [-nbsE] [file...]", "Concatenate files to output.", biCat)
	regAlias([]string{"get-content", "gc", "type-file"}, "cat")
	reg("tac", "tac [file...]", "Print lines in reverse order.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "", false)
		if !ok {
			return 2
		}
		ins, st := c.Inputs(o.Args)
		for _, in := range ins {
			for i := len(in.Lines) - 1; i >= 0; i-- {
				c.Emit(in.Lines[i])
			}
		}
		return st
	})
	reg("head", "head [-n N | -N] [-c N] [file...]", "Output the first lines of files.", biHead)
	reg("tail", "tail [-n N | -N] [-f] [file...]", "Output the last lines of files.", biTail)
	reg("mkdir", "mkdir [-pv] [-m mode] dir...", "Create directories.", biMkdir)
	regAlias([]string{"md"}, "mkdir")
	reg("rmdir", "rmdir [-p] dir...", "Remove empty directories.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-p,--parents -v", false)
		if !ok {
			return 2
		}
		st := 0
		for _, d := range o.Args {
			if err := os.Remove(d); err != nil {
				fmt.Fprintf(c.Err, "rmdir: failed to remove '%s': %s\n", d, errText(err))
				st = 1
			}
		}
		return st
	})
	reg("rm", "rm [-rfvdi] file...", "Remove files or directories.", biRm)
	regAlias([]string{"del", "erase", "remove-item", "ri"}, "rm")
	reg("cp", "cp [-rRfvnpau] source... dest", "Copy files and directories.", biCp)
	regAlias([]string{"copy", "copy-item", "cpi"}, "cp")
	reg("mv", "mv [-fvn] source... dest", "Move or rename files.", biMv)
	regAlias([]string{"move", "move-item", "mi", "ren", "rename"}, "mv")
	reg("touch", "touch [-c] file...", "Create files or update timestamps.", biTouch)
	reg("ln", "ln [-sfv] target link", "Make links between files.", biLn)
	reg("stat", "stat file...", "Display file status.", biStat)
	reg("find", "find [path...] [expression]", "Search for files in a directory hierarchy.", biFind)
	reg("tree", "tree [-adfL N] [dir]", "List directory contents as a tree.", biTree)
	reg("du", "du [-hsacL] [-d N] [path...]", "Estimate file space usage.", biDu)
	reg("basename", "basename NAME [SUFFIX]", "Strip directory and suffix from a path.", func(c *Ctx, a []any) int {
		if len(a) == 0 {
			return c.Errorf("missing operand")
		}
		s := strings.TrimRight(ToStr(a[0]), "/\\")
		b := filepath.Base(filepath.FromSlash(strings.ReplaceAll(s, "\\", "/")))
		if len(a) > 1 {
			b = strings.TrimSuffix(b, ToStr(a[1]))
		}
		c.Emit(b)
		return 0
	})
	reg("dirname", "dirname NAME...", "Strip the last component from a path.", func(c *Ctx, a []any) int {
		for _, s := range strs(a) {
			c.Emit(filepath.ToSlash(filepath.Dir(s)))
		}
		return 0
	})
	reg("realpath", "realpath path...", "Print the resolved absolute path.", func(c *Ctx, a []any) int {
		st := 0
		for _, s := range strs(a) {
			if strings.HasPrefix(s, "-") {
				continue
			}
			p, err := filepath.Abs(s)
			if err == nil {
				if r, e := filepath.EvalSymlinks(p); e == nil {
					p = r
				}
			}
			if err != nil {
				st = c.Errorf("%s: %s", s, errText(err))
				continue
			}
			c.Emit(p)
		}
		return st
	})
	regAlias([]string{"resolve-path"}, "realpath")
	reg("readlink", "readlink [-f] link...", "Print the target of a symbolic link.", func(c *Ctx, a []any) int {
		o, _ := parseOpts(a, "-f -e -m -n", false)
		st := 0
		for _, s := range o.Args {
			if o.Has("f") || o.Has("e") || o.Has("m") {
				p, err := filepath.EvalSymlinks(s)
				if err == nil {
					p, _ = filepath.Abs(p)
					c.Emit(p)
					continue
				}
			}
			t, err := os.Readlink(s)
			if err != nil {
				st = 1
				continue
			}
			c.Emit(t)
		}
		return st
	})
	reg("chmod", "chmod [-R] MODE file...", "Change file mode bits.", biChmod)
	reg("chown", "chown [-R] owner[:group] file...", "Change file owner (no-op on Windows).", func(c *Ctx, a []any) int { return 0 })
	regAlias([]string{"chgrp"}, "chown")
	reg("mktemp", "mktemp [-d] [-p dir] [template]", "Create a temporary file or directory.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-d,--directory -p,--tmpdir= -u -q", false)
		if !ok {
			return 2
		}
		dir := o.Val("p", os.TempDir())
		pat := "tmp.*"
		if len(o.Args) > 0 {
			pat = strings.Replace(o.Args[0], "XXXXXX", "*", 1)
			if strings.Contains(pat, "/") {
				dir, pat = filepath.Split(pat)
			}
		}
		if o.Has("d") {
			p, err := os.MkdirTemp(dir, pat)
			if err != nil {
				return c.Errorf("%v", err)
			}
			c.Emit(p)
			return 0
		}
		f, err := os.CreateTemp(dir, pat)
		if err != nil {
			return c.Errorf("%v", err)
		}
		f.Close()
		c.Emit(f.Name())
		return 0
	})
	reg("file", "file path...", "Determine file type.", biFile)
	reg("truncate", "truncate -s SIZE file...", "Shrink or extend a file.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-s,--size=", false)
		if !ok {
			return 2
		}
		n := parseSize(o.Val("s", "0"))
		for _, f := range o.Args {
			if err := os.Truncate(f, n); err != nil {
				fh, e2 := os.Create(f)
				if e2 != nil {
					return c.Errorf("%s: %s", f, errText(err))
				}
				fh.Truncate(n)
				fh.Close()
			}
		}
		return 0
	})
	reg("test-path", "test-path path", "True if the path exists.", func(c *Ctx, a []any) int {
		ok := len(a) > 0
		for _, p := range strs(a) {
			if strings.HasPrefix(p, "-") {
				continue
			}
			if _, err := os.Stat(p); err != nil {
				ok = false
			}
		}
		c.Emit(ok)
		if ok {
			return 0
		}
		return 1
	})
	reg("new-item", "new-item [-ItemType Directory] path", "Create a file or directory.", func(c *Ctx, a []any) int {
		dir := false
		var paths []string
		for i := 0; i < len(a); i++ {
			s := ToStr(a[i])
			switch strings.ToLower(s) {
			case "-itemtype", "-type":
				if i+1 < len(a) {
					i++
					dir = strings.HasPrefix(strings.ToLower(ToStr(a[i])), "d")
				}
			case "-force":
			default:
				paths = append(paths, s)
			}
		}
		for _, p := range paths {
			var err error
			if dir {
				err = os.MkdirAll(p, 0o755)
			} else {
				var f *os.File
				f, err = os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o644)
				if err == nil {
					f.Close()
				}
			}
			if err != nil {
				return c.Errorf("%s: %s", p, errText(err))
			}
		}
		return 0
	})
}

func parseSize(s string) int64 {
	mult := int64(1)
	if s == "" {
		return 0
	}
	switch strings.ToUpper(s[len(s)-1:]) {
	case "K":
		mult = 1 << 10
	case "M":
		mult = 1 << 20
	case "G":
		mult = 1 << 30
	case "T":
		mult = 1 << 40
	}
	if mult > 1 {
		s = s[:len(s)-1]
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n * mult
}

func humanSize(n int64) string {
	units := []string{"B", "K", "M", "G", "T", "P"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatInt(n, 10)
	}
	if f < 10 {
		return fmt.Sprintf("%.1f%s", f, units[i])
	}
	return fmt.Sprintf("%.0f%s", f, units[i])
}

// ---- ls

type lsEntry struct {
	name string
	path string
	fi   os.FileInfo
	link string
}

const (
	cDir  = "\x1b[1;34m"
	cLink = "\x1b[1;36m"
	cExe  = "\x1b[1;32m"
)

func biLs(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-a,--all -A,--almost-all -l -h,--human-readable -R,--recursive -d,--directory -t -S -r,--reverse -F,--classify -1 -C -U -G --color= -i -s -p -L,--dereference -g -o", false)
	if !ok {
		return 2
	}
	paths := o.Args
	if len(paths) == 0 {
		paths = []string{"."}
	}
	long := o.Has("l") || o.Has("g") || o.Has("o")
	st := 0
	var dirs []string
	var files []lsEntry
	for _, p := range paths {
		var fi os.FileInfo
		var err error
		if o.Has("L") {
			fi, err = os.Stat(p)
		} else {
			fi, err = os.Lstat(p)
		}
		if err != nil {
			fmt.Fprintf(c.Err, "ls: cannot access '%s': %s\n", p, errText(err))
			st = 2
			continue
		}
		if fi.IsDir() && !o.Has("d") {
			dirs = append(dirs, p)
		} else {
			files = append(files, mkEntry(p, p, fi))
		}
	}
	if len(files) > 0 {
		lsSort(files, o)
		lsEmit(c, files, o, long)
	}
	multi := len(paths) > 1 || o.Has("R")
	first := len(files) == 0
	var walk func(dir string, header bool)
	walk = func(dir string, header bool) {
		c.Sh.checkInterrupt()
		ents, err := os.ReadDir(dir)
		if err != nil {
			fmt.Fprintf(c.Err, "ls: cannot open directory '%s': %s\n", dir, errText(err))
			st = 2
			return
		}
		if multi || header {
			if !first {
				c.Emit("")
			}
			c.Emit(dir + ":")
		}
		first = false
		var list []lsEntry
		if o.Has("a") {
			for _, n := range []string{".", ".."} {
				if fi, err := os.Stat(filepath.Join(dir, n)); err == nil {
					list = append(list, mkEntry(n, filepath.Join(dir, n), fi))
				}
			}
		}
		var subdirs []string
		for _, e := range ents {
			n := e.Name()
			if strings.HasPrefix(n, ".") && !o.Has("a") && !o.Has("A") {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			full := filepath.Join(dir, n)
			if o.Has("L") {
				if f2, err := os.Stat(full); err == nil {
					fi = f2
				}
			}
			list = append(list, mkEntry(n, full, fi))
			if fi.IsDir() {
				subdirs = append(subdirs, full)
			}
		}
		lsSort(list, o)
		lsEmit(c, list, o, long)
		if o.Has("R") {
			sort.Strings(subdirs)
			for _, d := range subdirs {
				walk(d, true)
			}
		}
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		walk(d, false)
	}
	return st
}

func mkEntry(name, path string, fi os.FileInfo) lsEntry {
	e := lsEntry{name: name, path: path, fi: fi}
	if fi.Mode()&os.ModeSymlink != 0 {
		e.link, _ = os.Readlink(path)
	}
	return e
}

func lsSort(l []lsEntry, o *Opts) {
	sort.SliceStable(l, func(i, j int) bool {
		a, b := l[i], l[j]
		switch {
		case o.Has("U"):
			return false
		case o.Has("t"):
			return a.fi.ModTime().After(b.fi.ModTime())
		case o.Has("S"):
			return a.fi.Size() > b.fi.Size()
		}
		la, lb := strings.ToLower(strings.TrimPrefix(a.name, ".")), strings.ToLower(strings.TrimPrefix(b.name, "."))
		if la == lb {
			return a.name < b.name
		}
		return la < lb
	})
	if o.Has("r") {
		for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
			l[i], l[j] = l[j], l[i]
		}
	}
}

func lsStyle(e lsEntry) string {
	m := e.fi.Mode()
	switch {
	case m&os.ModeSymlink != 0:
		return cLink
	case m.IsDir():
		return cDir
	case runtime.GOOS == "windows":
		switch strings.ToLower(filepath.Ext(e.name)) {
		case ".exe", ".bat", ".cmd", ".com", ".bc", ".ps1":
			return cExe
		}
	case m&0o111 != 0:
		return cExe
	}
	return ""
}

func lsEmit(c *Ctx, list []lsEntry, o *Opts, long bool) {
	classify := func(e lsEntry) string {
		n := e.name
		if o.Has("F") || o.Has("p") {
			m := e.fi.Mode()
			switch {
			case m&os.ModeSymlink != 0 && o.Has("F"):
				n += "@"
			case m.IsDir():
				n += "/"
			case o.Has("F") && runtime.GOOS != "windows" && m&0o111 != 0:
				n += "*"
			}
		}
		return n
	}
	sizeW := 0
	sizes := make([]string, len(list))
	for i, e := range list {
		if o.Has("h") {
			sizes[i] = humanSize(e.fi.Size())
		} else {
			sizes[i] = strconv.FormatInt(e.fi.Size(), 10)
		}
		if len(sizes[i]) > sizeW {
			sizeW = len(sizes[i])
		}
	}
	now := time.Now()
	for i, e := range list {
		r := fileInfoRecord(e.name, e.fi)
		r.Style = lsStyle(e)
		name := classify(e)
		if long {
			ts := e.fi.ModTime()
			var when string
			if now.Sub(ts) > 180*24*time.Hour || ts.After(now.Add(time.Hour)) {
				when = ts.Format("Jan _2  2006")
			} else {
				when = ts.Format("Jan _2 15:04")
			}
			if e.link != "" {
				name += " -> " + e.link
			}
			r.Plain = fmt.Sprintf("%s %*s %s %s", modeString(e.fi.Mode()), sizeW, sizes[i], when, name)
			if o.Has("i") {
				r.Plain = "0 " + r.Plain
			}
		} else {
			r.Plain = name
			r.Cols = !o.Has("1")
		}
		if long {
			// colour only the name part when printing long listings
			r.Style = ""
		}
		c.Emit(r)
	}
}

// ---- cat / head / tail

func biCat(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-n,--number -b -s -E -A -v -T", false)
	if !ok {
		return 2
	}
	files := o.Args
	if len(files) == 0 && c.HasIn {
		for _, v := range c.In {
			c.Emit(v)
		}
		return 0
	}
	if !o.Has("n") && !o.Has("b") && !o.Has("E") && !o.Has("A") && !o.Has("s") {
		if len(files) == 0 {
			io.Copy(c.Writer(), c.stdin())
			return 0
		}
		st := 0
		for _, f := range files {
			if f == "-" {
				io.Copy(c.Writer(), c.stdin())
				continue
			}
			fh, err := os.Open(f)
			if err != nil {
				fmt.Fprintf(c.Err, "cat: %s: %s\n", f, errText(err))
				st = 1
				continue
			}
			if fi, _ := fh.Stat(); fi != nil && fi.IsDir() {
				fmt.Fprintf(c.Err, "cat: %s: Is a directory\n", f)
				st = 1
				fh.Close()
				continue
			}
			io.Copy(c.Writer(), fh)
			fh.Close()
		}
		return st
	}
	ins, st := c.Inputs(files)
	n := 0
	prevBlank := false
	for _, in := range ins {
		for _, l := range in.Lines {
			if o.Has("s") {
				if l == "" && prevBlank {
					continue
				}
				prevBlank = l == ""
			}
			if o.Has("E") || o.Has("A") {
				l += "$"
			}
			if o.Has("n") || (o.Has("b") && l != "") {
				n++
				l = fmt.Sprintf("%6d\t%s", n, l)
			}
			c.Emit(l)
		}
	}
	return st
}

func biHead(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-n,--lines= -c,--bytes= -q,--quiet -v", true)
	if !ok {
		return 2
	}
	n := 10
	if o.Num != "" {
		n, _ = strconv.Atoi(o.Num)
	}
	if o.HasVal("n") {
		n, _ = strconv.Atoi(o.Val("n", "10"))
	}
	if o.HasVal("c") {
		nb := int(parseSize(o.Val("c", "0")))
		ins, st := c.Inputs(o.Args)
		for _, in := range ins {
			s := strings.Join(in.Lines, "\n")
			if len(s) > nb {
				s = s[:nb]
			}
			fmt.Fprint(c.Writer(), s)
		}
		return st
	}
	ins, st := c.Inputs(o.Args)
	for i, in := range ins {
		if len(ins) > 1 && !o.Has("q") {
			if i > 0 {
				c.Emit("")
			}
			c.Emitf("==> %s <==", in.Name)
		}
		lines := in.Lines
		if n < 0 {
			end := len(lines) + n
			if end < 0 {
				end = 0
			}
			lines = lines[:end]
		} else if n < len(lines) {
			lines = lines[:n]
		}
		for _, l := range lines {
			c.Emit(l)
		}
	}
	return st
}

func biTail(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-n,--lines= -f,--follow -F -q,--quiet -c,--bytes= -s=", true)
	if !ok {
		return 2
	}
	n := 10
	fromStart := false
	if o.Num != "" {
		n, _ = strconv.Atoi(o.Num)
	}
	if o.HasVal("n") {
		v := o.Val("n", "10")
		if strings.HasPrefix(v, "+") {
			fromStart = true
			v = v[1:]
		}
		n, _ = strconv.Atoi(strings.TrimPrefix(v, "-"))
	}
	ins, st := c.Inputs(o.Args)
	for i, in := range ins {
		if len(ins) > 1 && !o.Has("q") {
			if i > 0 {
				c.Emit("")
			}
			c.Emitf("==> %s <==", in.Name)
		}
		lines := in.Lines
		if fromStart {
			if n-1 < len(lines) {
				lines = lines[max(n-1, 0):]
			} else {
				lines = nil
			}
		} else if n < len(lines) {
			lines = lines[len(lines)-n:]
		}
		for _, l := range lines {
			c.Emit(l)
		}
	}
	if (o.Has("f") || o.Has("F")) && len(o.Args) == 1 {
		f, err := os.Open(o.Args[0])
		if err != nil {
			return 1
		}
		defer f.Close()
		pos, _ := f.Seek(0, io.SeekEnd)
		w := c.Writer()
		buf := make([]byte, 32*1024)
		for {
			c.Sh.checkInterrupt()
			fi, err := f.Stat()
			if err == nil && fi.Size() < pos {
				pos = 0
			}
			f.Seek(pos, io.SeekStart)
			for {
				k, err := f.Read(buf)
				if k > 0 {
					w.Write(buf[:k])
					pos += int64(k)
				}
				if err != nil {
					break
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return st
}

// ---- mkdir / rm / cp / mv / touch / ln

func biMkdir(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-p,--parents -v,--verbose -m,--mode=", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("missing operand")
	}
	mode := os.FileMode(0o755)
	if o.HasVal("m") {
		if m, err := strconv.ParseUint(o.Val("m", "755"), 8, 32); err == nil {
			mode = os.FileMode(m)
		}
	}
	st := 0
	for _, d := range o.Args {
		var err error
		if o.Has("p") {
			err = os.MkdirAll(d, mode)
		} else {
			err = os.Mkdir(d, mode)
		}
		if err != nil {
			fmt.Fprintf(c.Err, "mkdir: cannot create directory '%s': %s\n", d, errText(err))
			st = 1
		} else if o.Has("v") {
			c.Emitf("mkdir: created directory '%s'", d)
		}
	}
	return st
}

func isRootPath(p string) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	return filepath.Dir(abs) == abs
}

func biRm(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-r,--recursive -R -f,--force -v,--verbose -d,--dir -i -I --no-preserve-root --preserve-root", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 && !o.Has("f") {
		return c.Errorf("missing operand")
	}
	rec := o.Has("r") || o.Has("R")
	st := 0
	for _, p := range o.Args {
		matches := []string{p}
		if hasGlobMeta(p) {
			if m := globExpand(p); len(m) > 0 {
				matches = m
			}
		}
		for _, p := range matches {
			if isRootPath(p) && !o.Has("no-preserve-root") {
				fmt.Fprintf(c.Err, "rm: it is dangerous to operate recursively on '%s'\nrm: use --no-preserve-root to override this failsafe\n", p)
				st = 1
				continue
			}
			fi, err := os.Lstat(p)
			if err != nil {
				if !o.Has("f") {
					fmt.Fprintf(c.Err, "rm: cannot remove '%s': %s\n", p, errText(err))
					st = 1
				}
				continue
			}
			if fi.IsDir() && !rec {
				if o.Has("d") {
					err = os.Remove(p)
				} else {
					fmt.Fprintf(c.Err, "rm: cannot remove '%s': Is a directory\n", p)
					st = 1
					continue
				}
			} else if rec {
				err = removeAll(p)
			} else {
				err = os.Remove(p)
			}
			if err != nil {
				if !o.Has("f") {
					fmt.Fprintf(c.Err, "rm: cannot remove '%s': %s\n", p, errText(err))
					st = 1
				}
			} else if o.Has("v") {
				c.Emitf("removed '%s'", p)
			}
		}
	}
	return st
}

// removeAll deletes a tree, clearing read-only bits (needed on Windows).
func removeAll(p string) error {
	err := os.RemoveAll(p)
	if err == nil {
		return nil
	}
	filepath.WalkDir(p, func(path string, d fs.DirEntry, e error) error {
		if e == nil {
			os.Chmod(path, 0o777)
		}
		return nil
	})
	return os.RemoveAll(p)
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyTree(src, dst string, o *Opts, c *Ctx) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		os.Remove(dst)
		return os.Symlink(t, dst)
	case fi.IsDir():
		if err := os.MkdirAll(dst, fi.Mode().Perm()|0o700); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), o, c); err != nil {
				return err
			}
		}
		return nil
	}
	if o.Has("n") {
		if _, err := os.Stat(dst); err == nil {
			return nil
		}
	}
	if o.Has("u") {
		if d, err := os.Stat(dst); err == nil && !fi.ModTime().After(d.ModTime()) {
			return nil
		}
	}
	if err := copyFile(src, dst, fi.Mode()); err != nil {
		return err
	}
	if o.Has("p") || o.Has("a") {
		os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	}
	if o.Has("v") {
		c.Emitf("'%s' -> '%s'", src, dst)
	}
	return nil
}

func biCp(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-r,--recursive -R -f,--force -v,--verbose -n,--no-clobber -p -a,--archive -u,--update -i -T -t,--target-directory=", false)
	if !ok {
		return 2
	}
	o.B["r"] = o.B["r"] || o.B["R"] || o.B["a"]
	args := o.Args
	var dest string
	if o.HasVal("t") {
		dest = o.Val("t", "")
	} else {
		if len(args) < 2 {
			return c.Errorf("missing destination file operand after '%s'", strings.Join(args, " "))
		}
		dest, args = args[len(args)-1], args[:len(args)-1]
	}
	var srcs []string
	for _, s := range args {
		if hasGlobMeta(s) {
			if m := globExpand(s); len(m) > 0 {
				srcs = append(srcs, m...)
				continue
			}
		}
		srcs = append(srcs, s)
	}
	dfi, derr := os.Stat(dest)
	destIsDir := derr == nil && dfi.IsDir() && !o.Has("T")
	if len(srcs) > 1 && !destIsDir {
		return c.Errorf("target '%s' is not a directory", dest)
	}
	st := 0
	for _, s := range srcs {
		fi, err := os.Stat(s)
		if err != nil {
			fmt.Fprintf(c.Err, "cp: cannot stat '%s': %s\n", s, errText(err))
			st = 1
			continue
		}
		if fi.IsDir() && !o.Has("r") {
			fmt.Fprintf(c.Err, "cp: -r not specified; omitting directory '%s'\n", s)
			st = 1
			continue
		}
		target := dest
		if destIsDir {
			target = filepath.Join(dest, filepath.Base(s))
		}
		if sa, e1 := filepath.Abs(s); e1 == nil {
			if da, e2 := filepath.Abs(target); e2 == nil {
				if sa == da {
					fmt.Fprintf(c.Err, "cp: '%s' and '%s' are the same file\n", s, target)
					st = 1
					continue
				}
				if fi.IsDir() && strings.HasPrefix(da, sa+string(filepath.Separator)) {
					fmt.Fprintf(c.Err, "cp: cannot copy a directory, '%s', into itself, '%s'\n", s, target)
					st = 1
					continue
				}
			}
		}
		if err := copyTree(s, target, o, c); err != nil {
			fmt.Fprintf(c.Err, "cp: cannot copy '%s' to '%s': %s\n", s, target, errText(err))
			st = 1
		}
	}
	return st
}

func biMv(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-f,--force -v,--verbose -n,--no-clobber -i -u -T -t,--target-directory=", false)
	if !ok {
		return 2
	}
	args := o.Args
	var dest string
	if o.HasVal("t") {
		dest = o.Val("t", "")
	} else {
		if len(args) < 2 {
			return c.Errorf("missing destination file operand")
		}
		dest, args = args[len(args)-1], args[:len(args)-1]
	}
	var srcs []string
	for _, s := range args {
		if hasGlobMeta(s) {
			if m := globExpand(s); len(m) > 0 {
				srcs = append(srcs, m...)
				continue
			}
		}
		srcs = append(srcs, s)
	}
	dfi, derr := os.Stat(dest)
	destIsDir := derr == nil && dfi.IsDir() && !o.Has("T")
	if len(srcs) > 1 && !destIsDir {
		return c.Errorf("target '%s' is not a directory", dest)
	}
	st := 0
	for _, s := range srcs {
		target := dest
		if destIsDir {
			target = filepath.Join(dest, filepath.Base(s))
		}
		if _, err := os.Lstat(s); err != nil {
			fmt.Fprintf(c.Err, "mv: cannot stat '%s': %s\n", s, errText(err))
			st = 1
			continue
		}
		if o.Has("n") {
			if _, err := os.Lstat(target); err == nil {
				continue
			}
		}
		err := os.Rename(s, target)
		if err != nil {
			// cross-device: copy then delete
			if cerr := copyTree(s, target, &Opts{B: map[string]bool{}}, c); cerr == nil {
				err = removeAll(s)
			}
		}
		if err != nil {
			fmt.Fprintf(c.Err, "mv: cannot move '%s' to '%s': %s\n", s, target, errText(err))
			st = 1
		} else if o.Has("v") {
			c.Emitf("renamed '%s' -> '%s'", s, target)
		}
	}
	return st
}

func biTouch(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-c,--no-create -a -m -t= -d,--date= -r,--reference=", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("missing file operand")
	}
	now := time.Now()
	if o.HasVal("r") {
		if fi, err := os.Stat(o.Val("r", "")); err == nil {
			now = fi.ModTime()
		}
	}
	if o.HasVal("d") {
		for _, l := range []string{"2006-01-02 15:04:05", "2006-01-02", time.RFC3339} {
			if t, err := time.ParseInLocation(l, o.Val("d", ""), time.Local); err == nil {
				now = t
				break
			}
		}
	}
	st := 0
	for _, f := range o.Args {
		if _, err := os.Stat(f); err != nil {
			if o.Has("c") {
				continue
			}
			fh, err := os.OpenFile(f, os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				fmt.Fprintf(c.Err, "touch: cannot touch '%s': %s\n", f, errText(err))
				st = 1
				continue
			}
			fh.Close()
		}
		os.Chtimes(f, now, now)
	}
	return st
}

func biLn(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-s,--symbolic -f,--force -v,--verbose -n -T", false)
	if !ok {
		return 2
	}
	if len(o.Args) < 1 {
		return c.Errorf("missing file operand")
	}
	target := o.Args[0]
	link := filepath.Base(target)
	if len(o.Args) > 1 {
		link = o.Args[1]
	}
	if fi, err := os.Stat(link); err == nil && fi.IsDir() {
		link = filepath.Join(link, filepath.Base(target))
	}
	if o.Has("f") {
		os.Remove(link)
	}
	var err error
	if o.Has("s") {
		err = os.Symlink(target, link)
	} else {
		err = os.Link(target, link)
	}
	if err != nil {
		return c.Errorf("failed to create link '%s': %s", link, errText(err))
	}
	if o.Has("v") {
		c.Emitf("'%s' -> '%s'", link, target)
	}
	return 0
}

func biStat(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-L -c,--format= -t", false)
	if !ok {
		return 2
	}
	st := 0
	for _, f := range o.Args {
		var fi os.FileInfo
		var err error
		if o.Has("L") {
			fi, err = os.Stat(f)
		} else {
			fi, err = os.Lstat(f)
		}
		if err != nil {
			fmt.Fprintf(c.Err, "stat: cannot statx '%s': %s\n", f, errText(err))
			st = 1
			continue
		}
		if o.HasVal("c") {
			out := o.Val("c", "")
			out = strings.NewReplacer("%n", f, "%s", strconv.FormatInt(fi.Size(), 10), "%a", fmt.Sprintf("%o", fi.Mode().Perm()),
				"%A", modeString(fi.Mode()), "%y", fi.ModTime().Format("2006-01-02 15:04:05"), "%F", fileKind(fi), "%U", "user", "%G", "group").Replace(out)
			c.Emit(out)
			continue
		}
		name := f
		if fi.Mode()&os.ModeSymlink != 0 {
			if t, err := os.Readlink(f); err == nil {
				name = fmt.Sprintf("%s -> %s", f, t)
			}
		}
		c.Emitf("  File: %s", name)
		c.Emitf("  Size: %-12d Type: %s", fi.Size(), fileKind(fi))
		c.Emitf("Access: (%04o/%s)", fi.Mode().Perm(), modeString(fi.Mode()))
		c.Emitf("Modify: %s", fi.ModTime().Format("2006-01-02 15:04:05.000000000 -0700"))
	}
	return st
}

func fileKind(fi os.FileInfo) string {
	m := fi.Mode()
	switch {
	case m.IsDir():
		return "directory"
	case m&os.ModeSymlink != 0:
		return "symbolic link"
	case m&os.ModeNamedPipe != 0:
		return "fifo"
	case m&os.ModeSocket != 0:
		return "socket"
	case m&os.ModeDevice != 0:
		return "device"
	case fi.Size() == 0:
		return "regular empty file"
	}
	return "regular file"
}

// ---- chmod

func biChmod(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-R,--recursive -v,--verbose -c -f,--silent", false)
	if !ok {
		return 2
	}
	if len(o.Args) < 2 {
		return c.Errorf("missing operand")
	}
	spec := o.Args[0]
	st := 0
	apply := func(p string) {
		fi, err := os.Stat(p)
		if err != nil {
			fmt.Fprintf(c.Err, "chmod: cannot access '%s': %s\n", p, errText(err))
			st = 1
			return
		}
		nm, err := applyMode(fi.Mode().Perm(), spec)
		if err != nil {
			fmt.Fprintf(c.Err, "chmod: %v\n", err)
			st = 1
			return
		}
		if err := os.Chmod(p, nm); err != nil {
			fmt.Fprintf(c.Err, "chmod: changing permissions of '%s': %s\n", p, errText(err))
			st = 1
		} else if o.Has("v") {
			c.Emitf("mode of '%s' changed to %04o", p, nm)
		}
	}
	for _, p := range o.Args[1:] {
		if o.Has("R") {
			filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
				if err == nil {
					apply(path)
				}
				return nil
			})
		} else {
			apply(p)
		}
	}
	return st
}

var symModeRe = regexp.MustCompile(`^([ugoa]*)([-+=])([rwxXst]*)$`)

func applyMode(cur os.FileMode, spec string) (os.FileMode, error) {
	if n, err := strconv.ParseUint(spec, 8, 32); err == nil {
		return os.FileMode(n), nil
	}
	mode := cur
	for _, clause := range strings.Split(spec, ",") {
		m := symModeRe.FindStringSubmatch(clause)
		if m == nil {
			return 0, fmt.Errorf("invalid mode: '%s'", spec)
		}
		who, op, perms := m[1], m[2], m[3]
		if who == "" || who == "a" {
			who = "ugo"
		}
		var bits os.FileMode
		for _, w := range who {
			shift := map[rune]uint{'u': 6, 'g': 3, 'o': 0}[w]
			if w == 'a' {
				continue
			}
			for _, p := range perms {
				switch p {
				case 'r':
					bits |= 4 << shift
				case 'w':
					bits |= 2 << shift
				case 'x', 'X':
					bits |= 1 << shift
				}
			}
		}
		switch op {
		case "+":
			mode |= bits
		case "-":
			mode &^= bits
		case "=":
			var mask os.FileMode
			for _, w := range who {
				mask |= 7 << map[rune]uint{'u': 6, 'g': 3, 'o': 0}[w]
			}
			mode = mode&^mask | bits
		}
	}
	return mode, nil
}

// ---- file

func biFile(c *Ctx, a []any) int {
	o, _ := parseOpts(a, "-b -i,--mime", false)
	st := 0
	for _, f := range o.Args {
		fi, err := os.Lstat(f)
		if err != nil {
			fmt.Fprintf(c.Err, "file: cannot open '%s': %s\n", f, errText(err))
			st = 1
			continue
		}
		desc := fileKind(fi)
		if fi.Mode().IsRegular() && fi.Size() > 0 {
			fh, err := os.Open(f)
			if err == nil {
				buf := make([]byte, 512)
				n, _ := fh.Read(buf)
				fh.Close()
				buf = buf[:n]
				ct := http.DetectContentType(buf)
				switch {
				case strings.HasPrefix(string(buf), "#!"):
					line := strings.SplitN(string(buf), "\n", 2)[0]
					desc = fmt.Sprintf("script, %s executable", strings.TrimSpace(line[2:]))
				case strings.HasPrefix(string(buf), "MZ"):
					desc = "PE32 executable (Windows)"
				case strings.HasPrefix(string(buf), "\x7fELF"):
					desc = "ELF executable"
				case strings.HasPrefix(ct, "text/"):
					desc = "ASCII text"
					if !isASCII(buf) {
						desc = "UTF-8 Unicode text"
					}
				default:
					desc = ct
				}
			}
		}
		if o.Has("b") {
			c.Emit(desc)
		} else {
			c.Emitf("%s: %s", f, desc)
		}
	}
	return st
}

func isASCII(b []byte) bool {
	for _, c := range b {
		if c > 127 {
			return false
		}
	}
	return true
}

// ---- find

type findCtx struct {
	preds []func(path string, fi os.FileInfo, depth int) bool
}

func biFind(c *Ctx, a []any) int {
	args := strs(a)
	var roots []string
	i := 0
	for i < len(args) && !strings.HasPrefix(args[i], "-") && args[i] != "!" && args[i] != "(" {
		roots = append(roots, args[i])
		i++
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	maxDepth, minDepth := 1<<30, 0
	var preds []func(path string, fi os.FileInfo, depth int) bool
	var actions []func(path string, fi os.FileInfo) bool
	negate := false
	addPred := func(f func(path string, fi os.FileInfo, depth int) bool) {
		if negate {
			g := f
			f = func(p string, fi os.FileInfo, d int) bool { return !g(p, fi, d) }
			negate = false
		}
		preds = append(preds, f)
	}
	need := func() string {
		i++
		if i >= len(args) {
			panic(throwSig{val: "find: missing argument to `" + args[i-1] + "'"})
		}
		return args[i]
	}
	deleteMode := false
	for ; i < len(args); i++ {
		switch args[i] {
		case "!", "-not":
			negate = true
		case "-name", "-iname":
			ci := args[i] == "-iname"
			pat := need()
			addPred(func(p string, fi os.FileInfo, d int) bool { return wildcardMatch(pat, fi.Name(), !ci) })
		case "-path", "-ipath", "-wholename":
			ci := args[i] == "-ipath"
			pat := need()
			addPred(func(p string, fi os.FileInfo, d int) bool { return wildcardMatch(pat, filepath.ToSlash(p), !ci) })
		case "-regex":
			re := regexp.MustCompile(need())
			addPred(func(p string, fi os.FileInfo, d int) bool { return re.MatchString(filepath.ToSlash(p)) })
		case "-type":
			t := need()
			addPred(func(p string, fi os.FileInfo, d int) bool {
				m := fi.Mode()
				switch t {
				case "f":
					return m.IsRegular()
				case "d":
					return m.IsDir()
				case "l":
					return m&os.ModeSymlink != 0
				}
				return false
			})
		case "-maxdepth":
			maxDepth, _ = strconv.Atoi(need())
		case "-mindepth":
			minDepth, _ = strconv.Atoi(need())
		case "-empty":
			addPred(func(p string, fi os.FileInfo, d int) bool {
				if fi.IsDir() {
					ents, _ := os.ReadDir(p)
					return len(ents) == 0
				}
				return fi.Size() == 0
			})
		case "-size":
			spec := need()
			cmp := byte('=')
			if spec[0] == '+' || spec[0] == '-' {
				cmp, spec = spec[0], spec[1:]
			}
			unit := int64(512)
			if l := spec[len(spec)-1]; l < '0' || l > '9' {
				unit = map[byte]int64{'c': 1, 'k': 1024, 'M': 1 << 20, 'G': 1 << 30, 'b': 512, 'w': 2}[l]
				spec = spec[:len(spec)-1]
			}
			n, _ := strconv.ParseInt(spec, 10, 64)
			addPred(func(p string, fi os.FileInfo, d int) bool {
				blocks := (fi.Size() + unit - 1) / unit
				switch cmp {
				case '+':
					return blocks > n
				case '-':
					return blocks < n
				}
				return blocks == n
			})
		case "-mtime", "-mmin", "-atime", "-ctime":
			unit := 24 * time.Hour
			if args[i] == "-mmin" {
				unit = time.Minute
			}
			spec := need()
			cmp := byte('=')
			if spec[0] == '+' || spec[0] == '-' {
				cmp, spec = spec[0], spec[1:]
			}
			n, _ := strconv.ParseInt(spec, 10, 64)
			addPred(func(p string, fi os.FileInfo, d int) bool {
				age := int64(time.Since(fi.ModTime()) / unit)
				switch cmp {
				case '+':
					return age > n
				case '-':
					return age < n
				}
				return age == n
			})
		case "-newer":
			ref, _ := os.Stat(need())
			addPred(func(p string, fi os.FileInfo, d int) bool { return ref != nil && fi.ModTime().After(ref.ModTime()) })
		case "-perm":
			spec := strings.TrimPrefix(need(), "/")
			want, _ := strconv.ParseUint(spec, 8, 32)
			addPred(func(p string, fi os.FileInfo, d int) bool { return uint32(fi.Mode().Perm()) == uint32(want) })
		case "-executable":
			addPred(func(p string, fi os.FileInfo, d int) bool { return evalUnTest('x', p) })
		case "-readable":
			addPred(func(p string, fi os.FileInfo, d int) bool { return evalUnTest('r', p) })
		case "-print":
			actions = append(actions, func(p string, fi os.FileInfo) bool { c.Emit(p); return true })
		case "-print0":
			actions = append(actions, func(p string, fi os.FileInfo) bool { fmt.Fprint(c.Writer(), p+"\x00"); return true })
		case "-delete":
			deleteMode = true
			actions = append(actions, func(p string, fi os.FileInfo) bool {
				if fi.IsDir() {
					os.Remove(p)
				} else {
					os.Remove(p)
				}
				return true
			})
		case "-exec", "-execdir", "-ok":
			var tmpl []string
			for i++; i < len(args) && args[i] != ";" && args[i] != "+"; i++ {
				tmpl = append(tmpl, args[i])
			}
			batch := i < len(args) && args[i] == "+"
			if len(tmpl) == 0 {
				return c.Errorf("missing argument to -exec")
			}
			if batch {
				var collected []string
				defer func() {
					if len(collected) == 0 {
						return
					}
					var cmdArgs []any
					for _, t := range tmpl[1:] {
						if t == "{}" {
							for _, m := range collected {
								cmdArgs = append(cmdArgs, m)
							}
						} else {
							cmdArgs = append(cmdArgs, t)
						}
					}
					c.Sh.dispatch(c, tmpl[0], cmdArgs)
				}()
				actions = append(actions, func(p string, fi os.FileInfo) bool { collected = append(collected, p); return true })
			} else {
				actions = append(actions, func(p string, fi os.FileInfo) bool {
					var cmdArgs []any
					for _, t := range tmpl[1:] {
						cmdArgs = append(cmdArgs, strings.ReplaceAll(t, "{}", p))
					}
					return c.Sh.dispatch(c, strings.ReplaceAll(tmpl[0], "{}", p), cmdArgs) == 0
				})
			}
		case "-a", "-and", "(", ")", "-o", "-follow", "-L", "-H", "-P", "-xdev", "-mount", "-depth":
		default:
			return c.Errorf("unknown predicate `%s'", args[i])
		}
	}
	if len(actions) == 0 {
		actions = append(actions, func(p string, fi os.FileInfo) bool { c.Emit(p); return true })
	}
	st := 0
	for _, root := range roots {
		rfi, err := os.Lstat(root)
		if err != nil {
			fmt.Fprintf(c.Err, "find: '%s': %s\n", root, errText(err))
			st = 1
			continue
		}
		var walk func(p string, fi os.FileInfo, depth int)
		walk = func(p string, fi os.FileInfo, depth int) {
			c.Sh.checkInterrupt()
			// children first when deleting
			var kids []os.DirEntry
			if fi.IsDir() && depth < maxDepth {
				kids, _ = os.ReadDir(p)
			}
			emit := func() {
				if depth < minDepth {
					return
				}
				for _, pr := range preds {
					if !pr(p, fi, depth) {
						return
					}
				}
				for _, act := range actions {
					act(p, fi)
				}
			}
			if !deleteMode {
				emit()
			}
			for _, k := range kids {
				kfi, err := k.Info()
				if err != nil {
					continue
				}
				walk(filepath.Join(p, k.Name()), kfi, depth+1)
			}
			if deleteMode {
				emit()
			}
		}
		walk(root, rfi, 0)
	}
	return st
}

// ---- tree

func biTree(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-a -d -L= -f -F --noreport -I= -C", false)
	if !ok {
		return 2
	}
	root := "."
	if len(o.Args) > 0 {
		root = o.Args[0]
	}
	maxD := 1 << 30
	if o.HasVal("L") {
		maxD, _ = strconv.Atoi(o.Val("L", "1"))
	}
	ndirs, nfiles := 0, 0
	c.Emit(root)
	var walk func(dir, prefix string, depth int)
	walk = func(dir, prefix string, depth int) {
		if depth >= maxD {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var list []os.DirEntry
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") && !o.Has("a") {
				continue
			}
			if o.Has("d") && !e.IsDir() {
				continue
			}
			if o.HasVal("I") && wildcardMatch(o.Val("I", ""), e.Name(), true) {
				continue
			}
			list = append(list, e)
		}
		for i, e := range list {
			last := i == len(list)-1
			branch, next := "├── ", "│   "
			if last {
				branch, next = "└── ", "    "
			}
			name := e.Name()
			if o.Has("f") {
				name = filepath.ToSlash(filepath.Join(dir, name))
			}
			if o.Has("F") && e.IsDir() {
				name += "/"
			}
			c.Emit(prefix + branch + name)
			if e.IsDir() {
				ndirs++
				walk(filepath.Join(dir, e.Name()), prefix+next, depth+1)
			} else {
				nfiles++
			}
		}
	}
	walk(root, "", 0)
	if !o.Has("noreport") {
		c.Emit("")
		if o.Has("d") {
			c.Emitf("%d directories", ndirs)
		} else {
			c.Emitf("%d directories, %d files", ndirs, nfiles)
		}
	}
	return 0
}

// ---- du

func biDu(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-h,--human-readable -s,--summarize -a,--all -c,--total -d,--max-depth= -k -m -b,--bytes -L", false)
	if !ok {
		return 2
	}
	paths := o.Args
	if len(paths) == 0 {
		paths = []string{"."}
	}
	maxD := 1 << 30
	if o.Has("s") {
		maxD = 0
	}
	if o.HasVal("d") {
		maxD, _ = strconv.Atoi(o.Val("d", "0"))
	}
	show := func(n int64, p string) {
		var sz string
		switch {
		case o.Has("h"):
			sz = humanSize(n)
		case o.Has("b"):
			sz = strconv.FormatInt(n, 10)
		case o.Has("m"):
			sz = strconv.FormatInt((n+(1<<20)-1)>>20, 10)
		default:
			sz = strconv.FormatInt((n+1023)>>10, 10)
		}
		c.Emitf("%s\t%s", sz, p)
	}
	var total int64
	st := 0
	for _, root := range paths {
		var walk func(p string, depth int) int64
		walk = func(p string, depth int) int64 {
			c.Sh.checkInterrupt()
			fi, err := os.Lstat(p)
			if err != nil {
				fmt.Fprintf(c.Err, "du: cannot access '%s': %s\n", p, errText(err))
				st = 1
				return 0
			}
			sum := fi.Size()
			if fi.IsDir() {
				ents, _ := os.ReadDir(p)
				for _, e := range ents {
					sum += walk(filepath.Join(p, e.Name()), depth+1)
				}
				if depth <= maxD {
					show(sum, p)
				}
			} else if o.Has("a") && depth <= maxD {
				show(sum, p)
			}
			return sum
		}
		fi, err := os.Lstat(root)
		if err == nil && !fi.IsDir() {
			show(fi.Size(), root)
			total += fi.Size()
			continue
		}
		total += walk(root, 0)
	}
	if o.Has("c") {
		show(total, "total")
	}
	return st
}

var _ = bufio.NewReader
