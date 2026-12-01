//go:build unix

package pirpc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCloseStopsPiBashProcessTree(t *testing.T) {
	needPi(t)
	dir := t.TempDir()
	c, err := Spawn(Options{Dir: dir, NoSession: true, NoExtensions: true, ExtraArgs: []string{"--no-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result := make(chan error, 1)
	go func() {
		_, err := c.Bash("sleep 30 & echo $! > child.pid; wait", true)
		result <- err
	}()
	var pid int
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if raw, _ := os.ReadFile(filepath.Join(dir, "child.pid")); len(raw) > 0 {
			pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			if err == nil && pid > 0 {
				break
			}
		}
		select {
		case err := <-result:
			t.Fatalf("Pi bash finished before its child was running: %v", err)
		default:
		}
	}
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("Pi bash did not start a live child (PID %d)", pid)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	c.Close()
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
		// An orphaned zombie is already stopped; container PID 1 may not reap it.
		if stat, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output(); strings.HasPrefix(strings.TrimSpace(string(stat)), "Z") {
			return
		}
	}
	t.Fatalf("Pi bash child %d survived Client.Close", pid)
}
