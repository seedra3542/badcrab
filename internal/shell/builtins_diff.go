package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type diffOp struct {
	op   byte // ' ', '-', '+'
	text string
	a, b int // 1-based line numbers in old/new (0 if not applicable)
}

// lcsDiff computes an edit script between two line slices.
func lcsDiff(x, y []string, eq func(a, b string) bool) []diffOp {
	n, m := len(x), len(y)
	// trim common prefix/suffix for speed
	pre := 0
	for pre < n && pre < m && eq(x[pre], y[pre]) {
		pre++
	}
	suf := 0
	for suf < n-pre && suf < m-pre && eq(x[n-1-suf], y[m-1-suf]) {
		suf++
	}
	xs, ys := x[pre:n-suf], y[pre:m-suf]
	nn, mm := len(xs), len(ys)
	dp := make([][]int32, nn+1)
	for i := range dp {
		dp[i] = make([]int32, mm+1)
	}
	for i := nn - 1; i >= 0; i-- {
		for j := mm - 1; j >= 0; j-- {
			if eq(xs[i], ys[j]) {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var ops []diffOp
	for i := 0; i < pre; i++ {
		ops = append(ops, diffOp{' ', x[i], i + 1, i + 1})
	}
	i, j := 0, 0
	for i < nn || j < mm {
		switch {
		case i < nn && j < mm && eq(xs[i], ys[j]):
			ops = append(ops, diffOp{' ', xs[i], pre + i + 1, pre + j + 1})
			i++
			j++
		case i < nn && (j >= mm || dp[i+1][j] >= dp[i][j+1]):
			ops = append(ops, diffOp{'-', xs[i], pre + i + 1, 0})
			i++
		default:
			ops = append(ops, diffOp{'+', ys[j], 0, pre + j + 1})
			j++
		}
	}
	for k := 0; k < suf; k++ {
		ops = append(ops, diffOp{' ', x[n-suf+k], n - suf + k + 1, m - suf + k + 1})
	}
	return ops
}

func biDiff(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-u -U,--unified= -q,--brief -i,--ignore-case -w,--ignore-all-space -b -r,--recursive -s,--report-identical-files -c -y --color= -N -B", true)
	if !ok {
		return 2
	}
	if len(o.Args) != 2 {
		return c.Errorf("usage: diff [OPTION]... FILE1 FILE2")
	}
	ctxLines := 3
	if o.HasVal("U") {
		fmt.Sscan(o.Val("U", "3"), &ctxLines)
	}
	if o.Num != "" {
		fmt.Sscan(o.Num, &ctxLines)
	}
	unified := o.Has("u") || o.HasVal("U") || o.Num != ""
	eq := func(a, b string) bool {
		if o.Has("w") {
			a, b = strings.Join(strings.Fields(a), ""), strings.Join(strings.Fields(b), "")
		} else if o.Has("b") {
			a, b = strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " ")
		}
		if o.Has("i") {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	differ := false
	var diffPair func(p1, p2 string)
	diffPair = func(p1, p2 string) {
		f1, e1 := os.Stat(p1)
		f2, e2 := os.Stat(p2)
		if e1 != nil || e2 != nil {
			if e1 != nil {
				fmt.Fprintf(c.Err, "diff: %s: %s\n", p1, errText(e1))
			}
			if e2 != nil {
				fmt.Fprintf(c.Err, "diff: %s: %s\n", p2, errText(e2))
			}
			differ = true
			return
		}
		if f1.IsDir() && f2.IsDir() {
			if !o.Has("r") {
				c.Emitf("diff: %s: Is a directory", p1)
				return
			}
			names := map[string]bool{}
			for _, d := range []string{p1, p2} {
				ents, _ := os.ReadDir(d)
				for _, e := range ents {
					names[e.Name()] = true
				}
			}
			var sorted []string
			for n := range names {
				sorted = append(sorted, n)
			}
			sortStrings(sorted)
			for _, n := range sorted {
				a1, a2 := filepath.Join(p1, n), filepath.Join(p2, n)
				_, ea := os.Stat(a1)
				_, eb := os.Stat(a2)
				switch {
				case ea != nil:
					c.Emitf("Only in %s: %s", p2, n)
					differ = true
				case eb != nil:
					c.Emitf("Only in %s: %s", p1, n)
					differ = true
				default:
					diffPair(a1, a2)
				}
			}
			return
		}
		d1, _ := os.ReadFile(p1)
		d2, _ := os.ReadFile(p2)
		x, y := splitLines(string(d1)), splitLines(string(d2))
		ops := lcsDiff(x, y, eq)
		has := false
		for _, op := range ops {
			if op.op != ' ' {
				has = true
				break
			}
		}
		if !has {
			if o.Has("s") {
				c.Emitf("Files %s and %s are identical", p1, p2)
			}
			return
		}
		differ = true
		if o.Has("q") {
			c.Emitf("Files %s and %s differ", p1, p2)
			return
		}
		if o.Has("r") {
			c.Emitf("diff -r %s %s", p1, p2)
		}
		if unified {
			t1 := f1.ModTime().Format("2006-01-02 15:04:05.000000000 -0700")
			t2 := f2.ModTime().Format("2006-01-02 15:04:05.000000000 -0700")
			c.Emitf("--- %s\t%s", p1, t1)
			c.Emitf("+++ %s\t%s", p2, t2)
			printUnified(c, ops, ctxLines)
		} else {
			printNormal(c, ops)
		}
	}
	diffPair(o.Args[0], o.Args[1])
	if differ {
		return 1
	}
	return 0
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func printUnified(c *Ctx, ops []diffOp, ctx int) {
	n := len(ops)
	i := 0
	for i < n {
		// find next change
		for i < n && ops[i].op == ' ' {
			i++
		}
		if i >= n {
			return
		}
		start := max(i-ctx, 0)
		end := i
		// extend over changes, merging hunks whose gap <= 2*ctx
		for {
			j := end
			for j < n && ops[j].op != ' ' {
				j++
			}
			end = j
			k := j
			for k < n && ops[k].op == ' ' {
				k++
			}
			if k < n && k-j <= 2*ctx {
				end = k
				continue
			}
			end = min(j+ctx, n)
			break
		}
		oldStart, newStart, oldCnt, newCnt := 0, 0, 0, 0
		for _, op := range ops[start:end] {
			if op.op != '+' {
				if oldStart == 0 {
					oldStart = op.a
				}
				oldCnt++
			}
			if op.op != '-' {
				if newStart == 0 {
					newStart = op.b
				}
				newCnt++
			}
		}
		fix := func(s, cnt int, other int) int {
			if s == 0 {
				// empty range: line before
				return other
			}
			return s
		}
		if oldCnt == 0 {
			oldStart = fix(oldStart, oldCnt, ops[start].a-1)
		}
		if newCnt == 0 {
			newStart = fix(newStart, newCnt, ops[start].b-1)
		}
		rng := func(s, cnt int) string {
			if cnt == 1 {
				return fmt.Sprint(s)
			}
			return fmt.Sprintf("%d,%d", s, cnt)
		}
		c.Emitf("@@ -%s +%s @@", rng(oldStart, oldCnt), rng(newStart, newCnt))
		for _, op := range ops[start:end] {
			c.Emit(string(op.op) + op.text)
		}
		i = end
	}
}

func printNormal(c *Ctx, ops []diffOp) {
	i := 0
	n := len(ops)
	lastA, lastB := 0, 0
	for i < n {
		if ops[i].op == ' ' {
			lastA, lastB = ops[i].a, ops[i].b
			i++
			continue
		}
		j := i
		var del, add []diffOp
		for j < n && ops[j].op != ' ' {
			if ops[j].op == '-' {
				del = append(del, ops[j])
			} else {
				add = append(add, ops[j])
			}
			j++
		}
		rng := func(l []diffOp, last int, isA bool) string {
			if len(l) == 0 {
				return fmt.Sprint(last)
			}
			first, lst := l[0].a, l[len(l)-1].a
			if !isA {
				first, lst = l[0].b, l[len(l)-1].b
			}
			if first == lst {
				return fmt.Sprint(first)
			}
			return fmt.Sprintf("%d,%d", first, lst)
		}
		kind := "c"
		if len(del) == 0 {
			kind = "a"
		} else if len(add) == 0 {
			kind = "d"
		}
		c.Emitf("%s%s%s", rng(del, lastA, true), kind, rng(add, lastB, false))
		for _, d := range del {
			c.Emit("< " + d.text)
		}
		if len(del) > 0 && len(add) > 0 {
			c.Emit("---")
		}
		for _, d := range add {
			c.Emit("> " + d.text)
		}
		i = j
	}
}
