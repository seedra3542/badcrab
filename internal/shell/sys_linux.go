//go:build linux

package shell

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func absPath(p string) (string, error) { return filepath.Abs(p) }

func kernelRelease() string {
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return "unknown"
}

func kernelVersion() string {
	if b, err := os.ReadFile("/proc/sys/kernel/version"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return "unknown"
}

func uptimeDur() (time.Duration, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	f, _ := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
	return time.Duration(f * float64(time.Second)), nil
}

func readMem() (memStats, error) {
	var m memStats
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return m, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Fields(sc.Text())
		if len(parts) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(parts[1], 10, 64)
		v <<= 10
		switch strings.TrimSuffix(parts[0], ":") {
		case "MemTotal":
			m.Total = v
		case "MemFree":
			m.Free = v
		case "MemAvailable":
			m.Available = v
		case "Buffers":
			m.Buffers = v
		case "Cached":
			m.Cached = v
		case "SwapTotal":
			m.SwapTotal = v
		case "SwapFree":
			m.SwapFree = v
		}
	}
	return m, nil
}

func readDisks() ([]diskStats, error) {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	skip := map[string]bool{"proc": true, "sysfs": true, "devpts": true, "cgroup": true, "cgroup2": true, "mqueue": true,
		"debugfs": true, "tracefs": true, "securityfs": true, "pstore": true, "bpf": true, "configfs": true, "fusectl": true,
		"hugetlbfs": true, "autofs": true, "binfmt_misc": true, "devtmpfs": true, "overlay": false, "nsfs": true, "rpc_pipefs": true}
	var out []diskStats
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Fields(sc.Text())
		if len(p) < 3 || skip[p[2]] || seen[p[1]] {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(p[1], &st); err != nil || st.Blocks == 0 {
			continue
		}
		seen[p[1]] = true
		bs := uint64(st.Bsize)
		out = append(out, diskStats{FS: p[0], Mount: p[1], Type: p[2], Total: st.Blocks * bs, Free: st.Bfree * bs, Avail: st.Bavail * bs})
	}
	return out, nil
}

func listProcesses() ([]procInfo, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	page := int64(os.Getpagesize())
	var out []procInfo
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		l, r := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if l < 0 || r < l {
			continue
		}
		name := s[l+1 : r]
		rest := strings.Fields(s[r+2:])
		p := procInfo{PID: pid, Name: name}
		if len(rest) > 1 {
			p.State = rest[0]
			p.PPID, _ = strconv.Atoi(rest[1])
		}
		if sm, err := os.ReadFile(filepath.Join("/proc", e.Name(), "statm")); err == nil {
			f := strings.Fields(string(sm))
			if len(f) > 1 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				p.Mem = n * page
			}
		}
		if cl, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")); err == nil {
			p.Cmd = strings.TrimSpace(strings.ReplaceAll(string(cl), "\x00", " "))
		}
		if fi, err := os.Stat(filepath.Join("/proc", e.Name())); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				p.User = lookupUID(st.Uid)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

var uidCache = map[uint32]string{}

func lookupUID(uid uint32) string {
	if n, ok := uidCache[uid]; ok {
		return n
	}
	name := strconv.Itoa(int(uid))
	if f, err := os.Open("/etc/passwd"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			p := strings.Split(sc.Text(), ":")
			if len(p) > 2 && p[2] == strconv.Itoa(int(uid)) {
				name = p[0]
				break
			}
		}
		f.Close()
	}
	uidCache[uid] = name
	return name
}

func sendSignal(pid, sig int) error {
	if sig == 0 {
		return syscall.Kill(pid, 0)
	}
	return syscall.Kill(pid, syscall.Signal(sig))
}

var _ = fmt.Sprint
