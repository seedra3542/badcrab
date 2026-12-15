//go:build !windows

package shell

import "errors"

func LaunchedFromExplorer() bool { return false }

func RegisterFileTypes() error   { return errors.New("--register is only available on Windows") }
func UnregisterFileTypes() error { return errors.New("--unregister is only available on Windows") }
