# badcrab

A PowerShell-style shell for Windows that speaks Linux. It has an **object
pipeline**, `$variables`, functions and `try/catch` like PowerShell, but the
commands are the Linux ones you know (`ls`, `grep`, `sed`, `awk`, `tar`,
`chmod`, `ps`, ...), implemented natively, so no WSL or Cygwin is needed.

One static binary, no runtime, no dependencies (Go, `CGO_ENABLED=0`).

## Build

```
go build -o badcrab.exe ./cmd/badcrab        # on Windows
make windows                                  # cross-compile from Linux/macOS -> dist/
make test                                     # vet + tests
```

## Use

```
badcrab                    # interactive shell (history, tab completion, ^R)
badcrab script.bc [args]   # run a script ($args, param(...) supported)
badcrab -c 'ls | where Length -gt 1000'
echo 'echo hi' | badcrab -
```

Startup profile: `~/.badcrabrc`. History: `~/.badcrab_history`.
Define a `prompt` function to customise the prompt.

## Language

```
$x = 5; $y = $x * 3 + 1          # PowerShell-style variables and operators
$h = @{name='crab'; legs=10}; $h.name
1..10 | where { $_ % 2 -eq 0 } | foreach { $_ * 2 }
function fact($n) { if ($n -le 1) { return 1 } else { return $n * (fact ($n-1)) } }
try { throw "oops" } catch { echo "caught $_" } finally { echo done }
switch (3) { 1 { echo one } 3 { echo three } default { echo other } }
for i in a b c; do echo $i; done           # bash-style also works
case $f in *.txt) echo text;; esac
echo $((2 + 3 * 4))   $(date)   "interp $x"   $env:PATH
cmd1 && cmd2 || cmd3 ; cmd4 &              # lists and background jobs
cmd > out 2>&1 ; cmd >> log ; cmd < in ; cat <<EOF ... EOF
```

Operators: `-eq -ne -gt -lt -ge -le -like -match -replace -split -join -f -is
-and -or -not -contains -in`, ranges `1..5`.

## Commands

* **Files:** ls cat tac head tail mkdir rmdir rm cp mv touch ln stat find tree du
  basename dirname realpath readlink chmod chown mktemp file truncate
* **Text:** grep (egrep/fgrep) sed awk cut sort uniq wc tr tee xargs diff comm
  paste fold rev nl column seq yes expr bc strings printf
* **Pipeline objects:** where foreach select sort-object group measure first
  last skip unique count format-table format-list to-json from-json to-csv
  from-csv set-content add-content get-random get-member new-object
* **System:** ps kill killall pkill pgrep top free df uname whoami id hostname
  uptime date cal sleep time timeout watch env export alias history jobs wait
* **Network:** curl (iwr/irm) wget ping host/dig ifconfig/ip
* **Archive/hash:** tar gzip gunzip zip unzip md5sum sha1sum sha256sum sha512sum
  base64 xxd hexdump od cksum
* **Clone things:** `clone <url|owner/repo> [dir]` (uses `git`, falls back to a
  GitHub zip download). `git` itself passes through to the installed git.
* `help` lists everything; `help <cmd>` shows usage.

## Opening files with badcrab (Windows)

Right-click a file, then Open with, and choose `badcrab.exe`: `.bc` scripts and
programs run (the window waits for Enter so you can read the output); any other
file opens a shell in its folder. To make `.bc` files open with badcrab and
list it under "Open with", run once:

```
badcrab --register      # per-user, no admin needed (--unregister to undo)
```

The icon (a dark-to-bright red rounded-square circle with a mirrored prompt symbol) lives in `assets/`
and is embedded in the exe via `cmd/badcrab/rsrc_windows_*.syso`
(regenerate with `make icon`).

## Running files

`./x.bc`, `x.bc`, `source x.bc` / `. x.bc` run badcrab scripts (shebang
`#!/usr/bin/env badcrab` honoured). Windows programs run directly: `.exe`,
`.com`, `.bat`/`.cmd` (via `cmd /c`), `.ps1` (via pwsh/powershell), plus
`.py`, `.js`, `.sh` through their interpreters. Exit codes land in `$?`.

## Status and known gaps

* Developed and tested on Linux. The Windows builds (amd64, arm64) **compile**,
  but the Windows-only code (console VT mode, `.bat`/`.ps1` launching,
  `tasklist`-based `ps`) has **not been run on Windows**.
* Not implemented: `sed` `{}` blocks, process substitution `<(...)`, real
  `fg`/`bg` job control (they just wait), `chown` (no-op on Windows).
  Some PowerShell cmdlets are only approximated.
