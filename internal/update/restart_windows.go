//go:build windows

package update

// Windows has no exec(): the new process can't take over this one, and
// starting a second copy while this one still holds the port would
// fail. So the new binary is installed and the operator is asked to
// restart Gnat.
func restart(exe string) error {
	return errRestartRequired
}
