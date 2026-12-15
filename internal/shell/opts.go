package shell

import (
	"fmt"
	"regexp"
	"strings"
)

// Opts is the result of parsing command-line options.
type Opts struct {
	B    map[string]bool
	V    map[string][]string // value options (repeatable)
	Args []string            // positional arguments (as text)
	Raw  []any               // positional arguments (original values)
	Num  string              // -NUM style option (head -5)
}

func (o *Opts) Has(k string) bool { return o.B[k] }
func (o *Opts) Val(k, def string) string {
	if v := o.V[k]; len(v) > 0 {
		return v[len(v)-1]
	}
	return def
}
func (o *Opts) HasVal(k string) bool { return len(o.V[k]) > 0 }

var numOptRe = regexp.MustCompile(`^-\d+$`)

// parseOpts parses args by a spec such as "-a,--all -l -n,--lines= -r,--recursive".
// A trailing '=' marks an option that takes a value. The first name is the key
// (without dashes). allowNum accepts -NUM.
func parseOpts(args []any, spec string, allowNum bool) (*Opts, error) {
	type def struct {
		key string
		val bool
	}
	short := map[byte]def{}
	long := map[string]def{}
	for _, tok := range strings.Fields(spec) {
		val := strings.HasSuffix(tok, "=")
		tok = strings.TrimSuffix(tok, "=")
		names := strings.Split(tok, ",")
		key := strings.TrimLeft(names[0], "-")
		d := def{key: key, val: val}
		for _, n := range names {
			if strings.HasPrefix(n, "--") {
				long[n[2:]] = d
			} else if len(n) == 2 {
				short[n[1]] = d
			}
		}
	}
	o := &Opts{B: map[string]bool{}, V: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		s, isStr := args[i].(string)
		if !isStr || len(s) < 2 || s[0] != '-' {
			o.Args = append(o.Args, ToStr(args[i]))
			o.Raw = append(o.Raw, args[i])
			continue
		}
		if s == "--" {
			for _, a := range args[i+1:] {
				o.Args = append(o.Args, ToStr(a))
				o.Raw = append(o.Raw, a)
			}
			break
		}
		if allowNum && numOptRe.MatchString(s) {
			o.Num = s[1:]
			continue
		}
		if strings.HasPrefix(s, "--") {
			name, val, hasVal := strings.Cut(s[2:], "=")
			d, ok := long[name]
			if !ok {
				return o, fmt.Errorf("unrecognized option '%s'", s)
			}
			if d.val {
				if !hasVal {
					if i+1 >= len(args) {
						return o, fmt.Errorf("option '%s' requires an argument", s)
					}
					i++
					val = ToStr(args[i])
				}
				o.V[d.key] = append(o.V[d.key], val)
			} else {
				o.B[d.key] = true
			}
			continue
		}
		// short cluster
		for j := 1; j < len(s); j++ {
			d, ok := short[s[j]]
			if !ok {
				// maybe a negative number or unknown flag
				if allowNum && isDigit(s[j]) {
					o.Num = s[j:]
					break
				}
				return o, fmt.Errorf("invalid option -- '%c'", s[j])
			}
			if d.val {
				val := s[j+1:]
				if val == "" {
					if i+1 >= len(args) {
						return o, fmt.Errorf("option requires an argument -- '%c'", s[j])
					}
					i++
					val = ToStr(args[i])
				}
				o.V[d.key] = append(o.V[d.key], val)
				break
			}
			o.B[d.key] = true
		}
	}
	return o, nil
}

// opts parses and reports errors via the context. ok=false means status 2 should be returned.
func (c *Ctx) opts(args []any, spec string, allowNum bool) (*Opts, bool) {
	args = c.normPS(args)
	o, err := parseOpts(args, spec, allowNum)
	if err != nil {
		fmt.Fprintf(c.Err, "%s: %v\n", c.Name, err)
		fmt.Fprintf(c.Err, "Try 'help %s' for more information.\n", c.Name)
		return o, false
	}
	return o, true
}

// normPS maps a few PowerShell-style switches (-Recurse, -Force, -Path) onto Linux forms.
func (c *Ctx) normPS(args []any) []any {
	out := make([]any, 0, len(args))
	for _, a := range args {
		s, ok := a.(string)
		if !ok {
			out = append(out, a)
			continue
		}
		switch strings.ToLower(s) {
		case "-recurse":
			out = append(out, "-R")
		case "-force":
			switch strings.ToLower(c.Name) {
			case "ls", "dir", "gci", "get-childitem":
				out = append(out, "-a")
			default:
				out = append(out, "-f")
			}
		case "-path", "-literalpath":
			// the value that follows is already a positional argument
		default:
			out = append(out, a)
		}
	}
	return out
}
