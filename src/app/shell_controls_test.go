package app

import (
	"strings"
	"testing"
	"time"

	"pitago/src/pirpc"
	tea "pitago/src/tui/ev"
)

func TestShellsCommandStopsLocalBackgroundChild(t *testing.T) {
	requireShell(t)
	m := shellSidebarModel(t)
	m.shellBin = "/bin/sh"
	m.enterShellMode()
	m = runShellLine(t, &m, "sleep 60 >/dev/null 2>&1 & echo $!")
	t.Cleanup(m.stopShell)
	_, pid, _ := strings.Cut(lastBashBlock(t, m).Text, "\n")
	pid = strings.TrimSpace(pid)
	if !processAlive(t, pid) {
		t.Fatalf("background shell child %q did not start", pid)
	}
	m.ta.SetValue("/shells")
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if len(m.Dialogs) != 1 || m.Dialogs[0].Kind != shellListKind || len(m.Dialogs[0].Options) != 1 {
		t.Fatalf("/shells did not list the local shell: %v", m.Dialogs)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if !strings.Contains(shellDocumentText(m), shellStopLabel) {
		t.Fatal("selected shell has no Stop action")
	}
	doc := m.NativeWorkspace().Document
	part := doc.Parts[0]
	next, _ = m.Update(tea.MouseMsg{X: doc.Bounds.X + part.X, Y: doc.Bounds.Y + part.Y + len(part.Rows) - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	m = next.(Model)
	if m.shell != nil || m.shellOn || !strings.Contains(shellDocumentText(m), "no longer active") {
		t.Fatal("clicking Stop must leave local shell mode and mark the shell stopped")
	}
	for until := time.Now().Add(2 * time.Second); processAlive(t, pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("local shell child %s survived Stop", pid)
		}
	}
}

func TestShellsStopsAgentOnlyAfterConfirmation(t *testing.T) {
	pi, log := spawnFakePi(t, nil)
	m := New(pi, t.TempDir())
	m.trackAgentShell(pirpc.Event{Type: "tool_execution_start", Raw: []byte(`{"toolName":"bash","toolCallId":"a","args":{"command":"sleep 30"}}`)})
	m.OpenShells()
	press := func(key tea.KeyMsg) tea.Cmd {
		next, cmd := m.Update(key)
		m = next.(Model)
		return cmd
	}
	letter := func(s rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{s}} }
	press(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd := press(letter('s')); cmd != nil || !m.Dialogs[0].shellConfirm || countType(log(), "abort") != 0 {
		t.Fatal("Agent stop must ask for confirmation before sending abort")
	}
	press(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd := press(letter('y')); cmd != nil || countType(log(), "abort") != 0 {
		t.Fatal("cancelled confirmation must not send abort")
	}
	press(letter('s'))
	cmd := press(letter('y'))
	if cmd == nil || cmd() != nil || countType(log(), "abort") != 1 {
		t.Fatalf("confirmed stop must send one abort: %v", typesInLog(log()))
	}
	delete(m.agentShells, "a")
	if cmd := press(letter('s')); cmd != nil || m.Dialogs[0].shellConfirm {
		t.Fatal("completed tools cannot stop a later turn")
	}
}

func TestShellsStopsOnlyTheSelectedPiBashRun(t *testing.T) {
	pi, log := spawnFakePi(t, nil)
	m := New(pi, t.TempDir())
	m.bashRunning, m.bashCommand, m.bashSeq = true, "sleep 30", 1
	m.OpenShells()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	stop := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}}
	m.bashSeq++ // a second run with the same command isn't the selected process
	if _, cmd := m.Update(stop); cmd != nil {
		t.Fatal("stale shell selection must not abort a new command")
	}
	m.bashSeq--
	_, cmd := m.Update(stop)
	if cmd == nil || cmd() != nil || countType(log(), "abort_bash") != 1 || countType(log(), "abort") != 0 {
		t.Fatalf("Pi bash stop must use only abort_bash: %v", typesInLog(log()))
	}
}
