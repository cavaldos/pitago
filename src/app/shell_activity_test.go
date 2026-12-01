package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"pitago/src/pirpc"
	tea "pitago/src/tui/ev"
	"pitago/src/tui/keys"
	"pitago/src/tui/tviewrt"
)

func TestLocalShellActivityShowsLiveProcess(t *testing.T) {
	requireShell(t)
	m := shellSidebarModel(t)
	m.shellBin = "/bin/sh"
	m.enterShellMode()
	if got := m.shellActivity(); got != "" {
		t.Fatalf("entering shell mode without starting a process shows %q", got)
	}
	m.ta.SetValue("echo ready")
	cmd := m.submitShell()
	t.Cleanup(m.stopShell)
	pid := strconv.Itoa(m.shell.cmd.Process.Pid)
	_, _, _, status, _ := m.inputChrome()
	if !strings.Contains(status, "Local sh #"+pid+" (running)") {
		t.Fatalf("running shell missing from editor status: %q", status)
	}
	m = clickShellRow(m, 2)
	if got := shellDocumentText(m); !strings.Contains(got, "Shell: sh #"+pid+"\nStatus: running\nCommand:\necho ready") {
		t.Fatalf("local shell details: %q", got)
	}
	nm, _ := m.Update(cmd())
	m = nm.(Model)
	if got := m.shellActivity(); got != "Local sh #"+pid+" (idle)" {
		t.Fatalf("persistent shell after command ends: %q", got)
	}
	if got := shellDocumentText(m); !strings.Contains(got, "Status: idle") {
		t.Fatalf("open details did not update: %q", got)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm.(Model)
	if sidebar := stripANSI(strings.Join(m.NativeWorkspace().Sidebar, "\n")); !strings.Contains(sidebar, "○ Local sh #"+pid) {
		t.Fatalf("idle shell missing from sidebar: %q", sidebar)
	}
	m.exitShellMode()
	if got := m.shellActivity(); got != "" {
		t.Fatalf("closed shell still listed: %q", got)
	}
}

func TestAgentShellActivityFollowsOwnedToolLifecycle(t *testing.T) {
	m := New(nil, t.TempDir())
	update := func(typ, payload string) {
		nm, _ := m.Update(piEventMsg{pirpc.Event{Type: typ, Raw: []byte(payload)}})
		m = nm.(Model)
	}
	update("tool_execution_start", `{"toolName":"read","toolCallId":"read"}`)
	if got := m.shellActivity(); got != "" {
		t.Fatalf("non-shell tool listed as shell: %q", got)
	}
	update("tool_execution_start", `{"toolName":"bash","toolCallId":"a","args":{"command":"sleep 30"}}`)
	_, _, _, status, _ := m.inputChrome()
	if !strings.HasPrefix(status, "Agent bash: sleep 30") {
		t.Fatalf("active agent command missing from editor status: %q", status)
	}
	update("tool_execution_start", `{"toolName":"bash","toolCallId":"b","args":{"command":"pwd"}}`)
	if got := m.shellActivity(); !strings.Contains(got, "×2") {
		t.Fatalf("parallel shell commands not counted: %q", got)
	}
	update("tool_execution_end", `{"toolCallId":"a","toolName":"bash","isError":true}`)
	if got := m.shellActivity(); got != "Agent bash: pwd" {
		t.Fatalf("finished shell still listed or other shell lost: %q", got)
	}
	m.followRemote = true
	update("agent_settled", `{}`)
	if got := m.shellActivity(); got != "" {
		t.Fatalf("stale shell after owned agent settled while following: %q", got)
	}
}

func TestShellSidebarClickShowsAndScrollsAgentCommand(t *testing.T) {
	m := shellSidebarModel(t)
	m.followRemote = true // owned activity is still shown, without using the followed transcript
	m.bashRunning, m.bashCommand = true, "pwd"
	update := func(typ, payload string) {
		nm, _ := m.Update(piEventMsg{pirpc.Event{Type: typ, Raw: []byte(payload)}})
		m = nm.(Model)
	}
	update("tool_execution_start", `{"toolName":"bash","toolCallId":"b","args":{"command":"sleep 30"}}`)
	update("tool_execution_start", `{"toolName":"powershell","toolCallId":"a","args":{"command":"`+strings.Repeat(`echo line\n`, 14)+`echo FULL-COMMAND-END"}}`)
	sidebar := strings.Join(m.NativeWorkspace().Sidebar, "\n")
	for _, label := range []string{"Shells (3)", "Pi bash: pwd", "Agent powershell:", "Agent bash: sleep 30"} {
		if !strings.Contains(stripANSI(sidebar), label) {
			t.Fatalf("missing %q in sidebar: %s", label, sidebar)
		}
	}
	m.sideVp.SetYOffset(2)
	if !m.sideClickableAt(m.mainW()+2, 1) {
		t.Fatal("scrolled shell row is not marked clickable")
	}
	m = clickShellRow(m, 1)
	if got := shellDocumentText(m); !strings.Contains(got, "Source: Agent\nShell: powershell\nStatus: running") {
		t.Fatalf("clicked wrong row or no detail opened: %q", got)
	}
	if strings.Contains(shellDocumentText(m), "FULL-COMMAND-END") {
		t.Fatal("expected the end of the command to start offscreen")
	}
	for range 6 {
		nm, _ := m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
		m = nm.(Model)
	}
	if got := shellDocumentText(m); !strings.Contains(got, "echo FULL-COMMAND-END") {
		t.Fatalf("could not scroll to the end of the command: %q", got)
	}
	update("tool_execution_end", `{"toolCallId":"a","toolName":"powershell"}`)
	if got := shellDocumentText(m); !strings.Contains(got, "Status: no longer active") {
		t.Fatalf("open details did not reflect completion: %q", got)
	}
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm.(Model)
	m.sideVp.SetYOffset(0)
	if sidebar := strings.Join(m.NativeWorkspace().Sidebar, "\n"); !strings.Contains(sidebar, "Shells (2)") || strings.Contains(sidebar, "powershell") {
		t.Fatalf("finished shell should leave sidebar: %q", sidebar)
	}
}

type shellSidebarRuntimeModel struct{ Model }

func (shellSidebarRuntimeModel) Init() tea.Cmd { return nil }

func TestShellSidebarTviewMouseClick(t *testing.T) {
	testShellTviewMouseClick(t, 120, true)
}

func TestShellWidgetTviewMouseClickBesideTasks(t *testing.T) {
	testShellTviewMouseClick(t, 72, false)
}

func startShellTestTview(t *testing.T, m Model, width, height int) (*tviewrt.Runtime, tcell.SimulationScreen) {
	t.Helper()
	old := NativeMenus
	NativeMenus = true
	t.Cleanup(func() { NativeMenus = old })
	screen := tcell.NewSimulationScreen("UTF-8")
	var tracker keys.MouseTracker
	runtime := tviewrt.New(shellSidebarRuntimeModel{m}, tviewrt.Options{
		Screen: screen, Mouse: true, Key: keys.FromKey, MouseE: tracker.FromMouse, Filter: ScrollEventFilter,
	})
	screen.SetSize(width, height)
	done := make(chan error, 1)
	go func() { _, err := runtime.Run(); done <- err }()
	t.Cleanup(func() {
		runtime.Stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return runtime, screen
}

func testShellTviewMouseClick(t *testing.T, width int, sidebar bool) {
	t.Helper()
	m := shellSidebarModel(t)
	m.Todos = []TodoItem{{ID: "14", Content: "Check shell visibility", Status: TodoCompleted}}
	runtime, screen := startShellTestTview(t, m, width, 25)
	runtime.Send(piEventMsg{pirpc.Event{
		Type: "tool_execution_start",
		Raw:  []byte(`{"toolName":"bash","toolCallId":"a","args":{"command":"echo sidebar smoke test"}}`),
	}})
	var x, y, taskY int
	runtime.App().QueueUpdate(func() {
		visible := runtime.Model().(Model)
		if visible.showSide() != sidebar {
			t.Errorf("sidebar shown = %v, want %v", visible.showSide(), sidebar)
		}
		cells, width, height := screen.GetContents()
		start, end := 0, min(width, visible.mainW())
		if sidebar {
			start, end = end, width
		}
		for row := 1; row < height; row++ {
			var text strings.Builder
			for _, cell := range cells[row*width+start : row*width+end] {
				if len(cell.Runes) == 0 {
					text.WriteByte(' ')
				} else {
					text.WriteRune(cell.Runes[0])
				}
			}
			line := text.String()
			if strings.Contains(line, "Agent bash: echo sidebar") && (sidebar || strings.Contains(line, "Shells (1)")) {
				x, y = start+2, row
			}
			if strings.Contains(line, "1 tasks (1 done)") {
				taskY = row
			}
		}
	})
	if y == 0 {
		t.Fatalf("agent command not painted in requested area (sidebar=%v)", sidebar)
	}
	if !sidebar && taskY != y+1 {
		t.Fatalf("shell widget row %d should be directly above task widget row %d", y, taskY)
	}
	screen.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
	screen.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	for until := time.Now().Add(time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		var detail string
		runtime.App().QueueUpdate(func() { detail = shellDocumentText(runtime.Model().(Model)) })
		if strings.Contains(detail, "Command:\necho sidebar smoke test") {
			return
		}
	}
	t.Fatal("tview mouse click did not open shell details")
}

func TestShellPickerIsCompactAndSelectable(t *testing.T) {
	m := shellSidebarModel(t)
	m.trackAgentShell(pirpc.Event{Type: "tool_execution_start", Raw: []byte(`{"toolName":"bash","toolCallId":"a","args":{"command":"echo compact"}}`)})
	m.OpenShells()
	runtime, screen := startShellTestTview(t, m, 140, 40)
	wait := func(check func() bool) {
		t.Helper()
		for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
			var ok bool
			runtime.App().QueueUpdate(func() { ok = check() })
			if ok {
				return
			}
		}
		t.Fatal("timed out waiting for shell picker or details")
	}
	var x, y int
	findRow := func() bool {
		cells, width, height := screen.GetContents()
		for row := 0; row < height; row++ {
			var line strings.Builder
			for _, c := range cells[row*width : (row+1)*width] {
				if len(c.Runes) == 0 {
					line.WriteByte(' ')
				} else {
					line.WriteRune(c.Runes[0])
				}
			}
			if i := strings.Index(line.String(), "Agent bash (running)"); i >= 0 {
				x, y = len([]rune(line.String()[:i])), row
				return true
			}
		}
		return false
	}
	wait(findRow)
	if x < 15 || y < 10 || y > 30 {
		t.Fatalf("shell list must be a centered popup, got row at (%d,%d)", x, y)
	}
	detailOpen := func() bool {
		return strings.Contains(shellDocumentText(runtime.Model().(Model)), "Command:\necho compact")
	}
	screen.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
	screen.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	wait(detailOpen)
	screen.InjectKey(tcell.KeyEscape, 0, tcell.ModNone)
	wait(findRow)
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	wait(detailOpen)
}

func shellSidebarModel(t *testing.T) Model {
	t.Helper()
	m := New(nil, t.TempDir())
	m.Mouse = true
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	return nm.(Model)
}

func clickShellRow(m Model, y int) Model {
	nm, _ := m.Update(tea.MouseMsg{X: m.mainW() + 2, Y: y, Action: tea.MouseActionRelease})
	return nm.(Model)
}

func shellDocumentText(m Model) string {
	if doc := m.NativeWorkspace().Document; doc != nil && len(doc.Parts) == 1 {
		return stripANSI(strings.Join(doc.Parts[0].Rows, "\n"))
	}
	return ""
}
