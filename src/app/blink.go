package app

import (
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"

	tea "pitago/src/tui/ev"
)

// blinkPhase is the on/off phase of the "still running" dot. The pet tick
// (500ms while a turn is busy) flips it, so a running tool block's bullet
// pulses at about 1Hz; blockKey includes it so the block re-renders.
var blinkPhase atomic.Bool

// shimmerPhase is the sweep position of the shimmer. Its own ticker runs
// faster than the pet tick so the sweep looks smooth; blockKey includes it
// so a running row re-renders on every step.
var shimmerPhase atomic.Int64

type shimmerTickMsg struct{}

const shimmerTickEvery = 80 * time.Millisecond

func shimmerTickCmd() tea.Cmd {
	return tea.Tick(shimmerTickEvery, func(time.Time) tea.Msg { return shimmerTickMsg{} })
}

// shimmering reports whether any shimmer is visible right now.
func (m Model) shimmering() bool {
	return m.thinking || m.shellRunning || m.compacting || m.branchSummarizing || m.pet.status.Busy()
}

func setBlink(on bool) { blinkPhase.Store(on) }

func setShimmer(tick int) { shimmerPhase.Store(int64(tick)) }

func advanceShimmer() { shimmerPhase.Add(1) }

func shimmerFrame() int { return int(shimmerPhase.Load()) }

// blinkOn reports whether the running dot is lit; true by default so a
// block rendered before the first tick shows its dot.
func blinkOn() bool { return !blinkPhase.Load() }

// runningDot is the compact tool header's dot while the call runs: the
// normal glyph, alternating with a dim dot.
func runningDot() string {
	if blinkOn() {
		// Tool.Running falls back to muted, so borrow the bright text color
		// for the lit half of the blink; otherwise it looks permanently off.
		return lipgloss.NewStyle().Bold(true).Foreground(cText).Render("●")
	}
	return statusBarStyle.Render("·")
}

// runningBullet is the framed tool header's bullet while the call runs.
func runningBullet() string {
	if blinkOn() {
		return statusBarStyle.Render("○")
	}
	return statusBarStyle.Render("·")
}
