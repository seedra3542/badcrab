package shell

import (
	"fmt"
	"os"
	"os/user"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type procInfo struct {
	PID, PPID int
	Name      string
	Mem       int64 // resident bytes
	CPUTime   float64
	State     string
	User      string
	Cmd       string
}

type memStats struct {
	Total, Free, Available, Buffers, Cached, SwapTotal, SwapFree uint64
}

type diskStats struct {
	FS, Mount, Type    string
	Total, Free, Avail uint64
}

var sigNames = map[string]int{"HUP": 1, "INT": 2, "QUIT": 3, "ILL": 4, "ABRT": 6, "KILL": 9, "USR1": 10, "SEGV": 11,
	"USR2": 12, "PIPE": 13, "ALRM": 14, "TERM": 15, "CONT": 18, "STOP": 19}

func init() {
	reg("whoami", "whoami", "Print the current user name.", func(c *Ctx, a []any) int {
		c.Emit(currentUser())
		return 0
	})
	reg("id", "id [-un]", "Print user identity.", func(c *Ctx, a []any) int {
		u, err := user.Current()
		if err != nil {
			return c.Errorf("%v", err)
		}
		for _, s := range strs(a) {
			switch s {
			case "-un", "-u", "-nu", "-n":
				c.Emit(currentUser())
				return 0
			case "-g":
				c.Emit(u.Gid)
				return 0
			}
		}
		c.Emitf("uid=%s(%s) gid=%s", u.Uid, currentUser(), u.Gid)
		return 0
	})
	reg("groups", "groups", "Print group memberships.", func(c *Ctx, a []any) int {
		u, _ := user.Current()
		if u != nil {
			if gids, err := u.GroupIds(); err == nil {
				var names []string
				for _, g := range gids {
					if gr, err := user.LookupGroupId(g); err == nil {
						names = append(names, gr.Name)
					} else {
						names = append(names, g)
					}
				}
				c.Emit(strings.Join(names, " "))
				return 0
			}
		}
		c.Emit(currentUser())
		return 0
	})
	reg("who", "who", "Show who is logged in.", func(c *Ctx, a []any) int {
		c.Emitf("%-10s console  %s", currentUser(), time.Now().Format("2006-01-02 15:04"))
		return 0
	})
	regAlias([]string{"users", "logname", "w"}, "whoami")
	reg("uname", "uname [-asnrvmo]", "Print system information.", biUname)
	reg("arch", "arch", "Print the machine architecture.", func(c *Ctx, a []any) int { c.Emit(machineArch()); return 0 })
	reg("nproc", "nproc", "Print the number of processors.", func(c *Ctx, a []any) int { c.Emit(runtime.NumCPU()); return 0 })
	reg("uptime", "uptime [-p|-s]", "Show how long the system has been running.", func(c *Ctx, a []any) int {
		d, err := uptimeDur()
		if err != nil {
			return c.Errorf("%v", err)
		}
		for _, s := range strs(a) {
			if s == "-p" || s == "--pretty" {
				c.Emit("up " + prettyDur(d))
				return 0
			}
			if s == "-s" || s == "--since" {
				c.Emit(time.Now().Add(-d).Format("2006-01-02 15:04:05"))
				return 0
			}
		}
		c.Emitf(" %s up %s,  1 user", time.Now().Format("15:04:05"), prettyDur(d))
		return 0
	})
	reg("free", "free [-bkmgh]", "Display memory usage.", biFree)
	reg("df", "df [-hTk] [path...]", "Report file system disk space usage.", biDf)
	reg("ps", "ps [aux|-ef|-e|-p PID]", "Report a snapshot of the current processes.", biPs)
	regAlias([]string{"get-process", "gps"}, "ps")
	reg("top", "top [-n N]", "Show the busiest processes (snapshot).", biTop)
	reg("kill", "kill [-s SIG | -SIG] PID... | kill -l", "Send a signal to processes.", biKill)
	regAlias([]string{"stop-process"}, "kill")
	reg("killall", "killall [-SIG] name...", "Kill processes by name.", biKillall)
	regAlias([]string{"pkill", "taskkill-name"}, "killall")
	reg("pgrep", "pgrep [-l] pattern", "Find processes by name.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-l,--list-name -f -i -x", false)
		if !ok {
			return 2
		}
		if len(o.Args) == 0 {
			return c.Errorf("no matching criteria specified")
		}
		procs, err := listProcesses()
		if err != nil {
			return c.Errorf("%v", err)
		}
		found := false
		for _, p := range procs {
			if wildcardMatch("*"+o.Args[0]+"*", p.Name, o.Has("i")) && p.PID != os.Getpid() {
				found = true
				if o.Has("l") {
					c.Emitf("%d %s", p.PID, p.Name)
				} else {
					c.Emit(p.PID)
				}
			}
		}
		if !found {
			return 1
		}
		return 0
	})
	reg("watch", "watch [-n SECONDS] command...", "Run a command repeatedly.", func(c *Ctx, a []any) int {
		interval := 2 * time.Second
		i := 0
		for ; i < len(a); i++ {
			s := ToStr(a[i])
			if s == "-n" && i+1 < len(a) {
				i++
				if d, ok := parseDuration(ToStr(a[i])); ok {
					interval = d
				}
			} else if strings.HasPrefix(s, "-") {
				continue
			} else {
				break
			}
		}
		if i >= len(a) {
			return c.Errorf("no command specified")
		}
		for {
			fmt.Fprint(c.Writer(), "\x1b[2J\x1b[H")
			c.Emitf("Every %s: %s    %s", interval, strings.Join(strs(a[i:]), " "), time.Now().Format("Mon Jan _2 15:04:05 2006"))
			c.Emit("")
			c.Sh.dispatch(c, ToStr(a[i]), a[i+1:])
			c.interruptibleSleep(interval)
		}
	})
	reg("timeout", "timeout DURATION command...", "Run a command with a time limit.", func(c *Ctx, a []any) int {
		if len(a) < 2 {
			return c.Errorf("usage: timeout DURATION command [args...]")
		}
		d, ok := parseDuration(ToStr(a[0]))
		if !ok {
			return c.Errorf("invalid time interval '%s'", ToStr(a[0]))
		}
		timer := time.AfterFunc(d, func() { c.Sh.timedOut.Store(true); c.Sh.Interrupt() })
		defer timer.Stop()
		status := 0
		func() {
			defer func() {
				if r := recover(); r != nil {
					if _, isInt := r.(interruptSig); isInt && c.Sh.timedOut.Load() {
						status = 124
						c.Sh.ClearInterrupt()
						return
					}
					panic(r)
				}
			}()
			status = c.Sh.dispatch(c, ToStr(a[1]), a[2:])
		}()
		if c.Sh.timedOut.Load() {
			c.Sh.timedOut.Store(false)
			c.Sh.ClearInterrupt()
			return 124
		}
		return status
	})
	reg("tput", "tput cols|lines|clear|reset", "Query terminal capabilities.", func(c *Ctx, a []any) int {
		for _, s := range strs(a) {
			switch s {
			case "cols":
				c.Emit(c.Sh.width())
			case "lines":
				c.Emit(24)
			case "clear", "reset":
				fmt.Fprint(c.Writer(), "\x1b[2J\x1b[H")
			}
		}
		return 0
	})
	reg("ulimit", "ulimit", "Show resource limits (unlimited).", func(c *Ctx, a []any) int { c.Emit("unlimited"); return 0 })
	reg("umask", "umask", "Show the file creation mask.", func(c *Ctx, a []any) int { c.Emit("0022"); return 0 })
	reg("sync", "sync", "Flush file system buffers (no-op).", func(c *Ctx, a []any) int { return 0 })
	reg("stty", "stty size", "Show terminal size.", func(c *Ctx, a []any) int { c.Emitf("24 %d", c.Sh.width()); return 0 })
	reg("reset", "reset", "Reset the terminal.", func(c *Ctx, a []any) int { fmt.Fprint(c.Writer(), "\x1bc"); return 0 })
	reg("lscpu", "lscpu", "Show CPU information.", func(c *Ctx, a []any) int {
		c.Emitf("Architecture:        %s", machineArch())
		c.Emitf("CPU(s):              %d", runtime.NumCPU())
		return 0
	})
	reg("version", "version", "Show the badcrab version.", func(c *Ctx, a []any) int {
		c.Emitf("badcrab %s (%s/%s, %s)", Version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return 0
	})
}

func currentUser() string {
	u, err := user.Current()
	if err != nil {
		if n := os.Getenv("USER"); n != "" {
			return n
		}
		return os.Getenv("USERNAME")
	}
	name := u.Username
	if i := strings.LastIndexByte(name, '\\'); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
}

func machineArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i686"
	}
	return runtime.GOARCH
}

func osName() string {
	switch runtime.GOOS {
	case "linux":
		return "Linux"
	case "windows":
		return "Windows_NT"
	case "darwin":
		return "Darwin"
	}
	return runtime.GOOS
}

func biUname(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-a,--all -s,--kernel-name -n,--nodename -r,--kernel-release -v,--kernel-version -m,--machine -o,--operating-system -p -i", false)
	if !ok {
		return 2
	}
	host, _ := os.Hostname()
	rel := kernelRelease()
	var parts []string
	if o.Has("a") {
		parts = []string{osName(), host, rel, kernelVersion(), machineArch(), osName()}
		c.Emit(strings.Join(parts, " "))
		return 0
	}
	if o.Has("s") || len(o.B) == 0 {
		parts = append(parts, osName())
	}
	if o.Has("n") {
		parts = append(parts, host)
	}
	if o.Has("r") {
		parts = append(parts, rel)
	}
	if o.Has("v") {
		parts = append(parts, kernelVersion())
	}
	if o.Has("m") || o.Has("p") || o.Has("i") {
		parts = append(parts, machineArch())
	}
	if o.Has("o") {
		parts = append(parts, osName())
	}
	c.Emit(strings.Join(parts, " "))
	return 0
}

func prettyDur(d time.Duration) string {
	days := int(d.Hours()) / 24
	h := int(d.Hours()) % 24
	m := int(d.Minutes()) % 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d day%s", days, plural(days)))
	}
	if h > 0 {
		parts = append(parts, fmt.Sprintf("%d hour%s", h, plural(h)))
	}
	parts = append(parts, fmt.Sprintf("%d minute%s", m, plural(m)))
	return strings.Join(parts, ", ")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func biFree(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-b,--bytes -k,--kibi -m,--mebi -g,--gibi -h,--human -t,--total -s= -w", false)
	if !ok {
		return 2
	}
	m, err := readMem()
	if err != nil {
		return c.Errorf("%v", err)
	}
	conv := func(v uint64) string {
		switch {
		case o.Has("h"):
			return humanSize(int64(v))
		case o.Has("b"):
			return strconv.FormatUint(v, 10)
		case o.Has("m"):
			return strconv.FormatUint(v>>20, 10)
		case o.Has("g"):
			return strconv.FormatUint(v>>30, 10)
		}
		return strconv.FormatUint(v>>10, 10)
	}
	used := m.Total - m.Available
	c.Emitf("%-8s %12s %12s %12s %12s %12s %12s", "", "total", "used", "free", "shared", "buff/cache", "available")
	c.Emitf("%-8s %12s %12s %12s %12s %12s %12s", "Mem:", conv(m.Total), conv(used), conv(m.Free), conv(0), conv(m.Buffers+m.Cached), conv(m.Available))
	c.Emitf("%-8s %12s %12s %12s", "Swap:", conv(m.SwapTotal), conv(m.SwapTotal-m.SwapFree), conv(m.SwapFree))
	return 0
}

func biDf(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-h,--human-readable -T,--print-type -k -m -a,--all -i -l -P", false)
	if !ok {
		return 2
	}
	disks, err := readDisks()
	if err != nil {
		return c.Errorf("%v", err)
	}
	conv := func(v uint64) string {
		if o.Has("h") {
			return humanSize(int64(v))
		}
		if o.Has("m") {
			return strconv.FormatUint(v>>20, 10)
		}
		return strconv.FormatUint(v>>10, 10)
	}
	unit := "1K-blocks"
	if o.Has("h") {
		unit = "Size"
	} else if o.Has("m") {
		unit = "1M-blocks"
	}
	filter := o.Args
	hdr := fmt.Sprintf("%-22s %12s %12s %12s %5s %s", "Filesystem", unit, "Used", "Avail", "Use%", "Mounted on")
	if o.Has("T") {
		hdr = fmt.Sprintf("%-22s %-8s %12s %12s %12s %5s %s", "Filesystem", "Type", unit, "Used", "Avail", "Use%", "Mounted on")
	}
	c.Emit(hdr)
	for _, d := range disks {
		if len(filter) > 0 {
			match := false
			for _, f := range filter {
				abs, _ := absPath(f)
				if strings.HasPrefix(strings.ToLower(abs), strings.ToLower(d.Mount)) {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		used := d.Total - d.Free
		pct := 0
		if d.Total > 0 {
			pct = int((used*100 + d.Total - 1) / d.Total)
		}
		if o.Has("T") {
			c.Emitf("%-22s %-8s %12s %12s %12s %4d%% %s", d.FS, d.Type, conv(d.Total), conv(used), conv(d.Avail), pct, d.Mount)
		} else {
			c.Emitf("%-22s %12s %12s %12s %4d%% %s", d.FS, conv(d.Total), conv(used), conv(d.Avail), pct, d.Mount)
		}
	}
	return 0
}

func biPs(c *Ctx, a []any) int {
	procs, err := listProcesses()
	if err != nil {
		return c.Errorf("%v", err)
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].PID < procs[j].PID })
	var pidFilter map[int]bool
	var nameFilter []string
	full := false
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case s == "-p" && i+1 < len(a):
			i++
			pidFilter = map[int]bool{}
			for _, p := range strings.Split(ToStr(a[i]), ",") {
				n, _ := strconv.Atoi(p)
				pidFilter[n] = true
			}
		case strings.Contains(s, "f") || strings.Contains(s, "u") || strings.Contains(s, "a"):
			full = !strings.HasPrefix(s, "-") || strings.ContainsAny(s, "fu")
		case !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "a"):
			nameFilter = append(nameFilter, s)
		}
	}
	_ = full
	for _, p := range procs {
		if pidFilter != nil && !pidFilter[p.PID] {
			continue
		}
		if len(nameFilter) > 0 {
			ok := false
			for _, n := range nameFilter {
				if wildcardMatch(n, p.Name, false) {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		r := Rec("PID", int64(p.PID), "PPID", int64(p.PPID), "User", p.User, "Mem", humanSize(p.Mem), "Name", p.Name)
		if p.PPID == 0 && p.User == "" {
			r.Delete("User")
		}
		r.Plain = "" // table
		c.Emit(r)
	}
	return 0
}

func biTop(c *Ctx, a []any) int {
	n := 15
	for i := 0; i < len(a); i++ {
		if ToStr(a[i]) == "-n" && i+1 < len(a) {
			i++
			n = int(ToInt(a[i]))
		}
	}
	procs, err := listProcesses()
	if err != nil {
		return c.Errorf("%v", err)
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].Mem > procs[j].Mem })
	if m, err := readMem(); err == nil {
		c.Emitf("MiB Mem : %8.1f total, %8.1f free, %8.1f used", float64(m.Total)/1048576, float64(m.Available)/1048576, float64(m.Total-m.Available)/1048576)
	}
	c.Emitf("Tasks: %d total", len(procs))
	c.Emit("")
	for i, p := range procs {
		if i >= n {
			break
		}
		c.Emit(Rec("PID", int64(p.PID), "RES", humanSize(p.Mem), "Name", p.Name))
	}
	return 0
}

func parseSignal(s string) (int, bool) {
	s = strings.TrimPrefix(strings.ToUpper(s), "SIG")
	if n, err := strconv.Atoi(s); err == nil {
		return n, true
	}
	n, ok := sigNames[s]
	return n, ok
}

func biKill(c *Ctx, a []any) int {
	sig := 15
	var pids []string
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case s == "-l" || s == "-L":
			var names []string
			for k := range sigNames {
				names = append(names, k)
			}
			sort.Slice(names, func(i, j int) bool { return sigNames[names[i]] < sigNames[names[j]] })
			c.Emit(strings.Join(names, " "))
			return 0
		case (s == "-s" || s == "-n") && i+1 < len(a):
			i++
			n, ok := parseSignal(ToStr(a[i]))
			if !ok {
				return c.Errorf("invalid signal specification: %s", ToStr(a[i]))
			}
			sig = n
		case strings.HasPrefix(s, "-") && len(s) > 1 && !strings.EqualFold(s, "-id") && !strings.EqualFold(s, "-force"):
			n, ok := parseSignal(s[1:])
			if !ok {
				return c.Errorf("invalid signal specification: %s", s[1:])
			}
			sig = n
		case strings.EqualFold(s, "-id"), strings.EqualFold(s, "-force"):
		default:
			pids = append(pids, s)
		}
	}
	if len(pids) == 0 {
		return c.Errorf("usage: kill [-s sigspec | -sigspec] pid ...")
	}
	st := 0
	for _, p := range pids {
		pid, err := strconv.Atoi(strings.TrimPrefix(p, "%"))
		if err != nil {
			fmt.Fprintf(c.Err, "kill: %s: arguments must be process or job IDs\n", p)
			st = 1
			continue
		}
		if err := sendSignal(pid, sig); err != nil {
			fmt.Fprintf(c.Err, "kill: (%d) - %s\n", pid, errText(err))
			st = 1
		}
	}
	return st
}

func biKillall(c *Ctx, a []any) int {
	sig := 15
	var names []string
	for _, s := range strs(a) {
		if strings.HasPrefix(s, "-") && len(s) > 1 {
			if n, ok := parseSignal(s[1:]); ok {
				sig = n
			}
			continue
		}
		names = append(names, s)
	}
	if len(names) == 0 {
		return c.Errorf("no process name specified")
	}
	procs, err := listProcesses()
	if err != nil {
		return c.Errorf("%v", err)
	}
	st := 1
	for _, p := range procs {
		for _, n := range names {
			base := strings.TrimSuffix(strings.ToLower(p.Name), ".exe")
			if strings.EqualFold(p.Name, n) || base == strings.TrimSuffix(strings.ToLower(n), ".exe") {
				if p.PID != os.Getpid() && sendSignal(p.PID, sig) == nil {
					st = 0
				}
			}
		}
	}
	if st != 0 {
		fmt.Fprintf(c.Err, "%s: no process found\n", c.Name)
	}
	return st
}
