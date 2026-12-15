//go:build !windows

package shell

import "os"

func isAdmin() bool { return os.Geteuid() == 0 }

// EnableVT is a no-op outside Windows.
func EnableVT() {}
