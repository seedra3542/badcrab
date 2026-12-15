//go:build windows

package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// LaunchedFromExplorer reports whether this process owns its console alone
// (double-click or "Open with"), meaning the window vanishes when we exit.
func LaunchedFromExplorer() bool {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	var ids [4]uint32
	n, _, _ := proc.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return n == 1
}

const progID = "badcrab.script"

func setKey(path, name, val string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, val)
}

// RegisterFileTypes associates .bc with badcrab for the current user and
// adds badcrab.exe to the "Open with" list. No administrator rights needed.
func RegisterFileTypes() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.Abs(exe)
	cmd := fmt.Sprintf(`"%s" "%%1"`, exe)
	icon := exe + ",0"
	steps := [][3]string{
		{`.bc`, "", progID},
		{progID, "", "badcrab script"},
		{progID + `\DefaultIcon`, "", icon},
		{progID + `\shell\open\command`, "", cmd},
		{`Applications\badcrab.exe`, "FriendlyAppName", "badcrab"},
		{`Applications\badcrab.exe\DefaultIcon`, "", icon},
		{`Applications\badcrab.exe\shell\open\command`, "", cmd},
	}
	for _, s := range steps {
		if err := setKey(s[0], s[1], s[2]); err != nil {
			return err
		}
	}
	return nil
}

func UnregisterFileTypes() error {
	for _, p := range []string{progID + `\shell\open\command`, progID + `\shell\open`, progID + `\shell`, progID + `\DefaultIcon`, progID,
		`Applications\badcrab.exe\shell\open\command`, `Applications\badcrab.exe\shell\open`, `Applications\badcrab.exe\shell`,
		`Applications\badcrab.exe\DefaultIcon`, `Applications\badcrab.exe`, `.bc`} {
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Classes\`+p)
	}
	return nil
}
