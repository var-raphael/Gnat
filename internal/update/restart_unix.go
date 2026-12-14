//go:build !windows

package update

import (
	"log"
	"os"
	"syscall"
)

// restart replaces this process with the freshly installed binary. The
// PID stays the same, so a supervisor such as systemd sees nothing
// happen, and Go marks its listening sockets close-on-exec so the new
// process can bind the same port straight away.
func restart(exe string) error {
	log.Printf("update: restarting into %s", exe)
	return syscall.Exec(exe, os.Args, os.Environ())
}
