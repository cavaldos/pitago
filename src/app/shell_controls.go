package app

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	tea "pitago/src/tui/ev"
)

const shellStopLabel = "[s] Stop"

// OpenShells opens the same details as clicking a widget row, without using the mouse.
func (m *Model) OpenShells() tea.Cmd {
	d := &Dialog{Kind: shellListKind, Title: "Active shells", shellChoices: m.shellActivities()}
	for _, r := range d.shellChoices {
		d.Options = append(d.Options, cleanShellText(r.source+" "+r.nameLabel()+" ("+r.status+")"))
		d.Descs = append(d.Descs, r.commandLabel())
	}
	if len(d.Options) == 0 {
		d.Message = "No active shells."
	}
	d.Reindex()
	m.Dialogs = append(m.Dialogs, d)
	m.Refresh()
	return nil
}

func (m Model) liveShell(target shellActivityRow) (shellActivityRow, bool) {
	for _, row := range m.shellActivities() {
		if row.source == target.source && row.id == target.id && row.local == target.local && row.pi == target.pi {
			return row, true
		}
	}
	return shellActivityRow{}, false
}

func (m Model) stopSelectedShell(d *Dialog, confirmed bool) (tea.Model, tea.Cmd) {
	row, active := m.liveShell(*d.shellDetail)
	if !active {
		d.shellConfirm = false
		return m, nil
	}
	switch row.source {
	case "Local":
		m.exitShellMode()
	case "Pi":
		if row.pi != nil {
			return m, m.abortBashCmd()
		}
	case "Agent":
		if !confirmed {
			d.shellConfirm = true
			return m, nil
		}
		d.shellConfirm = false
		if pi := row.pi; pi != nil {
			return m, func() tea.Msg {
				_, err := pi.Abort()
				if err != nil {
					return PiOpMsg{Op: "shell-stop", Err: err}
				}
				return nil // the agent events report when the tool has actually ended
			}
		}
	}
	return m, nil
}

func (m Model) updateShellDetail(d *Dialog, key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		if d.shellConfirm {
			d.shellConfirm = false
			return m, nil
		}
		return m.dismissDialog(d)
	case tea.KeyUp:
		m.scrollShellDetail(d, -1)
	case tea.KeyDown:
		m.scrollShellDetail(d, 1)
	case tea.KeyRunes:
		if key.Paste || key.Alt {
			return m, nil
		}
		switch strings.ToLower(key.String()) {
		case "s":
			return m.stopSelectedShell(d, false)
		case "y":
			if d.shellConfirm {
				return m.stopSelectedShell(d, true)
			}
		}
	}
	return m, nil
}

func (m Model) updateShellDetailMouse(d *Dialog, mouse tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch mouse.Button {
	case tea.MouseButtonWheelUp:
		m.scrollShellDetail(d, -3)
	case tea.MouseButtonWheelDown:
		m.scrollShellDetail(d, 3)
	case tea.MouseButtonLeft:
		if mouse.Action == tea.MouseActionRelease && !d.shellConfirm {
			if _, active := m.liveShell(*d.shellDetail); active {
				doc := m.nativeShellDetail(d)
				part := doc.Parts[0]
				x := mouse.X - doc.Bounds.X - part.X
				y := mouse.Y - doc.Bounds.Y - part.Y
				if y == len(part.Rows)-1 && x >= 0 && x < ansi.StringWidth(shellStopLabel) {
					return m.stopSelectedShell(d, false)
				}
			}
		}
	}
	return m, nil
}
