package shell

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func init() {
	reg("where", "where PROP -op VALUE | where {block}", "Filter pipeline objects (Where-Object).", biWhere)
	regAlias([]string{"?", "where-object"}, "where")
	reg("foreach", "foreach {block} | foreach PROP", "Run a block for each pipeline object (ForEach-Object).", biForeach)
	regAlias([]string{"%", "foreach-object"}, "foreach")
	reg("select", "select [-First n] [-Last n] [-Skip n] [-Unique] [-ExpandProperty p] PROP,...", "Choose properties or items (Select-Object).", biSelect)
	regAlias([]string{"select-object"}, "select")
	reg("sort-object", "sort-object [-Property] PROP [-Descending] [-Unique]", "Sort objects by property.", biSortObject)
	reg("group", "group PROP", "Group objects by property (Group-Object).", biGroup)
	regAlias([]string{"group-object"}, "group")
	reg("measure", "measure [-Sum] [-Average] [-Minimum] [-Maximum] [-Property p]", "Compute statistics (Measure-Object).", biMeasure)
	regAlias([]string{"measure-object"}, "measure")
	reg("first", "first [n]", "Take the first n items.", func(c *Ctx, a []any) int {
		n := 1
		if len(a) > 0 {
			n = int(ToInt(a[0]))
		}
		for i, v := range c.In {
			if i >= n {
				break
			}
			c.Emit(v)
		}
		return 0
	})
	reg("last", "last [n]", "Take the last n items.", func(c *Ctx, a []any) int {
		n := 1
		if len(a) > 0 {
			n = int(ToInt(a[0]))
		}
		start := max(len(c.In)-n, 0)
		for _, v := range c.In[start:] {
			c.Emit(v)
		}
		return 0
	})
	reg("skip", "skip n", "Skip the first n items.", func(c *Ctx, a []any) int {
		n := 0
		if len(a) > 0 {
			n = int(ToInt(a[0]))
		}
		for i, v := range c.In {
			if i >= n {
				c.Emit(v)
			}
		}
		return 0
	})
	reg("unique", "unique", "Remove duplicate items.", func(c *Ctx, a []any) int {
		seen := map[string]bool{}
		for _, v := range c.In {
			k := ToStr(v)
			if !seen[k] {
				seen[k] = true
				c.Emit(v)
			}
		}
		return 0
	})
	reg("count", "count", "Count pipeline items.", func(c *Ctx, a []any) int { c.Emit(int64(len(c.In))); return 0 })
	reg("format-table", "format-table [PROP,...]", "Show objects as a table.", func(c *Ctx, a []any) int { return formatObjs(c, a, false) })
	regAlias([]string{"ft"}, "format-table")
	reg("format-list", "format-list [PROP,...]", "Show objects as a list.", func(c *Ctx, a []any) int { return formatObjs(c, a, true) })
	regAlias([]string{"fl"}, "format-list")
	reg("out-null", "out-null", "Discard output.", func(c *Ctx, a []any) int { return 0 })
	reg("out-string", "out-string", "Render input as one string.", func(c *Ctx, a []any) int {
		c.Emit(strings.TrimRight(Format(c.In, c.Sh.width(), false), "\n"))
		return 0
	})
	reg("out-host", "out-host", "Write to the terminal.", func(c *Ctx, a []any) int {
		for _, v := range c.In {
			c.Emit(v)
		}
		return 0
	})
	reg("write-output", "write-output value...", "Send values down the pipeline.", func(c *Ctx, a []any) int {
		for _, v := range a {
			c.Emit(v)
		}
		return 0
	})
	reg("write-host", "write-host text...", "Write text to the terminal.", func(c *Ctx, a []any) int {
		var parts []string
		for i := 0; i < len(a); i++ {
			s := ToStr(a[i])
			if strings.EqualFold(s, "-ForegroundColor") || strings.EqualFold(s, "-BackgroundColor") || strings.EqualFold(s, "-Separator") {
				i++
				continue
			}
			if strings.EqualFold(s, "-NoNewline") {
				continue
			}
			parts = append(parts, s)
		}
		c.Emit(strings.Join(parts, " "))
		return 0
	})
	reg("write-error", "write-error text", "Write to standard error.", func(c *Ctx, a []any) int {
		fmt.Fprintln(c.Err, strings.Join(strs(a), " "))
		return 1
	})
	regAlias([]string{"write-warning"}, "write-error")
	reg("read-host", "read-host [prompt]", "Read a line from the console.", func(c *Ctx, a []any) int {
		args := []any{"-p"}
		p := ""
		if len(a) > 0 {
			p = ToStr(a[0]) + ": "
		}
		args = append(args, p, "__readhost")
		biRead(c, args)
		c.Emit(lookup(c.Fr.sc, "__readhost"))
		return 0
	})
	reg("to-json", "to-json [-Compress]", "Convert objects to JSON (ConvertTo-Json).", func(c *Ctx, a []any) int {
		compress := false
		for _, x := range strs(a) {
			if strings.EqualFold(x, "-compress") || x == "-c" {
				compress = true
			}
		}
		var v any = c.In
		if len(c.In) == 1 {
			v = c.In[0]
		}
		var sb strings.Builder
		encodeJSON(&sb, v, 0, !compress)
		c.Emit(sb.String())
		return 0
	})
	regAlias([]string{"convertto-json"}, "to-json")
	reg("from-json", "from-json [text]", "Parse JSON text into objects (ConvertFrom-Json).", func(c *Ctx, a []any) int {
		text := strings.Join(strs(a), " ")
		if c.HasIn {
			text = strings.Join(valuesToLines(c.In), "\n")
		}
		dec := json.NewDecoder(strings.NewReader(text))
		for {
			v, err := decodeJSON(dec)
			if err == io.EOF {
				break
			}
			if err != nil {
				return c.Errorf("invalid JSON: %v", err)
			}
			if l, ok := v.([]any); ok {
				for _, x := range l {
					c.Emit(x)
				}
			} else {
				c.Emit(v)
			}
		}
		return 0
	})
	regAlias([]string{"convertfrom-json", "jq"}, "from-json")
	reg("from-csv", "from-csv [-Delimiter ,]", "Parse CSV into objects (ConvertFrom-Csv / Import-Csv).", func(c *Ctx, a []any) int {
		delim := ','
		var file string
		for i := 0; i < len(a); i++ {
			s := ToStr(a[i])
			if strings.EqualFold(s, "-delimiter") && i+1 < len(a) {
				i++
				delim = []rune(ToStr(a[i]))[0]
			} else if !strings.HasPrefix(s, "-") {
				file = s
			}
		}
		var r io.Reader
		if file != "" {
			f, err := os.Open(file)
			if err != nil {
				return c.Errorf("%s: %s", file, errText(err))
			}
			defer f.Close()
			r = f
		} else {
			r = strings.NewReader(strings.Join(c.Lines(), "\n"))
		}
		cr := csv.NewReader(r)
		cr.Comma = delim
		cr.FieldsPerRecord = -1
		rows, err := cr.ReadAll()
		if err != nil {
			return c.Errorf("%v", err)
		}
		if len(rows) == 0 {
			return 0
		}
		for _, row := range rows[1:] {
			rec := NewRecord()
			for i, h := range rows[0] {
				v := ""
				if i < len(row) {
					v = row[i]
				}
				rec.Set(h, v)
			}
			c.Emit(rec)
		}
		return 0
	})
	regAlias([]string{"convertfrom-csv", "import-csv"}, "from-csv")
	reg("to-csv", "to-csv", "Convert objects to CSV (ConvertTo-Csv).", func(c *Ctx, a []any) int {
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		var cols []string
		for i, v := range c.In {
			r, ok := v.(*Record)
			if !ok {
				continue
			}
			if i == 0 {
				cols = r.Keys
				w.Write(cols)
			}
			row := make([]string, len(cols))
			for j, k := range cols {
				x, _ := r.Get(k)
				row[j] = ToStr(x)
			}
			w.Write(row)
		}
		w.Flush()
		c.Emit(strings.TrimRight(buf.String(), "\n"))
		return 0
	})
	regAlias([]string{"convertto-csv", "export-csv"}, "to-csv")
	reg("set-content", "set-content PATH value...", "Write text to a file (Set-Content).", func(c *Ctx, a []any) int { return writeContent(c, a, false) })
	regAlias([]string{"out-file"}, "set-content")
	reg("add-content", "add-content PATH value...", "Append text to a file (Add-Content).", func(c *Ctx, a []any) int { return writeContent(c, a, true) })
	reg("join-path", "join-path PATH CHILD...", "Combine path parts.", func(c *Ctx, a []any) int {
		c.Emit(filepath.Join(strs(a)...))
		return 0
	})
	reg("split-path", "split-path [-Leaf] PATH", "Split a path.", func(c *Ctx, a []any) int {
		leaf := false
		p := ""
		for _, s := range strs(a) {
			if strings.EqualFold(s, "-leaf") {
				leaf = true
			} else if !strings.HasPrefix(s, "-") {
				p = s
			}
		}
		if leaf {
			c.Emit(filepath.Base(p))
		} else {
			c.Emit(filepath.Dir(p))
		}
		return 0
	})
	reg("get-random", "get-random [-Maximum n]", "Random number.", func(c *Ctx, a []any) int {
		max := int64(32768)
		for _, s := range a {
			if n, ok := ToNum(s); ok {
				max = ToInt(n)
			}
		}
		c.Emit(randInt() % max)
		return 0
	})
	regAlias([]string{"random"}, "get-random")
	reg("shuf", "shuf [-n N] [file]", "Shuffle lines.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-n,--head-count= -e", false)
		if !ok {
			return 2
		}
		ins, st := c.Inputs(o.Args)
		var lines []string
		for _, in := range ins {
			lines = append(lines, in.Lines...)
		}
		for i := len(lines) - 1; i > 0; i-- {
			j := int(randInt() % int64(i+1))
			lines[i], lines[j] = lines[j], lines[i]
		}
		if o.HasVal("n") {
			n, _ := strconv.Atoi(o.Val("n", "0"))
			if n < len(lines) {
				lines = lines[:n]
			}
		}
		for _, l := range lines {
			c.Emit(l)
		}
		return st
	})
	reg("date", "date [+FORMAT] | get-date [-Format F]", "Show the date and time.", biDate)
	regAlias([]string{"get-date"}, "date")
	reg("cal", "cal [month] [year]", "Display a calendar.", biCal)
	reg("get-variable", "get-variable name", "Get a variable.", func(c *Ctx, a []any) int {
		for _, n := range strs(a) {
			c.Emit(c.Sh.lookupVar(n, c.Fr))
		}
		return 0
	})
	reg("set-variable", "set-variable name value", "Set a variable.", func(c *Ctx, a []any) int {
		if len(a) >= 2 {
			c.Fr.sc.Set(ToStr(a[0]), a[1])
		}
		return 0
	})
	reg("set-alias", "set-alias name value", "Define an alias.", func(c *Ctx, a []any) int {
		if len(a) >= 2 {
			c.Sh.Aliases[ToStr(a[0])] = ToStr(a[1])
		}
		return 0
	})
	reg("new-object", "new-object", "Create an empty object.", func(c *Ctx, a []any) int { c.Emit(NewRecord()); return 0 })
	reg("get-member", "get-member", "List properties of piped objects.", func(c *Ctx, a []any) int {
		for _, v := range c.In {
			if r, ok := v.(*Record); ok {
				for _, k := range r.Keys {
					c.Emit(Rec("Name", k, "Type", typeName(r.Vals[k])))
				}
				break
			}
		}
		return 0
	})
	regAlias([]string{"gm"}, "get-member")
}

func writeContent(c *Ctx, a []any, appendMode bool) int {
	var path string
	var vals []string
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch strings.ToLower(s) {
		case "-path", "-filepath", "-literalpath":
			if i+1 < len(a) {
				i++
				path = ToStr(a[i])
			}
			continue
		case "-value":
			if i+1 < len(a) {
				i++
				vals = append(vals, ToStr(a[i]))
			}
			continue
		case "-append":
			appendMode = true
			continue
		case "-force", "-encoding", "-nonewline":
			if strings.EqualFold(s, "-encoding") {
				i++
			}
			continue
		}
		if path == "" {
			path = s
		} else {
			vals = append(vals, s)
		}
	}
	if path == "" {
		return c.Errorf("missing path")
	}
	var lines []string
	if len(vals) > 0 {
		lines = vals
	} else if c.HasIn {
		lines = valuesToLines([]any{Format(c.In, 200, false)})
		lines = splitLines(Format(c.In, 200, false))
	}
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if appendMode {
		flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	f, err := os.OpenFile(path, flag, 0o644)
	if err != nil {
		return c.Errorf("%s: %s", path, errText(err))
	}
	defer f.Close()
	for _, l := range lines {
		fmt.Fprintln(f, l)
	}
	return 0
}

// ---- where / foreach / select

func propOf(v any, name string) any {
	if r, ok := v.(*Record); ok {
		x, _ := r.Get(name)
		return x
	}
	if name == "" {
		return v
	}
	return nil
}

func biWhere(c *Ctx, a []any) int {
	if len(a) == 0 {
		for _, v := range c.In {
			if ToBool(v) {
				c.Emit(v)
			}
		}
		return 0
	}
	if b, ok := a[0].(*Block); ok {
		for _, v := range c.In {
			if ToBool(lastOf(c.Sh.callBlock(b, c.Fr, v))) {
				c.Emit(v)
			}
		}
		return 0
	}
	prop := ToStr(a[0])
	if len(a) == 1 {
		for _, v := range c.In {
			if ToBool(propOf(v, prop)) {
				c.Emit(v)
			}
		}
		return 0
	}
	op := strings.TrimPrefix(strings.ToLower(ToStr(a[1])), "-")
	var val any
	if len(a) > 2 {
		val = a[2]
		if len(a) > 3 {
			val = a[2:]
		}
	}
	if strings.HasPrefix(prop, "-") { // where -gt 5 : operate on the item itself
		op = strings.TrimPrefix(strings.ToLower(prop), "-")
		val = a[1]
		prop = ""
	}
	if !cmpOps[op] && !(len(op) > 1 && cmpOps[op[1:]]) {
		return c.Errorf("unknown operator '%s'", ToStr(a[1]))
	}
	for _, v := range c.In {
		res := c.Sh.binop(op, propOf(v, prop), val)
		if ToBool(res) {
			c.Emit(v)
		}
	}
	return 0
}

func biForeach(c *Ctx, a []any) int {
	if len(a) == 0 {
		return c.Errorf("missing script block")
	}
	if b, ok := a[0].(*Block); ok {
		for _, v := range c.In {
			c.Sh.checkInterrupt()
			for _, o := range c.Sh.callBlock(b, c.Fr, v) {
				c.Emit(o)
			}
		}
		return 0
	}
	name := ToStr(a[0])
	for _, v := range c.In {
		if p, ok := c.Sh.getProp(v, name); ok {
			c.Emit(p)
		} else if len(a) > 1 || strings.HasSuffix(name, "()") {
			c.Emit(c.Sh.callMethod(v, strings.TrimSuffix(name, "()"), a[1:], c.Fr))
		}
	}
	return 0
}

func splitProps(args []any) []string {
	var out []string
	for _, a := range args {
		if l, ok := a.([]any); ok {
			for _, x := range l {
				out = append(out, ToStr(x))
			}
			continue
		}
		for _, p := range strings.Split(ToStr(a), ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func biSelect(c *Ctx, a []any) int {
	var props []string
	first, last, skip := -1, -1, 0
	unique := false
	expand := ""
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		next := func() any {
			if i+1 < len(a) {
				i++
				return a[i]
			}
			return nil
		}
		switch strings.ToLower(s) {
		case "-first", "-head":
			first = int(ToInt(next()))
		case "-last", "-tail":
			last = int(ToInt(next()))
		case "-skip":
			skip = int(ToInt(next()))
		case "-unique":
			unique = true
		case "-expandproperty":
			expand = ToStr(next())
		case "-property":
			props = append(props, splitProps([]any{next()})...)
		default:
			props = append(props, splitProps([]any{a[i]})...)
		}
	}
	items := c.In
	if skip > 0 {
		items = items[min(skip, len(items)):]
	}
	if first >= 0 && first < len(items) {
		items = items[:first]
	}
	if last >= 0 && last < len(items) {
		items = items[len(items)-last:]
	}
	seen := map[string]bool{}
	for _, v := range items {
		var out any = v
		switch {
		case expand != "":
			out = propOf(v, expand)
		case len(props) > 0:
			r := NewRecord()
			for _, p := range props {
				if p == "*" {
					if src, ok := v.(*Record); ok {
						for _, k := range src.Keys {
							r.Set(k, src.Vals[k])
						}
					}
					continue
				}
				x, ok := c.Sh.getProp(v, p)
				if !ok {
					x = nil
				}
				name := p
				if src, ok := v.(*Record); ok {
					for _, k := range src.Keys {
						if strings.EqualFold(k, p) {
							name = k
						}
					}
				}
				r.Set(name, x)
			}
			out = r
		}
		if unique {
			k := ToStr(out)
			if r, ok := out.(*Record); ok {
				k = Format([]any{r}, 1000, false)
			}
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		c.Emit(out)
	}
	return 0
}

func biSortObject(c *Ctx, a []any) int {
	var props []string
	desc, unique := false, false
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch strings.ToLower(s) {
		case "-descending", "-desc", "-r":
			desc = true
		case "-unique", "-u":
			unique = true
		case "-property", "-p", "-key":
			if i+1 < len(a) {
				i++
				props = append(props, splitProps([]any{a[i]})...)
			}
		case "-n", "-numeric", "-casesensitive", "-ascending":
		default:
			props = append(props, splitProps([]any{a[i]})...)
		}
	}
	items := append([]any{}, c.In...)
	if len(props) == 0 {
		props = []string{""}
	}
	sort.SliceStable(items, func(i, j int) bool {
		for _, p := range props {
			cmp := Compare(propOf(items[i], p), propOf(items[j], p))
			if cmp != 0 {
				if desc {
					return cmp > 0
				}
				return cmp < 0
			}
		}
		return false
	})
	seen := map[string]bool{}
	for _, v := range items {
		if unique {
			k := ToStr(propOf(v, props[0]))
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		c.Emit(v)
	}
	return 0
}

func biGroup(c *Ctx, a []any) int {
	prop := ""
	if len(a) > 0 {
		prop = splitProps(a[:1])[0]
	}
	type grp struct {
		name  string
		items []any
	}
	var groups []*grp
	idx := map[string]*grp{}
	for _, v := range c.In {
		k := ToStr(propOf(v, prop))
		g, ok := idx[strings.ToLower(k)]
		if !ok {
			g = &grp{name: k}
			idx[strings.ToLower(k)] = g
			groups = append(groups, g)
		}
		g.items = append(g.items, v)
	}
	for _, g := range groups {
		c.Emit(Rec("Count", int64(len(g.items)), "Name", g.name, "Group", g.items))
	}
	return 0
}

func biMeasure(c *Ctx, a []any) int {
	prop := ""
	want := map[string]bool{}
	for i := 0; i < len(a); i++ {
		s := strings.ToLower(ToStr(a[i]))
		switch s {
		case "-property", "-p":
			if i+1 < len(a) {
				i++
				prop = ToStr(a[i])
			}
		case "-sum", "-average", "-minimum", "-maximum", "-min", "-max", "-avg":
			want[s] = true
		case "-line", "-lines", "-l":
			want["-line"] = true
		case "-word", "-words", "-w":
			want["-word"] = true
		case "-character", "-c", "-char":
			want["-char"] = true
		}
	}
	r := NewRecord()
	r.Set("Count", int64(len(c.In)))
	var nums []float64
	allInt := true
	for _, v := range c.In {
		x := propOf(v, prop)
		if n, ok := ToNum(x); ok {
			if _, isI := n.(int64); !isI {
				allInt = false
			}
			nums = append(nums, toFloat(n))
		}
	}
	conv := func(f float64) any {
		if allInt {
			return int64(f)
		}
		return f
	}
	sum := 0.0
	mn, mx := math.Inf(1), math.Inf(-1)
	for _, n := range nums {
		sum += n
		mn, mx = math.Min(mn, n), math.Max(mx, n)
	}
	if want["-sum"] {
		r.Set("Sum", conv(sum))
	}
	if want["-average"] || want["-avg"] {
		if len(nums) > 0 {
			r.Set("Average", sum/float64(len(nums)))
		}
	}
	if want["-minimum"] || want["-min"] {
		if len(nums) > 0 {
			r.Set("Minimum", conv(mn))
		}
	}
	if want["-maximum"] || want["-max"] {
		if len(nums) > 0 {
			r.Set("Maximum", conv(mx))
		}
	}
	if want["-line"] || want["-word"] || want["-char"] {
		text := strings.Join(valuesToLines(c.In), "\n")
		r = NewRecord()
		if want["-line"] {
			r.Set("Lines", int64(len(c.In)))
		}
		if want["-word"] {
			r.Set("Words", int64(len(strings.Fields(text))))
		}
		if want["-char"] {
			r.Set("Characters", int64(len(text)))
		}
	}
	c.Emit(r)
	return 0
}

func formatObjs(c *Ctx, a []any, list bool) int {
	props := splitProps(a)
	var recs []*Record
	for _, v := range c.In {
		r, ok := v.(*Record)
		if !ok {
			c.Emit(v)
			continue
		}
		cp := NewRecord()
		if len(props) > 0 {
			for _, p := range props {
				x, _ := r.Get(p)
				cp.Set(p, x)
			}
		} else {
			for _, k := range r.Keys {
				cp.Set(k, r.Vals[k])
			}
		}
		recs = append(recs, cp)
	}
	if list {
		for _, r := range recs {
			c.Emit(Format([]any{r}, c.Sh.width(), false))
		}
		return 0
	}
	vals := make([]any, len(recs))
	for i, r := range recs {
		vals[i] = r
	}
	if len(recs) == 1 {
		// force table layout for a single record
		recs = append(recs, nil)
		vals = []any{}
		c.Emit(strings.TrimRight(formatRecordsTable(recs[:1], c.Sh.width()), "\n"))
		return 0
	}
	for _, v := range vals {
		c.Emit(v)
	}
	return 0
}

func formatRecordsTable(rs []*Record, width int) string {
	two := []*Record{rs[0], rs[0]}
	s := formatRecords(two, width, false)
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) >= 3 {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n") + "\n"
}

// ---- JSON

func encodeJSON(sb *strings.Builder, v any, depth int, pretty bool) {
	nl := func(d int) {
		if pretty {
			sb.WriteString("\n" + strings.Repeat("  ", d))
		}
	}
	switch x := v.(type) {
	case nil:
		sb.WriteString("null")
	case bool:
		sb.WriteString(strconv.FormatBool(x))
	case int64:
		sb.WriteString(strconv.FormatInt(x, 10))
	case float64:
		sb.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
	case string:
		b, _ := json.Marshal(x)
		sb.Write(b)
	case time.Time:
		b, _ := json.Marshal(x.Format(time.RFC3339))
		sb.Write(b)
	case []any:
		if len(x) == 0 {
			sb.WriteString("[]")
			return
		}
		sb.WriteString("[")
		for i, e := range x {
			if i > 0 {
				sb.WriteString(",")
			}
			nl(depth + 1)
			encodeJSON(sb, e, depth+1, pretty)
		}
		nl(depth)
		sb.WriteString("]")
	case *Record:
		if len(x.Keys) == 0 {
			sb.WriteString("{}")
			return
		}
		sb.WriteString("{")
		for i, k := range x.Keys {
			if i > 0 {
				sb.WriteString(",")
			}
			nl(depth + 1)
			b, _ := json.Marshal(k)
			sb.Write(b)
			sb.WriteString(":")
			if pretty {
				sb.WriteString(" ")
			}
			encodeJSON(sb, x.Vals[k], depth+1, pretty)
		}
		nl(depth)
		sb.WriteString("}")
	default:
		b, _ := json.Marshal(ToStr(x))
		sb.Write(b)
	}
}

func decodeJSON(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			r := NewRecord()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeJSON(dec)
				if err != nil {
					return nil, err
				}
				r.Set(kt.(string), v)
			}
			dec.Token()
			return r, nil
		case '[':
			out := []any{}
			for dec.More() {
				v, err := decodeJSON(dec)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			}
			dec.Token()
			return out, nil
		}
	case float64:
		if t == math.Trunc(t) && math.Abs(t) < 1e15 {
			return int64(t), nil
		}
		return t, nil
	case string, bool, nil:
		return t, nil
	}
	return nil, fmt.Errorf("unexpected token")
}

// ---- date / cal

func strftime(t time.Time, f string) string {
	var sb strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' || i+1 >= len(f) {
			sb.WriteByte(f[i])
			continue
		}
		i++
		switch f[i] {
		case 'Y':
			sb.WriteString(t.Format("2006"))
		case 'y':
			sb.WriteString(t.Format("06"))
		case 'm':
			sb.WriteString(t.Format("01"))
		case 'd':
			sb.WriteString(t.Format("02"))
		case 'e':
			sb.WriteString(t.Format("_2"))
		case 'H':
			sb.WriteString(t.Format("15"))
		case 'I':
			sb.WriteString(t.Format("03"))
		case 'M':
			sb.WriteString(t.Format("04"))
		case 'S':
			sb.WriteString(t.Format("05"))
		case 'p':
			sb.WriteString(t.Format("PM"))
		case 'A':
			sb.WriteString(t.Format("Monday"))
		case 'a':
			sb.WriteString(t.Format("Mon"))
		case 'B':
			sb.WriteString(t.Format("January"))
		case 'b', 'h':
			sb.WriteString(t.Format("Jan"))
		case 'Z':
			sb.WriteString(t.Format("MST"))
		case 'z':
			sb.WriteString(t.Format("-0700"))
		case 's':
			sb.WriteString(strconv.FormatInt(t.Unix(), 10))
		case 'j':
			sb.WriteString(fmt.Sprintf("%03d", t.YearDay()))
		case 'u':
			wd := int(t.Weekday())
			if wd == 0 {
				wd = 7
			}
			sb.WriteString(strconv.Itoa(wd))
		case 'w':
			sb.WriteString(strconv.Itoa(int(t.Weekday())))
		case 'F':
			sb.WriteString(t.Format("2006-01-02"))
		case 'T':
			sb.WriteString(t.Format("15:04:05"))
		case 'D':
			sb.WriteString(t.Format("01/02/06"))
		case 'R':
			sb.WriteString(t.Format("15:04"))
		case 'c':
			sb.WriteString(t.Format("Mon Jan _2 15:04:05 2006"))
		case 'N':
			sb.WriteString(fmt.Sprintf("%09d", t.Nanosecond()))
		case 'n':
			sb.WriteByte('\n')
		case 't':
			sb.WriteByte('\t')
		case '%':
			sb.WriteByte('%')
		default:
			sb.WriteByte('%')
			sb.WriteByte(f[i])
		}
	}
	return sb.String()
}

func biDate(c *Ctx, a []any) int {
	t := time.Now()
	format := ""
	utc := false
	ps := strings.EqualFold(c.Name, "get-date")
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case strings.HasPrefix(s, "+"):
			format = s[1:]
		case s == "-u" || s == "--utc":
			utc = true
		case (s == "-d" || s == "--date") && i+1 < len(a):
			i++
			d := ToStr(a[i])
			if v, ok := tryParseDate(d, t); ok {
				t = v
			} else {
				return c.Errorf("invalid date '%s'", d)
			}
		case strings.HasPrefix(s, "--date="):
			if v, ok := tryParseDate(s[7:], t); ok {
				t = v
			}
		case strings.EqualFold(s, "-format") || strings.EqualFold(s, "-uformat"):
			if i+1 < len(a) {
				i++
				format = dotnetToStrftime(ToStr(a[i]))
			}
		case strings.EqualFold(s, "-date") && i+1 < len(a):
			i++
			if v, ok := tryParseDate(ToStr(a[i]), t); ok {
				t = v
			}
		case s == "-I" || s == "--iso-8601":
			format = "%F"
		case s == "-R":
			format = "%a, %d %b %Y %H:%M:%S %z"
		}
	}
	if utc {
		t = t.UTC()
	}
	switch {
	case format != "":
		c.Emit(strftime(t, format))
	case ps:
		c.Emit(t)
	default:
		c.Emit(strftime(t, "%a %b %e %H:%M:%S %Z %Y"))
	}
	return 0
}

func dotnetToStrftime(f string) string {
	r := strings.NewReplacer("yyyy", "%Y", "MM", "%m", "dd", "%d", "HH", "%H", "mm", "%M", "ss", "%S", "tt", "%p", "hh", "%I")
	return r.Replace(f)
}

func tryParseDate(s string, now time.Time) (time.Time, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "now", "":
		return now, true
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), true
	case "tomorrow":
		return now.AddDate(0, 0, 1), true
	case "yesterday":
		return now.AddDate(0, 0, -1), true
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 {
		if n, err := strconv.Atoi(strings.TrimPrefix(fields[0], "+")); err == nil {
			unit := strings.TrimSuffix(strings.ToLower(fields[1]), "s")
			ago := len(fields) > 2 && fields[2] == "ago"
			if ago {
				n = -n
			}
			switch unit {
			case "second":
				return now.Add(time.Duration(n) * time.Second), true
			case "minute":
				return now.Add(time.Duration(n) * time.Minute), true
			case "hour":
				return now.Add(time.Duration(n) * time.Hour), true
			case "day":
				return now.AddDate(0, 0, n), true
			case "week":
				return now.AddDate(0, 0, 7*n), true
			case "month":
				return now.AddDate(0, n, 0), true
			case "year":
				return now.AddDate(n, 0, 0), true
			}
		}
	}
	for _, l := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "01/02/2006", "Jan 2 2006", "2 Jan 2006", "15:04"} {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, true
		}
	}
	return now, false
}

func biCal(c *Ctx, a []any) int {
	now := time.Now()
	month, year := int(now.Month()), now.Year()
	nums := []int{}
	for _, s := range strs(a) {
		if n, err := strconv.Atoi(s); err == nil {
			nums = append(nums, n)
		}
	}
	switch len(nums) {
	case 1:
		if nums[0] > 12 {
			year = nums[0]
		} else {
			month = nums[0]
		}
	case 2:
		month, year = nums[0], nums[1]
	}
	first := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.Local)
	title := first.Format("January 2006")
	pad := (20 - len(title)) / 2
	c.Emit(strings.Repeat(" ", pad) + title)
	c.Emit("Su Mo Tu We Th Fr Sa")
	var sb strings.Builder
	sb.WriteString(strings.Repeat("   ", int(first.Weekday())))
	days := time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.Local).Day()
	for d := 1; d <= days; d++ {
		sb.WriteString(fmt.Sprintf("%2d", d))
		if (int(first.Weekday())+d)%7 == 0 {
			c.Emit(sb.String())
			sb.Reset()
		} else if d != days {
			sb.WriteString(" ")
		}
	}
	if sb.Len() > 0 {
		c.Emit(sb.String())
	}
	return 0
}
