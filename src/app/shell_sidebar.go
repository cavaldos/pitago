package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"pitago/src/pirpc"
	tea "pitago/src/tui/ev"
)

const (
	shellListKind   = "shell-list"
	shellDetailKind = "shell-detail"
)

type shellActivityRow struct {
	source, id, name, status, command string
	pid                               int
	pi                                *pirpc.Client
	local                             *shellProc
}

// trackAgentShell sees only owned Pi events, including while following another session.
func (m *Model) trackAgentShell(ev pirpc.Event) bool {
	switch ev.Type {
	case "agent_settled", "pi_exited":
		changed := len(m.agentShells) > 0
		m.agentShells = nil
		if ev.Type == "pi_exited" {
			changed = changed || m.bashRunning
			m.bashRunning, m.bashCommand = false, ""
		}
		return changed
	case "tool_execution_start", "tool_execution_end":
		var p struct {
			ID   string `json:"toolCallId"`
			Name string `json:"toolName"`
			Args struct {
				Command string `json:"command"`
			} `json:"args"`
		}
		if json.Unmarshal(ev.Raw, &p) != nil || p.ID == "" {
			return false
		}
		if ev.Type == "tool_execution_end" {
			_, existed := m.agentShells[p.ID]
			delete(m.agentShells, p.ID)
			return existed
		}
		name := strings.ToLower(p.Name)
		if name != "bash" && name != "powershell" {
			return false
		}
		if m.agentShells == nil {
			m.agentShells = make(map[string]shellActivityRow)
		}
		m.agentShells[p.ID] = shellActivityRow{source: "Agent", id: p.ID, name: name, status: "running", command: p.Args.Command, pi: m.Pi}
		return true
	}
	return false
}

func (m Model) shellActivities() []shellActivityRow {
	var rows []shellActivityRow
	if p := m.shell; p != nil && !p.dead() {
		row := shellActivityRow{source: "Local", name: filepath.Base(p.bin), pid: p.cmd.Process.Pid, status: "idle", local: p}
		if m.shellRunning {
			row.status = "running"
			if n := len(m.shellHist); n > 0 {
				row.command = m.shellHist[n-1]
			}
		}
		rows = append(rows, row)
	}
	if m.bashRunning {
		rows = append(rows, shellActivityRow{source: "Pi", id: fmt.Sprint(m.bashSeq), name: "bash", status: "running", command: m.bashCommand, pi: m.Pi})
	}
	for _, id := range slices.Sorted(maps.Keys(m.agentShells)) {
		rows = append(rows, m.agentShells[id])
	}
	return rows
}

func cleanShellText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r != '\n' && unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, stripANSI(s))
}

func (r shellActivityRow) nameLabel() string {
	if r.pid != 0 {
		return fmt.Sprintf("%s #%d", r.name, r.pid)
	}
	return r.name
}

func (r shellActivityRow) commandLabel() string {
	if cmd := strings.Join(strings.Fields(cleanShellText(r.command)), " "); cmd != "" {
		return r.name + ": " + Short(cmd, 40)
	}
	return r.name
}

func (m Model) shellActivity() string {
	var labels []string
	for _, r := range m.shellActivities() {
		switch r.source {
		case "Local":
			labels = append(labels, fmt.Sprintf("Local %s (%s)", r.nameLabel(), r.status))
		case "Pi":
			labels = append(labels, "Pi "+r.commandLabel())
		case "Agent":
			prefix := "Agent "
			if n := len(m.agentShells); n > 1 {
				prefix += fmt.Sprintf("shell ×%d · ", n)
			}
			return strings.Join(append(labels, prefix+r.commandLabel()), " · ")
		}
	}
	return strings.Join(labels, " · ")
}

func (m Model) renderShellSidebar(b *strings.Builder, rows []shellActivityRow, width int) {
	if len(rows) == 0 {
		return
	}
	b.WriteString(sideTitleStyle.Render(fmt.Sprintf("Shells (%d)", len(rows))) + "\n")
	for _, r := range rows {
		dot, label := okStyle.Render("●"), r.commandLabel()
		if r.source == "Local" {
			label = r.nameLabel()
			if r.status == "idle" {
				dot = statusBarStyle.Render("○")
			}
		}
		b.WriteString(dot + " " + statusBarStyle.Render(Short(r.source+" "+label, width-2)) + "\n")
	}
	b.WriteString(m.sep() + "\n")
}

func (m Model) shellWidgetRows() []shellActivityRow {
	// shortcut: keep the task-area widget compact; the sidebar lists any overflow.
	popup := m.popupH() + m.atPopupH() + m.uiPopupH() + m.inputPopupH()
	limit := min(4, max(0, m.winH-m.inputHeight()-popup-3)) // keep room for the header, tasks and chat
	rows := m.shellActivities()
	return rows[:min(limit, len(rows))]
}

func (m Model) renderShellWidget(rows []shellActivityRow) string {
	lines := make([]string, 0, len(rows))
	for i, row := range rows {
		label := row.commandLabel()
		if row.source == "Local" {
			label = fmt.Sprintf("%s (%s)", row.nameLabel(), row.status)
		}
		prefix := "  › "
		if i == 0 {
			count := len(m.agentShells) + boolInt(m.bashRunning) + boolInt(rows[0].source == "Local")
			prefix = fmt.Sprintf("● Shells (%d) › ", count)
		}
		lines = append(lines, truncANSI(sideTitleStyle.Render(prefix)+statusBarStyle.Render(row.source+" "+label), max(1, min(m.winW, m.mainW()))))
	}
	return strings.Join(lines, "\n")
}

func (m Model) shellWidgetAt(x, y int) (shellActivityRow, bool) {
	if !m.ready || !m.Mouse || len(m.Dialogs) != 0 || x < 0 || x >= min(m.winW, m.mainW()) || y < 1 {
		return shellActivityRow{}, false
	}
	if len(m.agentShells) == 0 && !m.bashRunning && m.shell == nil {
		return shellActivityRow{}, false
	}
	layout := m.workspaceLayout()
	i := y - layout.shellTop
	if i < 0 || i >= len(layout.shellRows) {
		return shellActivityRow{}, false
	}
	return layout.shellRows[i], true
}

func (m Model) shellRowAt(x, y int) (shellActivityRow, bool) {
	if !m.ready || !m.Mouse || len(m.Dialogs) > 0 || !m.overSide(x) || y < 1 || y > m.sideVp.Height {
		return shellActivityRow{}, false
	}
	// The shell section starts with one header line at the top of the sidebar cache.
	i := y - 2 + m.sideVp.YOffset
	if i < 0 || i >= len(m.sideShellRows) {
		return shellActivityRow{}, false
	}
	return m.sideShellRows[i], true
}

func (m Model) shellDetailPage(d *Dialog) (lines []string, pageSize int) {
	command := cleanShellText(d.shellDetail.command)
	if command == "" {
		command = "—"
	}
	return strings.Split(ansi.Hardwrap(command, max(1, min(m.winW, 96)-8), true), "\n"), max(1, m.winH-10)
}

func (m Model) nativeShellDetail(d *Dialog) *tea.DocumentView {
	r := *d.shellDetail
	live, active := m.liveShell(r)
	status := "no longer active"
	if active {
		status = live.status
	}
	lines, page := m.shellDetailPage(d)
	start := min(d.Cursor, max(0, len(lines)-page))
	rows := []string{sideTitleStyle.Render("Shell details"), "Source: " + r.source, "Shell: " + cleanShellText(r.nameLabel()), "Status: " + status, "Command:"}
	rows = append(rows, lines[start:min(start+page, len(lines))]...)
	foot := "Esc close"
	if len(lines) > page {
		foot = "↑↓ scroll · " + foot
	}
	if active {
		if d.shellConfirm {
			foot = "Cancel the entire Agent turn? Y confirm · Esc back"
		} else {
			foot = shellStopLabel + " · " + foot
		}
	}
	rows = append(rows, statusBarStyle.Render(foot))
	return m.centerDocument(min(m.winW, 96), strings.Join(rows, "\n"))
}

func (m Model) scrollShellDetail(d *Dialog, delta int) {
	lines, page := m.shellDetailPage(d)
	d.Cursor = max(0, min(d.Cursor+delta, len(lines)-page))
}
