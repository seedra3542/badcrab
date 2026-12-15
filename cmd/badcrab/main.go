// badcrab: a PowerShell-style shell that speaks Linux.
package main

import (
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
  badcrab -c 'command'         run a command string and exit
  badcrab -                    read commands from standard input

Options:
  -c COMMAND      run COMMAND, then exit
  -i              force interactive mode
  --norc          do not read ~/.badcrabrc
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
		path := rest[0]
		sh.SetScriptArgs(path, rest[1:])
		loadProfile()
		st, err := sh.RunFile(path, rest[1:], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "badcrab: %s: %v\n", path, err)
			return 127
		}
		return st
	}
	sh.SetScriptArgs("badcrab", nil)
	loadProfile()
	_ = interactive
	return sh.RunREPL(true)
}
