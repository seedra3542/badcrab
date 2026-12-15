//go:build !linux && !windows

package shell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func absPath(p string) (string, error) { return filepath.Abs(p) }
func kernelRelease() string            { return "unknown" }
func kernelVersion() string            { return "unknown" }

func uptimeDur() (time.Duration, error) {
	return 0, errors.New("uptime not supported on this platform")
}
func readMem() (memStats, error) {
	return memStats{}, errors.New("memory info not supported on this platform")
}

func readDisks() ([]diskStats, error) {
	out, err := exec.Command("df", "-k").Output()
	if err != nil {
		return nil, err
	}
	var ds []diskStats
	for i, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if i == 0 || len(f) < 6 {
			continue
		}
		t, _ := strconv.ParseUint(f[1], 10, 64)
		u, _ := strconv.ParseUint(f[2], 10, 64)
		a, _ := strconv.ParseUint(f[3], 10, 64)
		ds = append(ds, diskStats{FS: f[0], Mount: f[len(f)-1], Total: t << 10, Free: (t - u) << 10, Avail: a << 10})
	}
	return ds, nil
}

func listProcesses() ([]procInfo, error) {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,rss=,comm=").Output()
	if err != nil {
		return nil, err
	}
	var ps []procInfo
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		rss, _ := strconv.ParseInt(f[2], 10, 64)
		ps = append(ps, procInfo{PID: pid, PPID: ppid, Mem: rss << 10, Name: filepath.Base(strings.Join(f[3:], " "))})
	}
	return ps, nil
}

func sendSignal(pid, sig int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if sig == 9 {
		return p.Kill()
	}
	return p.Signal(syscall.Signal(sig))
}
