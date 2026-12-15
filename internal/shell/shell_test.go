package shell

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// run evaluates src in a fresh shell inside dir and returns stdout, stderr and status.
func run(t *testing.T, dir, src string) (string, string, int) {
	t.Helper()
	sh := New()
	var out, errb bytes.Buffer
	sh.Stdout, sh.Stderr = &out, &errb
	sh.Stdin = strings.NewReader("")
	if dir != "" {
		old, _ := os.Getwd()
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		defer os.Chdir(old)
	}
	st, err := sh.Eval(src)
	if err != nil {
		return out.String(), err.Error(), st
	}
	return out.String(), errb.String(), st
}

func TestLanguage(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"echo", `echo hello world`, "hello world\n"},
		{"vars", `$x = 5; $y = $x * 3 + 1; echo "x=$x y=$y"`, "x=5 y=16\n"},
		{"bash assign", `n=4; echo $n`, "4\n"},
		{"arith expansion", `x=10; echo $((x*2+1)) $((7/2))`, "21 3\n"},
		{"range foreach", `1..4 | foreach { $_ * 2 }`, "2\n4\n6\n8\n"},
		{"where block", `1..10 | where { $_ % 3 -eq 0 }`, "3\n6\n9\n"},
		{"if else", `if (3 -gt 2) { echo yes } else { echo no }`, "yes\n"},
		{"bash if", "if true; then echo T; else echo F; fi", "T\n"},
		{"elseif", `$v=2; if ($v -eq 1) {echo one} elseif ($v -eq 2) {echo two} else {echo other}`, "two\n"},
		{"for c-style", `for ($i=0; $i -lt 3; $i++) { echo $i }`, "0\n1\n2\n"},
		{"for in", `for f in a b c; do echo $f; done`, "a\nb\nc\n"},
		{"foreach paren", `foreach ($x in 1..3) { echo $x }`, "1\n2\n3\n"},
		{"while", `$n=0; while ($n -lt 3) { $n++ }; echo $n`, "3\n"},
		{"break/continue", `foreach ($i in 1..6) { if ($i -eq 2) { continue }; if ($i -gt 4) { break }; echo $i }`, "1\n3\n4\n"},
		{"function", `function add($a, $b) { return $a + $b }; add 2 3`, "5\n"},
		{"function named param", `function g { param($name) echo "hi $name" }; g -name bob`, "hi bob\n"},
		{"bash function", `hello() { echo "hello $1"; }; hello there`, "hello there\n"},
		{"try catch", `try { throw "boom" } catch { echo "caught $_" } finally { echo fin }`, "caught boom\nfin\n"},
		{"and or", `true && echo a; false || echo b; false && echo no`, "a\nb\n"},
		{"switch", `switch (2) { 1 { echo one } 2 { echo two } default { echo d } }`, "two\n"},
		{"case", `case foo in f*) echo m;; *) echo n;; esac`, "m\n"},
		{"string ops", `$s = "Hello"; echo ($s.ToUpper()) ($s -replace 'l','L') ($s.Length)`, "HELLO HeLLo 5\n"},
		{"hashtable", `$h = @{a=1; b=2}; echo $h.a $h['b']`, "1 2\n"},
		{"array", `$a = @(3,1,2); echo $a.Count $a[0] $a[-1]`, "3 3 2\n"},
		{"sort array", `@(3,1,2) | sort`, "1\n2\n3\n"},
		{"cmd subst", `echo "got: $(echo inner)"`, "got: inner\n"},
		{"single quote", `echo 'no $expand'`, "no $expand\n"},
		{"here-doc", "x=7\ncat <<EOF\nval=$x\nEOF\n", "val=7\n"},
		{"env", `export FOO=bar; echo $FOO $env:FOO`, "bar bar\n"},
		{"comparison list", `echo (1..5 -gt 3)`, "4 5\n"},
		{"-match", `if ("abc123" -match '\d+') { echo $matches[0] }`, "123\n"},
		{"-like", `if ("file.txt" -like "*.txt") { echo ok }`, "ok\n"},
		{"-join -split", `echo ((1,2,3) -join '-') ("a,b" -split ',').Count`, "1-2-3 2\n"},
		{"-f format", `echo ("{0}-{1:N1}" -f 'a', 2.55)`, "a-2.6\n"},
		{"subexpr in string", `$o=@{n='x'}; echo "v=$($o.n)"`, "v=x\n"},
		{"here pipeline obj", `$h = @{x=1}; $h | to-json -Compress`, `{"x":1}` + "\n"},
		{"status var", `false; echo $?`, "1\n"},
		{"cast", `echo ([int]"42" + 1)`, "43\n"},
		{"kb literal", `echo (2kb)`, "2048\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, errs, _ := run(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("src: %s\n got: %q\nwant: %q\nstderr: %s", c.src, out, c.want, errs)
			}
		})
	}
}

func TestExitStatus(t *testing.T) {
	for src, want := range map[string]int{
		"true": 0, "false": 1, "nosuchcmd_xyz": 127, "ls /definitely/not/here": 2,
		"test -d .": 0, "test -f nope": 1, "[ 3 -gt 2 ]": 0, "[[ a == a ]]": 0,
		"throw 'x'": 1, "echo hi | grep -q hi": 0, "echo hi | grep -q zzz": 1,
	} {
		_, _, st := run(t, t.TempDir(), src)
		if st != want {
			t.Errorf("%q: status %d, want %d", src, st, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{`echo "open`, `if (1) { echo`, `for (;;`, `echo $(`, `fi`} {
		if _, err := Parse(src); err == nil {
			t.Errorf("expected parse error for %q", src)
		}
	}
	if _, err := Parse(`echo "open`); err == nil || !err.(*ParseError).Incomplete {
		t.Errorf("unterminated string should be reported as incomplete input")
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	script := `
mkdir -p a/b
echo one > a/f1.txt
echo two >> a/f1.txt
cp a/f1.txt a/b/f2.txt
mv a/b/f2.txt a/b/f3.txt
cat a/f1.txt a/b/f3.txt | wc -l
ls a
find a -name '*.txt' | sort
rm -r a/b
ls a
touch -c nothing; ls
rm -rf a; ls | wc -l
`
	out, errs, _ := run(t, dir, script)
	want := "4\nb  f1.txt\na/b/f3.txt\na/f1.txt\nf1.txt\na\n0\n"
	if out != want {
		t.Errorf("got %q want %q (stderr %q)", out, want, errs)
	}
}

func TestRmRootRefused(t *testing.T) {
	_, errs, st := run(t, t.TempDir(), "rm -rf /")
	if st == 0 || !strings.Contains(errs, "dangerous") {
		t.Errorf("rm -rf / must be refused; status=%d stderr=%q", st, errs)
	}
}

func TestTextTools(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"grep", "printf 'a\\nb\\nab\\n' | grep a", "a\nab\n"},
		{"grep -v -c", "printf 'a\\nb\\nab\\n' | grep -vc a", "1\n"},
		{"grep -i -n", "printf 'Foo\\nbar\\n' | grep -in foo", "1:Foo\n"},
		{"grep -o", "echo 'a1 b22' | grep -oE '[0-9]+'", "1\n22\n"},
		{"sed s", "echo hello | sed 's/l/L/g'", "heLLo\n"},
		{"sed groups", "echo 'ab cd' | sed 's/\\(a.\\) \\(c.\\)/\\2 \\1/'", "cd ab\n"},
		{"sed -n p", "printf '1\\n2\\n3\\n' | sed -n '2p'", "2\n"},
		{"sed d range", "printf '1\\n2\\n3\\n4\\n' | sed '2,3d'", "1\n4\n"},
		{"cut", "echo a:b:c | cut -d: -f1,3", "a:c\n"},
		{"sort -n", "printf '10\\n9\\n100\\n' | sort -n", "9\n10\n100\n"},
		{"sort -rn", "printf '10\\n9\\n100\\n' | sort -rn", "100\n10\n9\n"},
		{"sort -u", "printf 'b\\na\\nb\\n' | sort -u", "a\nb\n"},
		{"sort -k", "printf 'x 3\\ny 1\\nz 2\\n' | sort -k2n", "y 1\nz 2\nx 3\n"},
		{"uniq -c", "printf 'a\\na\\nb\\n' | uniq -c", "      2 a\n      1 b\n"},
		{"tr", "echo hello | tr a-z A-Z", "HELLO\n"},
		{"tr -d", "echo hello | tr -d l", "heo\n"},
		{"wc -l", "printf 'a\\nb\\n' | wc -l", "2\n"},
		{"head", "seq 1 10 | head -3", "1\n2\n3\n"},
		{"tail", "seq 1 10 | tail -n 2", "9\n10\n"},
		{"seq", "seq 2 2 8", "2\n4\n6\n8\n"},
		{"rev", "echo abc | rev", "cba\n"},
		{"paste", "printf '1\\n2\\n' | paste -s -d,", "1,2\n"},
		{"awk fields", "echo 'a b c' | awk '{print $2}'", "b\n"},
		{"awk sum", "printf '1\\n2\\n3\\n' | awk '{s+=$1} END{print s}'", "6\n"},
		{"awk -F", "echo 'a:b' | awk -F: '{print $2\"-\"$1}'", "b-a\n"},
		{"awk pattern", "printf 'x 1\\ny 5\\n' | awk '$2>3{print $1}'", "y\n"},
		{"awk printf", "echo 3.14159 | awk '{printf \"%.2f\\n\", $1}'", "3.14\n"},
		{"awk array", "printf 'a\\nb\\na\\n' | awk '{c[$1]++} END{print c[\"a\"], c[\"b\"]}'", "2 1\n"},
		{"awk user func", "awk 'function sq(x){return x*x} BEGIN{print sq(7)}'", "49\n"},
		{"xargs", "echo 'a b' | xargs -n1 echo item", "item a\nitem b\n"},
		{"tee", "echo hi | tee out.txt; cat out.txt", "hi\nhi\n"},
		{"printf", `printf '%s=%03d\n' x 7`, "x=007\n"},
		{"echo -e", `echo -e 'a\tb'`, "a\tb\n"},
		{"echo -n", `echo -n hi; echo`, "hi\n"},
		{"base64", "echo hello | base64", "aGVsbG8K\n"},
		{"sha256sum", "echo hi | sha256sum", "98ea6e4f216f2fb4b69fff9b3a44842c38686ca685f3f55dc48c5d3fb1107be4  -\n"},
		{"expr", "expr 2 + 3 '*' 4", "14\n"},
		{"basename", "basename /a/b/c.txt .txt; dirname /a/b/c.txt", "c\n/a/b\n"},
		{"diff same", "echo a > f1; echo a > f2; diff f1 f2; echo $?", "0\n"},
		{"diff normal", "echo a > f1; echo b > f2; diff f1 f2", "1c1\n< a\n---\n> b\n"},
		{"comm", "printf 'a\\nb\\n' > f1; printf 'b\\nc\\n' > f2; comm -12 f1 f2", "b\n"},
		{"nl", "printf 'x\\ny\\n' | nl", "     1\tx\n     2\ty\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, errs, _ := run(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("src: %s\n got: %q\nwant: %q\nstderr: %s", c.src, out, c.want, errs)
			}
		})
	}
}

func TestObjectPipeline(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "big.txt"), bytes.Repeat([]byte("x"), 2000), 0o644)
	os.WriteFile(filepath.Join(dir, "small.txt"), []byte("x"), 0o644)
	cases := []struct{ name, src, want string }{
		{"ls where", `ls | where Length -gt 1000 | foreach { $_.Name }`, "big.txt\n"},
		{"ls select", `ls | sort Length -Descending | select -First 1 -ExpandProperty Name`, "big.txt\n"},
		{"measure", `ls | measure -Sum -Property Length | foreach { $_.Sum }`, "2001\n"},
		{"group count", `1,1,2 | group | foreach { "$($_.Name):$($_.Count)" }`, "1:2\n2:1\n"},
		{"select props", `@{a=1;b=2} | select a | to-json -Compress`, `{"a":1}` + "\n"},
		{"from-json", `'[{"n":1},{"n":2}]' | from-json | foreach { $_.n }`, "1\n2\n"},
		{"first last", `1..5 | first 2; 1..5 | last 1`, "1\n2\n5\n"},
		{"where op", `1..5 | where -gt 3`, "4\n5\n"},
		{"ls plain", `ls`, "big.txt  small.txt\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, errs, _ := run(t, dir, c.src)
			if out != c.want {
				t.Errorf("src: %s\n got: %q\nwant: %q\nstderr: %s", c.src, out, c.want, errs)
			}
		})
	}
}

func TestArchives(t *testing.T) {
	src := `
mkdir d; echo data > d/f.txt
tar czf x.tgz d && rm -rf d && tar xzf x.tgz && cat d/f.txt
zip -qr x.zip d && rm -rf d && unzip -q x.zip && cat d/f.txt
echo hello > h.txt; gzip -k h.txt; rm h.txt; gunzip h.txt.gz; cat h.txt
`
	out, errs, _ := run(t, t.TempDir(), src)
	if out != "data\ndata\nhello\n" {
		t.Errorf("got %q (stderr %q)", out, errs)
	}
}

func TestRedirects(t *testing.T) {
	out, _, _ := run(t, t.TempDir(), `ls nope 2>&1 | grep -c nope; ls nope 2>/dev/null; echo ok > /dev/null; echo done`)
	if out != "1\ndone\n" {
		t.Errorf("got %q", out)
	}
}

func TestScriptFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "greet.bc"), []byte("#!/usr/bin/env badcrab\nparam($who = 'world')\necho \"hello $who ($#)\"\nexit 4\n"), 0o755)
	out, _, st := run(t, dir, `./greet.bc; ./greet.bc bob; greet.bc -who amy`)
	if out != "hello world (0)\nhello bob (1)\nhello amy (2)\n" || st != 4 {
		t.Errorf("got %q status %d", out, st)
	}
	os.WriteFile(filepath.Join(dir, "lib.bc"), []byte("function sq($n) { return $n * $n }\n$LOADED = 1\n"), 0o644)
	out, _, _ = run(t, dir, `source ./lib.bc; sq 9; echo $LOADED`)
	if out != "81\n1\n" {
		t.Errorf("source: got %q", out)
	}
}

func TestExternalProgram(t *testing.T) {
	out, _, _ := run(t, t.TempDir(), `echo piped | cat | tr a-z A-Z; sh -c 'echo from-sh; exit 3'; echo "st=$?"`)
	if out != "PIPED\nfrom-sh\nst=3\n" {
		t.Errorf("got %q", out)
	}
}

func TestGlob(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.md", ".hidden"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	out, _, _ := run(t, dir, `echo *.txt; echo *; echo '*.txt'; echo nomatch*`)
	if out != "a.txt b.txt\na.txt b.txt c.md\n*.txt\nnomatch*\n" {
		t.Errorf("got %q", out)
	}
}

func TestChmod(t *testing.T) {
	m, err := applyMode(0o644, "u+x,g-r")
	if err != nil || m != 0o704 {
		t.Errorf("applyMode = %o, %v", m, err)
	}
	if m, _ := applyMode(0o644, "755"); m != 0o755 {
		t.Errorf("octal chmod = %o", m)
	}
}

func TestInterrupt(t *testing.T) {
	sh := New()
	var out, errb bytes.Buffer
	sh.Stdout, sh.Stderr = &out, &errb
	sh.Interrupt()
	st, _ := sh.Eval("echo never")
	if st != 130 || strings.Contains(out.String(), "never") {
		t.Errorf("interrupt not honoured: status=%d out=%q", st, out.String())
	}
}

// TestGolden runs every tests/*.bc script and compares stdout with the matching .out file.
func TestGolden(t *testing.T) {
	files, _ := filepath.Glob("../../tests/*.bc")
	if len(files) == 0 {
		t.Skip("no golden scripts found")
	}
	for _, f := range files {
		f := f
		t.Run(filepath.Base(f), func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(strings.TrimSuffix(f, ".bc") + ".out")
			if err != nil {
				t.Skip("no .out file")
			}
			out, errs, _ := run(t, t.TempDir(), string(src))
			if out != string(want) {
				t.Errorf("output mismatch\n--- got ---\n%s\n--- want ---\n%s\n--- stderr ---\n%s", out, want, errs)
			}
		})
	}
}
