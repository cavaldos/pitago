//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// shellStart starts the shell in a session (and so a process group) of
// its own:
//   - the whole tree — the shell plus whatever it is running — can be
//     signalled at once without touching pitago's own group;
//   - the tree has no controlling terminal, so a command that wants one
//     (sudo's password prompt, ssh) fails fast instead of reading keys out
//     from under the TUI or stopping on SIGTTIN and hanging the line.
func shellStart(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }, nil
}

// The shell traps SIGINT, so it keeps its cwd and variables after interrupt.
func shellInterrupt(cmd *exec.Cmd) {
	pgid := -cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGINT)
	// A stopped job only sees the interrupt once it runs again.
	_ = syscall.Kill(pgid, syscall.SIGCONT)
}

// shellCanInterrupt reports whether Ctrl+C can stop a running shell line.
const shellCanInterrupt = true
