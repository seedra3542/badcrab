package shell

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Values are plain Go values: nil, string, int64, float64, bool, []any,
// *Record (ordered map / object) and *Block (script block).

// Record is an ordered property bag - badcrab's equivalent of a PowerShell object.
type Record struct {
	Keys  []string
	Vals  map[string]any
	Plain string // text used when the record is printed/piped to text tools
	Cols  bool   // Plain values may be laid out in columns (ls)
	Style string // ANSI prefix applied to Plain when printing to a colour terminal
}

func NewRecord() *Record { return &Record{Vals: map[string]any{}} }

func (r *Record) Set(k string, v any) *Record {
	if _, ok := r.Vals[k]; !ok {
		r.Keys = append(r.Keys, k)
	}
	r.Vals[k] = v
	return r
}

// Get does a case-insensitive property lookup.
func (r *Record) Get(k string) (any, bool) {
	if v, ok := r.Vals[k]; ok {
		return v, true
	}
	for _, kk := range r.Keys {
		if strings.EqualFold(kk, k) {
			return r.Vals[kk], true
		}
	}
	return nil, false
}

func (r *Record) Delete(k string) {
	for i, kk := range r.Keys {
		if strings.EqualFold(kk, k) {
			r.Keys = append(r.Keys[:i], r.Keys[i+1:]...)
			delete(r.Vals, kk)
			return
		}
	}
}

// Rec builds a record from alternating key/value pairs.
func Rec(kv ...any) *Record {
	r := NewRecord()
	for i := 0; i+1 < len(kv); i += 2 {
		r.Set(kv[i].(string), kv[i+1])
	}
	return r
}

// ToStr converts any value to its text form.
func ToStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		if x {
			return "True"
		}
		return "False"
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = ToStr(e)
		}
		return strings.Join(parts, " ")
	case *Record:
		if x.Plain != "" {
			return x.Plain
		}
		parts := make([]string, 0, len(x.Keys))
		for _, k := range x.Keys {
			parts = append(parts, ToStr(x.Vals[k]))
		}
		return strings.Join(parts, "\t")
	case *Block:
		return "{" + x.Src + "}"
	case error:
		return x.Error()
	}
	return fmt.Sprint(v)
}

// ToBool is PowerShell-ish truthiness.
func ToBool(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int64:
		return x != 0
	case float64:
		return x != 0
	case []any:
		if len(x) == 1 {
			return ToBool(x[0])
		}
		return len(x) > 0
	}
	return true
}

var numRe = regexp.MustCompile(`^\s*[-+]?(\d+(\.\d*)?|\.\d+)([eE][-+]?\d+)?\s*$`)

// ToNum converts to int64 or float64 when possible.
func ToNum(v any) (any, bool) {
	switch x := v.(type) {
	case int64, float64:
		return x, true
	case int:
		return int64(x), true
	case bool:
		if x {
			return int64(1), true
		}
		return int64(0), true
	case nil:
		return int64(0), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return int64(0), true
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if n, err := strconv.ParseInt(s[2:], 16, 64); err == nil {
				return n, true
			}
		}
		if numRe.MatchString(s) {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n, true
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f, true
			}
		}
	}
	return nil, false
}

func toFloat(n any) float64 {
	switch x := n.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	}
	return 0
}

func ToInt(v any) int64 {
	n, _ := ToNum(v)
	switch x := n.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	}
	return 0
}

// ToList flattens a value into a slice (scalars become one element).
func ToList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

// Compare orders two values (numbers numerically, otherwise case-insensitive text).
func Compare(a, b any) int {
	na, oka := ToNum(a)
	nb, okb := ToNum(b)
	_, sa := a.(string)
	_, sb := b.(string)
	if oka && okb && !(sa && sb) || (oka && okb && sa && sb) {
		fa, fb := toFloat(na), toFloat(nb)
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		}
		return 0
	}
	if ta, ok := a.(time.Time); ok {
		if tb, ok := b.(time.Time); ok {
			switch {
			case ta.Before(tb):
				return -1
			case ta.After(tb):
				return 1
			}
			return 0
		}
	}
	return strings.Compare(strings.ToLower(ToStr(a)), strings.ToLower(ToStr(b)))
}

func Equal(a, b any) bool {
	if _, ok := a.([]any); ok {
		return false
	}
	return Compare(a, b) == 0
}

// ---------------------------------------------------------------- formatting

// Format renders a list of output values the way the terminal shows them.
func Format(vals []any, width int, color bool) string {
	var sb strings.Builder
	i := 0
	for i < len(vals) {
		if r, ok := vals[i].(*Record); ok {
			j := i
			for j < len(vals) {
				if _, ok := vals[j].(*Record); !ok {
					break
				}
				j++
			}
			sb.WriteString(formatRecords(asRecords(vals[i:j]), width, color))
			i = j
			continue
		} else {
			_ = r
		}
		switch x := vals[i].(type) {
		case []any:
			sb.WriteString(Format(x, width, color))
		case *Block:
			sb.WriteString(ToStr(x) + "\n")
		default:
			sb.WriteString(ToStr(x))
			sb.WriteString("\n")
		}
		i++
	}
	return sb.String()
}

func asRecords(v []any) []*Record {
	out := make([]*Record, len(v))
	for i, x := range v {
		out[i] = x.(*Record)
	}
	return out
}

func formatRecords(rs []*Record, width int, color bool) string {
	var sb strings.Builder
	allPlain := true
	for _, r := range rs {
		if r.Plain == "" {
			allPlain = false
		}
	}
	if allPlain {
		names := make([]string, len(rs))
		for i, r := range rs {
			names[i] = r.Plain
			if color && r.Style != "" {
				names[i] = r.Style + r.Plain + "\x1b[0m"
			}
		}
		if rs[0].Cols {
			return columnize(names, width)
		}
		for _, n := range names {
			sb.WriteString(n + "\n")
		}
		return sb.String()
	}
	if len(rs) == 1 {
		r := rs[0]
		kw := 0
		for _, k := range r.Keys {
			if len(k) > kw {
				kw = len(k)
			}
		}
		for _, k := range r.Keys {
			sb.WriteString(fmt.Sprintf("%-*s : %s\n", kw, k, oneLine(r.Vals[k])))
		}
		sb.WriteString("\n")
		return sb.String()
	}
	// table: union of keys in first-seen order
	var cols []string
	seen := map[string]bool{}
	for _, r := range rs {
		for _, k := range r.Keys {
			if !seen[k] {
				seen[k] = true
				cols = append(cols, k)
			}
		}
	}
	widths := make([]int, len(cols))
	cells := make([][]string, len(rs))
	for i, c := range cols {
		widths[i] = len(c)
	}
	rightAlign := make([]bool, len(cols))
	for ri, r := range rs {
		cells[ri] = make([]string, len(cols))
		for ci, c := range cols {
			v, _ := r.Get(c)
			s := oneLine(v)
			cells[ri][ci] = s
			if l := runeLen(s); l > widths[ci] {
				widths[ci] = l
			}
			switch v.(type) {
			case int64, float64:
				rightAlign[ci] = true
			}
		}
	}
	line := func(f func(i int) string) {
		var parts []string
		for i := range cols {
			s := f(i)
			pad := widths[i] - runeLen(s)
			if pad < 0 {
				pad = 0
			}
			if rightAlign[i] {
				parts = append(parts, strings.Repeat(" ", pad)+s)
			} else {
				parts = append(parts, s+strings.Repeat(" ", pad))
			}
		}
		sb.WriteString(strings.TrimRight(strings.Join(parts, "  "), " ") + "\n")
	}
	line(func(i int) string { return cols[i] })
	line(func(i int) string { return strings.Repeat("-", len(cols[i])) })
	for ri := range rs {
		line(func(i int) string { return cells[ri][i] })
	}
	sb.WriteString("\n")
	return sb.String()
}

func oneLine(v any) string {
	switch x := v.(type) {
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = oneLine(e)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case *Record:
		parts := make([]string, 0, len(x.Keys))
		for _, k := range x.Keys {
			parts = append(parts, k+"="+oneLine(x.Vals[k]))
		}
		return "@{" + strings.Join(parts, "; ") + "}"
	}
	return strings.ReplaceAll(ToStr(v), "\n", " ")
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func runeLen(s string) int { return len([]rune(ansiRe.ReplaceAllString(s, ""))) }

func columnize(names []string, width int) string {
	if len(names) == 0 {
		return ""
	}
	if width <= 0 {
		width = 80
	}
	n := len(names)
	lens := make([]int, n)
	for i, s := range names {
		lens[i] = runeLen(s)
	}
	// find the largest number of columns whose rows fit the terminal width
	bestCols, bestRows := 1, n
	var bestW []int
	for cols := min(n, width/3+1); cols >= 1; cols-- {
		rows := (n + cols - 1) / cols
		ws := make([]int, cols)
		total := 0
		for c := 0; c < cols; c++ {
			for r := 0; r < rows; r++ {
				if i := c*rows + r; i < n && lens[i] > ws[c] {
					ws[c] = lens[i]
				}
			}
			total += ws[c] + 2
		}
		if total-2 <= width || cols == 1 {
			bestCols, bestRows, bestW = cols, rows, ws
			break
		}
	}
	var sb strings.Builder
	for r := 0; r < bestRows; r++ {
		for c := 0; c < bestCols; c++ {
			i := c*bestRows + r
			if i >= n {
				continue
			}
			sb.WriteString(names[i])
			if next := (c+1)*bestRows + r; c < bestCols-1 && next < n {
				sb.WriteString(strings.Repeat(" ", bestW[c]-lens[i]+2))
			}
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// SortValues sorts by an optional property.
func SortValues(vals []any, prop string, desc bool) {
	key := func(v any) any {
		if prop == "" {
			return v
		}
		if r, ok := v.(*Record); ok {
			x, _ := r.Get(prop)
			return x
		}
		return v
	}
	sort.SliceStable(vals, func(i, j int) bool {
		c := Compare(key(vals[i]), key(vals[j]))
		if desc {
			return c > 0
		}
		return c < 0
	})
}

func fileInfoRecord(name string, fi os.FileInfo) *Record {
	mode := fi.Mode()
	r := Rec("Mode", modeString(mode), "LastWriteTime", fi.ModTime(), "Length", fi.Size(), "Name", name)
	if fi.IsDir() {
		r.Vals["Length"] = int64(0)
	}
	return r
}

func modeString(m os.FileMode) string {
	s := m.String() // e.g. -rw-r--r--, drwxr-xr-x, Lrwxrwxrwx
	if len(s) == 11 || len(s) == 10 {
		return strings.Replace(s, "L", "l", 1)
	}
	return s
}
