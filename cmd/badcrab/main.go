// badcrab: a PowerShell-style shell that speaks Linux.
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/seedra3542/badcrab/internal/shell"
)

const usage = `badcrab - a PowerShell-style shell with Linux commands

Usage:
  badcrab                      start an interactive shell
  badcrab script.bc [args...]  run a script
  badcrab file                 open any file: .bc runs, programs launch,
                               other files open a shell in their folder
  badcrab -c 'command'         run a command string and exit
  badcrab -                    read commands from standard input

Options:
  -c COMMAND      run COMMAND, then exit
  -i              force interactive mode
  --norc          do not read ~/.badcrabrc
  --register      (Windows) associate .bc files and add to "Open with"
  --unregister    undo --register
  -v, --version   print version
  -h, --help      show this help
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) (code int) {
	shell.EnableVT()
	sh := shell.New()
	defer func() {
		if r := recover(); r != nil {
			if e, ok := shell.AsExit(r); ok {
				code = e
				return
			}
			panic(r)
		}
	}()

	norc, interactive := false, false
	var cmdStr *string
	i := 0
loop:
	for ; i < len(args); i++ {
		switch a := args[i]; a {
		case "-h", "--help":
			fmt.Print(usage)
			return 0
		case "-v", "--version", "-version":
			fmt.Printf("badcrab %s\n", shell.Version)
			return 0
		case "--norc", "--noprofile", "-NoProfile":
			norc = true
		case "--register":
			if err := shell.RegisterFileTypes(); err != nil {
				fmt.Fprintf(os.Stderr, "badcrab: %v\n", err)
				return 1
			}
			fmt.Println("badcrab registered: .bc files open with badcrab and it is listed under Open with.")
			return 0
		case "--unregister":
			if err := shell.UnregisterFileTypes(); err != nil {
				fmt.Fprintf(os.Stderr, "badcrab: %v\n", err)
				return 1
			}
			fmt.Println("badcrab file associations removed.")
			return 0
		case "-i":
			interactive = true
		case "-c", "-Command", "-command":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "badcrab: -c requires an argument")
				return 2
			}
			s := args[i+1]
			cmdStr = &s
			i += 2
			break loop
		case "-":
			break loop
		default:
			if strings.HasPrefix(a, "-") && len(a) > 1 {
				fmt.Fprintf(os.Stderr, "badcrab: unknown option %s\n", a)
				return 2
			}
			break loop
		}
	}
	rest := args[i:]

	loadProfile := func() {
		if norc {
			return
		}
		rc := filepath.Join(os.Getenv("HOME"), ".badcrabrc")
		if _, err := os.Stat(rc); err == nil {
			if err := sh.SourceFile(rc); err != nil {
				fmt.Fprintf(os.Stderr, "badcrab: %v\n", err)
			}
		}
	}

	if cmdStr != nil {
		sh.SetScriptArgs("badcrab", rest)
		loadProfile()
		st, err := sh.Eval(*cmdStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "badcrab: %v\n", err)
			return 2
		}
		return st
	}
	if len(rest) > 0 && rest[0] != "-" {
		return openFile(sh, rest[0], rest[1:], loadProfile)
	}
	sh.SetScriptArgs("badcrab", nil)
	loadProfile()
	_ = interactive
	return sh.RunREPL(true)
}

// pause keeps the window open when started from Explorer, so output can be read.
func pause() {
	if shell.LaunchedFromExplorer() {
		fmt.Fprint(os.Stderr, "\nPress Enter to close...")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
}

// fileKind decides how "badcrab <file>" treats a path.
func fileKind(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	if st.IsDir() {
		return "other"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bc":
		return "script"
	case ".exe", ".com", ".bat", ".cmd", ".ps1", ".py", ".sh", ".js", ".msi":
		return "program"
	}
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		b := make([]byte, 64)
		n, _ := f.Read(b)
		if strings.HasPrefix(string(b[:n]), "#!") && strings.Contains(string(b[:n]), "badcrab") {
			return "script"
		}
	}
	return "other"
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func openFile(sh *shell.Shell, path string, args []string, loadProfile func()) int {
	switch fileKind(path) {
	case "script":
		sh.SetScriptArgs(path, args)
		loadProfile()
		st, err := sh.RunFile(path, args, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "badcrab: %s: %v\n", path, err)
			st = 127
		}
		if st != 0 {
			fmt.Fprintf(os.Stderr, "\n[exit status %d]\n", st)
		}
		pause()
		return st
	case "program":
		sh.SetScriptArgs(path, args)
		loadProfile()
		abs, _ := filepath.Abs(path)
		cmd := quote(abs)
		for _, a := range args {
			cmd += " " + quote(a)
		}
		st, err := sh.Eval(cmd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "badcrab: %v\n", err)
			st = 2
		}
		if st != 0 {
			fmt.Fprintf(os.Stderr, "\n[exit status %d]\n", st)
		}
		pause()
		return st
	case "missing":
		fmt.Fprintf(os.Stderr, "badcrab: %s: no such file\n", path)
		pause()
		return 127
	}
	// Any other file or folder: open a shell next to it.
	abs, _ := filepath.Abs(path)
	dir := abs
	if st, err := os.Stat(abs); err == nil && !st.IsDir() {
		dir = filepath.Dir(abs)
	}
	_ = os.Chdir(dir)
	sh.SetScriptArgs("badcrab", []string{abs})
	loadProfile()
	if dir != abs {
		fmt.Printf("opened: %s\n(the file's path is in $args[0]; try: cat %s)\n", abs, quote(filepath.Base(abs)))
	}
	return sh.RunREPL(true)
}
