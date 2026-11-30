package app

import (
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"pitago/src/components/format"
)

// Consecutive thinking and tool activity folds into a clickable summary row.

// groupableTool reports whether a block can join a summary group.
func groupableTool(bl Block) bool {
	switch bl.Kind {
	case "thinking":
		return strings.TrimSpace(bl.Text) != ""
	case "bash":
		return true
	case "tool":
		return len(bl.Images) == 0
	default:
		return false
	}
}

// invisibleBlock reports blocks renderOneBlock skips, which must not break
// a run of tool calls (empty streaming leftovers, hidden thinking).
func (m *Model) invisibleBlock(bl Block) bool {
	if (bl.Kind == "assistant" || bl.Kind == "thinking") && strings.TrimSpace(bl.Text) == "" {
		return true
	}
	return bl.Kind == "thinking" && m.HideThinking
}

// computeToolGroups fills m.toolGroup: for every block in a run of two or
// more groupable tool calls, the index of the run's first block; -1 for
// every other block.
func (m *Model) computeToolGroups() {
	if len(m.toolGroup) != len(m.blocks) {
		m.toolGroup = make([]int, len(m.blocks))
	}
	for i := range m.toolGroup {
		m.toolGroup[i] = -1
	}
	head, count := -1, 0
	var members []int
	flush := func() {
		if count >= 2 {
			for _, k := range members {
				m.toolGroup[k] = head
			}
		}
		head, count, members = -1, 0, members[:0]
	}
	for i, bl := range m.blocks {
		switch {
		case groupableTool(bl):
			if head < 0 {
				head = i
			}
			count++
			members = append(members, i)
		case m.invisibleBlock(bl):
			// Transparent: keeps the run going.
		default:
			flush()
		}
	}
	flush()
}

// groupMembers lists the block indices of the group headed at head.
func (m *Model) groupMembers(head int) []int {
	var out []int
	for i := head; i < len(m.toolGroup); i++ {
		switch {
		case m.toolGroup[i] == head:
			out = append(out, i)
		case m.toolGroup[i] < 0 && m.invisibleBlock(m.blocks[i]):
			// skipped block inside the run
		default:
			return out
		}
	}
	return out
}

// groupCollapsed reports whether the group headed at head shows only its
// summary row.
func (m *Model) groupCollapsed(head int) bool {
	return !m.expandTools && !m.blocks[head].GroupOpen
}

// toolGroupKey fingerprints everything a group's rendering depends on, so
// the per-block render cache misses when a member changes.
func (m *Model) toolGroupKey(i int) uint64 {
	head := m.toolGroup[i]
	h := fnv.New64a()
	fmt.Fprintf(h, "group\x00%d\x00%v", i-head, m.groupCollapsed(head))
	if i == head {
		for _, k := range m.groupMembers(head) {
			bl := m.blocks[k]
			fmt.Fprintf(h, "\x00%s\x00%s", bl.ToolName, bl.ToolStatus)
		}
		if m.groupRunning(head) {
			fmt.Fprintf(h, "\x00blink\x00%v", blinkOn())
			if m.groupRunningBash(head) {
				fmt.Fprintf(h, "\x00shimmer\x00%d", shimmerFrame())
			}
		}
	}
	return h.Sum64()
}

func (m *Model) groupRunning(head int) bool {
	for _, k := range m.groupMembers(head) {
		bl := m.blocks[k]
		// Only live tool calls carry a status; thinking text and shell
		// echoes have none, and an empty status reads as running — without
		// the kind guard the group dot blinks forever after the turn ends.
		if bl.Kind == "tool" && format.ToolStatusClass(bl.ToolStatus) == format.StatusRunning {
			return true
		}
	}
	return false
}

// groupRunningBash reports whether a live agent shell call is folded into
// this group; only those get the shimmer (local shell echoes are not tools).
func (m *Model) groupRunningBash(head int) bool {
	for _, k := range m.groupMembers(head) {
		bl := m.blocks[k]
		if bl.Kind == "tool" && format.ToolStatusClass(bl.ToolStatus) == format.StatusRunning &&
			format.ToolKind(bl.ToolName) == format.KindShell {
			return true
		}
	}
	return false
}

// renderToolGroupSummary renders the one-line summary for the group headed
// at head: "● Read 3 files, ran 1 shell command".
func (m *Model) renderToolGroupSummary(head, w int) string {
	members := m.groupMembers(head)
	running, failed := false, false
	type tally struct {
		label string
		count int
	}
	var order []string
	counts := map[string]*tally{}
	for _, k := range members {
		bl := m.blocks[k]
		// Same kind guard as groupRunning: only tool calls have a status.
		if bl.Kind == "tool" {
			switch format.ToolStatusClass(bl.ToolStatus) {
			case format.StatusRunning:
				running = true
			case format.StatusError:
				failed = true
			}
		}
		key, label := "tool", "tool"
		switch {
		case bl.Kind == "thinking":
			key, label = "thought", "thought"
		case bl.Kind == "bash":
			key, label = "command", "command"
		case strings.EqualFold(strings.TrimSpace(bl.ToolName), "bash"):
			key, label = "command", "command"
		case strings.EqualFold(strings.TrimSpace(bl.ToolName), "read"):
			key, label = "read", "read"
		}
		if t, ok := counts[key]; ok {
			t.count++
		} else {
			counts[key] = &tally{label: label, count: 1}
			order = append(order, key)
		}
	}
	parts := make([]string, 0, len(order))
	for _, key := range order {
		t := counts[key]
		label := t.label
		if t.count != 1 {
			label += "s"
		}
		parts = append(parts, fmt.Sprintf("%d %s", t.count, label))
	}
	text := strings.Join(parts, ", ")
	if text != "" && running {
		text += "…"
	}

	dot := runningDot()
	switch {
	case running:
	case failed:
		dot = errStyle.Render("●")
	default:
		dot = okStyle.Render("●")
	}
	hint := " (click to expand)"
	if !m.groupCollapsed(head) {
		hint = " (click to collapse)"
	}
	nameSt := lipgloss.NewStyle().Bold(true).Foreground(cText)
	avail := max(w-2-lipgloss.Width(hint), 8)
	lbl := Short(text, avail)
	if m.groupRunningBash(head) {
		lbl = shimmerText(lbl)
	} else {
		lbl = nameSt.Render(lbl)
	}
	row := dot + " " + lbl
	if lipgloss.Width(text) <= avail {
		row += toolStyle.Render(hint)
	}
	// The last command's output tail rides under the counts, so a
	// collapsed group still shows what the shell actually said.
	if !m.groupCollapsed(head) {
		// Open group: the full call renders right below.
		return row
	}
	if tail := m.groupBashTail(head, w); tail != "" {
		row += "\n" + tail
	}
	return row
}

// groupBashTail returns the last two non-empty lines of the group's most
// recent command output, dimmed and indented under the summary counts.
func (m *Model) groupBashTail(head, w int) string {
	members := m.groupMembers(head)
	for i := len(members) - 1; i >= 0; i-- {
		bl := m.blocks[members[i]]
		out := ""
		switch {
		case bl.Kind == "bash":
			_, after, _ := strings.Cut(bl.Text, "\n")
			out = after
		case bl.Kind == "tool" && strings.EqualFold(strings.TrimSpace(bl.ToolName), "bash"):
			out = bl.ToolResult
		default:
			continue
		}
		var lines []string
		for _, ln := range strings.Split(out, "\n") {
			if t := strings.TrimSpace(stripANSI(ln)); t != "" {
				lines = append(lines, t)
			}
		}
		lo := max(len(lines)-2, 0)
		tail := lines[lo:]
		for j := range tail {
			tail[j] = statusBarStyle.Render("  " + Short(tail[j], w-4))
		}
		return strings.Join(tail, "\n")
	}
	return ""
}

// isGroupSummaryRow reports whether screen row screenY is the summary row
// of a tool group headed at block i, so a click there folds the group
// instead of opening the first call.
func (m *Model) isGroupSummaryRow(i, screenY int) bool {
	if i < 0 || i >= len(m.toolGroup) || m.toolGroup[i] != i || i >= len(m.blockRows) {
		return false
	}
	chatVp := m.chatViewport()
	return chatVp.YOffset+(screenY-1) == m.blockRows[i]
}
