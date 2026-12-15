//go:build windows

package shell

import (
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetTickCount64    = kernel32.NewProc("GetTickCount64")
	procGlobalMemStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetLogicalDrives  = kernel32.NewProc("GetLogicalDrives")
	procGetDiskFreeSpace  = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetDriveType      = kernel32.NewProc("GetDriveTypeW")
)

func absPath(p string) (string, error) { return filepath.Abs(p) }

func kernelRelease() string {
	out, err := exec.Command("cmd", "/c", "ver").Output()
	if err != nil {
		return "unknown"
	}
	s := strings.TrimSpace(string(out))
	if i := strings.Index(s, "[Version "); i >= 0 {
		return strings.TrimSuffix(s[i+9:], "]")
	}
	return s
}

func kernelVersion() string { return kernelRelease() }

func uptimeDur() (time.Duration, error) {
	ms, _, _ := procGetTickCount64.Call()
	return time.Duration(ms) * time.Millisecond, nil
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func readMem() (memStats, error) {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, err := procGlobalMemStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 {
		return memStats{}, err
	}
	swapTotal := uint64(0)
	swapFree := uint64(0)
	if ms.TotalPageFile > ms.TotalPhys {
		swapTotal = ms.TotalPageFile - ms.TotalPhys
		if ms.AvailPageFile > ms.AvailPhys {
			swapFree = ms.AvailPageFile - ms.AvailPhys
		}
	}
	return memStats{Total: ms.TotalPhys, Free: ms.AvailPhys, Available: ms.AvailPhys, SwapTotal: swapTotal, SwapFree: swapFree}, nil
}

func readDisks() ([]diskStats, error) {
	mask, _, _ := procGetLogicalDrives.Call()
	var out []diskStats
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		rp, _ := syscall.UTF16PtrFromString(root)
		dt, _, _ := procGetDriveType.Call(uintptr(unsafe.Pointer(rp)))
		if dt != 3 && dt != 4 && dt != 2 { // fixed, network, removable
			continue
		}
		var avail, total, free uint64
		r, _, _ := procGetDiskFreeSpace.Call(uintptr(unsafe.Pointer(rp)),
			uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
		if r == 0 {
			continue
		}
		out = append(out, diskStats{FS: fmt.Sprintf("%c:", 'A'+i), Mount: root, Type: "NTFS", Total: total, Free: free, Avail: avail})
	}
	return out, nil
}

func listProcesses() ([]procInfo, error) {
	out, err := exec.Command("tasklist", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return nil, err
	}
	rows, err := csv.NewReader(strings.NewReader(string(out))).ReadAll()
	if err != nil {
		return nil, err
	}
	var procs []procInfo
	for _, r := range rows {
		if len(r) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(r[1])
		memStr := strings.NewReplacer(",", "", ".", "", " K", "", "\u00a0K", "", "K", "").Replace(r[4])
		kb, _ := strconv.ParseInt(strings.TrimSpace(memStr), 10, 64)
		procs = append(procs, procInfo{PID: pid, Name: r[0], Mem: kb << 10})
	}
	return procs, nil
}

func sendSignal(pid, sig int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if sig == 0 {
		return nil
	}
	return p.Kill()
}
