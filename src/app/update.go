package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "pitago/src/tui/ev"
	"pitago/src/tui/viewport"

	"pitago/src/components/chat"
	"pitago/src/components/pet"
	"pitago/src/ext"
	"pitago/src/extension"
	"pitago/src/pirpc"
)

// sideScrollKey maps Ctrl+scroll keys to their plain equivalent for the
// sidebar viewport (whose KeyMap only matches plain keys). Plain ↑↓ stays
// on chat scroll, so Ctrl is the no-mouse sidebar path.
func sideScrollKey(t tea.KeyType) (tea.KeyType, bool) {
	switch t {
	case tea.KeyCtrlUp:
		return tea.KeyUp, true
	case tea.KeyCtrlDown:
		return tea.KeyDown, true
	case tea.KeyCtrlPgUp:
		return tea.KeyPgUp, true
	case tea.KeyCtrlPgDown:
		return tea.KeyPgDown, true
	case tea.KeyCtrlHome:
		return tea.KeyHome, true
	case tea.KeyCtrlEnd:
		return tea.KeyEnd, true
	}
	return t, false
}

// Update runs one message and then syncs native pickers (tviewrt) with the
// dialog stack; see nativepicker.go.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if r, ok := msg.(tea.PickerResultMsg); ok {
		return m.pickerResult(r)
	}
	nm, cmd := m.update(msg)
	if NativeMenus {
		// Settings confirmers can synchronously replace themselves with a
		// native picker (for example Thinking) and return the model pointer.
		if p, ok := nm.(*Model); ok && m.settingsDialog() != nil {
			nm = *p
		}
		if mm, ok := nm.(Model); ok {
			return mm.syncNativePicker(cmd)
		}
	}
	return nm, cmd
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Toasts expire by wall clock: prune on every message so a missed
	// dismissal tick still clears (the tick itself just triggers repaint).
	m.pruneToasts()
	// Live bridge transport bypasses dialog capture: an attach closes local
	// dialogs, and a reconnect/disconnect must always reach the model.
	if lm, ok := msg.(liveMsg); ok {
		return m, m.applyLive(lm.generation, lm.message)
	}
	// Detach and owned-child isolation are global, even behind a read-only
	// picker/dialog. In particular, Ctrl+D must never become "close dialog":
	// in follow mode it detaches (Ctrl+Q is the same detach key).
	if km, ok := msg.(tea.KeyMsg); ok && m.followRemote && km.Type == tea.KeyCtrlD {
		return m, m.detachLive()
	}
	if pm, ok := msg.(piEventMsg); ok {
		changed := m.trackAgentShell(pm.Event)
		if m.followRemote {
			if changed {
				m.refreshSidebar(time.Now())
			}
			return m, nil
		}
	}
	if d := m.settingsDialog(); d != nil {
		switch p := msg.(type) {
		case tea.SettingsFilterMsg:
			return m.updateNativeSettingsFilter(d, string(p))
		case tea.SettingsPointerMsg:
			return m.updateNativeSettingsPointer(d, p)
		}
	}

	// OAuth flow messages run while its dialog is open, so they must
	// pass before the dialog gate below swallows unknown messages.
	if nm, cmd, ok := m.handleOAuthMsg(msg); ok {
		return nm, cmd
	}
	// A Replace picker targets the open dialog in place (Tab scope swap),
	// not a second dialog — it bypasses dialog capture to the main switch.
	// dialog captures all keys while open
	if len(m.Dialogs) > 0 && !replaceIntoOpen(m.Dialogs[0], msg) {
		// Wheel scrolls the settings hub list (locked to the dialog —
		// the chat/sidebar behind never moves); every other mouse event
		// stays swallowed while a dialog is open.
		if mm, ok := msg.(tea.MouseMsg); ok {
			if d := m.Dialogs[0]; d.Kind == "pconfig" && len(d.Provs) > 0 &&
				(mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown) {
				return m.updatePconfigWheel(d, mm.Button == tea.MouseButtonWheelDown)
			}
			// Trace windows: wheel over the left list moves the selection,
			// wheel over the detail scrolls it (chat/sidebar stay behind).
			if d := m.Dialogs[0]; (d.Kind == "trajectory" || d.Kind == "tree" || d.Kind == "mcp") &&
				(mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown) {
				if d.Kind == "tree" {
					return m.updateTreeWheel(d, mm)
				}
				if d.Kind == "mcp" {
					// The /mcp list is a plain row list with no detail
					// pane, so the wheel moves the selection exactly as
					// it does on the tree.
					return m.updateListWheel(d, mm)
				}
				return m.updateTrajWheel(d, mm)
			}
			// /focus owns every mouse event: wheel per pane, tree clicks,
			// click/drag line selection in the code pane.
			if d := m.Dialogs[0]; d.Kind == focusKind {
				return m.updateFocusMouse(d, mm)
			}
			if d := m.Dialogs[0]; d.Kind == shellDetailKind {
				return m.updateShellDetailMouse(d, mm)
			}
			if d := m.Dialogs[0]; d.Kind == "notification" &&
				(mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown) {
				return m.updateTrajWheel(d, mm)
			}
			// Click-to-select on the tree and its "Summarize branch?" step: a
			// click selects a row, a click on the selected row is Enter. Mouse
			// is off by default (Alt+M), so this path stays a convenience over
			// the keyboard, never a second code path with its own rules.
			if mm.Action == tea.MouseActionPress && mm.Button == tea.MouseButtonLeft {
				if d := m.Dialogs[0]; d.Kind == treeKind {
					nm, cmd, _ := m.clickTreeDialog(d, mm)
					return nm, cmd
				}
				if d := m.Dialogs[0]; d.Kind == treeSummaryKind {
					nm, cmd, _ := m.clickTreeSummary(d, mm)
					return nm, cmd
				}
				// Painted two-column trace dialogs: click a list row to
				// select it, click the selected row to confirm.
				if d := m.Dialogs[0]; d.Kind == "trajectory" || d.Kind == "sessions" || d.Kind == "notification" {
					nm, cmd, _ := m.clickTraceDialog(d, mm)
					return nm, cmd
				}
			}
			return m, nil
		}
		if km, ok := msg.(tea.KeyMsg); ok {
			// Alt+M toggles mouse even with a dialog open (filter boxes
			// would otherwise swallow it as the letter "m").
			if km.Alt && km.Type == tea.KeyRunes && len(km.Runes) == 1 &&
				(km.Runes[0] == 'm' || km.Runes[0] == 'M') {
				return m, m.ToggleMouse("")
			}
			nm, cmd := m.updateDialog(km)
			if km.Type == tea.KeyEsc {
				if um, ok := nm.(Model); ok {
					um.escArm = time.Time{} // Esc closed a dialog: reset cancel arm
					return um, cmd
				}
			}
			return nm, cmd
		}
		// A dialog captures keys and mouse, but pi keeps working behind it:
		// its events stay live (status/notify/pet/turn/todos) — except a
		// second dialog request, which is queued (FIFO) instead of stacked
		// and is promoted as soon as the stack empties. Other async
		// results stay swallowed — except paste
		// (Ctrl+V into the /login key field must land), the quit/esc
		// disarms (an arm must always expire, even behind a dialog), the
		// pet clock (elapsed/face animation is UI-only and must not
		// freeze), the copyHint retirement (a copy confirmation raised by
		// a dialog's own keypress must be able to expire behind that same
		// dialog, or it sticks until the dialog closes), and the /login
		// stay-open pipeline (save/rename → respawn →
		// reconnect must complete without closing the picker). The
		// deferred file-I/O messages belong to that same pipeline: they are
		// the second half of an action taken inside a dialog, so swallowing
		// them here would strand the dialog mid-action.
		if em, ok := msg.(piEventMsg); ok {
			if em.Event.Type != "extension_ui_request" ||
				!extension.IsDialogRequest(em.Event.Raw) {
				return m.handleEvent(em.Event)
			}
			// Park it. The old `return m, nil` dropped the payload on the
			// floor without answering, so pi's pending request never
			// resolved: the extension blocked on our UI until its own
			// timeout — forever, when it set none.
			m.queueDialogRequest(em.Event.Raw)
			return m, nil
		}
		switch tm := msg.(type) {
		case PiOpMsg:
			if tm.Op != "bash" && tm.Op != "abort-bash" && tm.Op != "shell-stop" {
				return m, nil
			}
		case TrajectoryMsg:
			// Live refreshes target the open /trajectory window itself;
			// a fresh /trajectory run stays swallowed like before.
			if !tm.Live {
				return m, nil
			}
		case tea.WindowSizeMsg, pasteDoneMsg, orcaTermDoneMsg, quitDisarmMsg, escDisarmMsg,
			clearCopyHintMsg,
			petTickMsg, petFlashMsg, streamFlushMsg,
			// A shell line that finished while a dialog opened: its output
			// is already on its way to the transcript, so swallowing it
			// would lose it and leave the shell latched as running.
			shellOutMsg,
			LoginKeyMsg, RenameKeyMsg, respawnMsg, connectedMsg, CmdsRefreshMsg,
			SettingsMsg, SettingsRefreshMsg, MarketMsg, MarketSearchMsg,
			MarketStarsMsg, MarketSortMsg, PluginChangeMsg, PluginTickMsg,
			LoginSyncedMsg, LoginReloadMsg, OAuthGoneMsg, SettingWrittenMsg,
			LoginSwitchMsg, LoginDeleteMsg, LoginRenameOpenMsg, LogoutDoneMsg,
			LogoutListMsg, McpMsg, McpActionMsg, McpConfigMsg, QuotaMsg,
			// The model picker's Ctrl+T probe result: the picker is open
			// while it runs, so swallowing it would strand the details
			// column on "calling…" forever.
			ModelProbeMsg:
		default:
			return m, nil
		}
	}

	// In external follow mode, only display/navigation and quit remain live.
	// This guard sits after dialog capture but before textarea/input and all
	// RPC control paths, making prompt/steer/abort/model/session impossible.
	if km, ok := msg.(tea.KeyMsg); ok {
		if nm, cmd, handled := m.handleFollowKey(km); handled {
			return nm, cmd
		}
	}

	// Wheel never touches input history: ↑↓ recalls when the input is
	// empty (mouse on only — with mouse off plain ↑↓ may be a wheel
	// scroll, see the KeyUp/KeyDown cases), wheel scrolls viewports only
	// (sidebar when hovered, chat otherwise). Early return so no
	// textarea/popup/history path below can see it.
	if mm, ok := msg.(tea.MouseMsg); ok && m.ready &&
		mm.Action == tea.MouseActionPress &&
		(mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown ||
			mm.Button == tea.MouseButtonWheelLeft || mm.Button == tea.MouseButtonWheelRight) {
		var c tea.Cmd
		if m.overSide(mm.X) {
			m.sideVp, c = vpUpdate(m.sideVp, msg)
		} else {
			m.vp, c = vpUpdate(m.vp, msg)
			// Reports the filter coalesced away still count.
			if n := takeWheelCarry(); n > 0 {
				m.vp.ScrollDown(n * 3)
			} else if n < 0 {
				m.vp.ScrollUp(-n * 3)
			}
		}
		// No Refresh here: a wheel report only moves an offset, so the
		// transcript and sidebar are still current. Re-rendering them per
		// event is what made long chats scroll in jerks (see wheelTo).
		return m, c
	}

	switch msg := msg.(type) {
	case tea.MenuResultMsg:
		return m.menuResult(msg)
	case tea.WindowSizeMsg:
		m.winW, m.winH = msg.Width, msg.Height
		mainW := m.mainW()
		// Layout fits winH exactly: header(1) + viewport + input(6 + tray:
		// textarea 3 + footer 1 + border 2 + image chips 0/1). Keep the
		// base budget independent of the current tray; applyPopupH owns
		// subtracting the tray when it changes without a resize.
		baseVpH := msg.Height - 7
		if baseVpH < 5 {
			baseVpH = 5
		}
		m.baseVpH = baseVpH
		vpH := baseVpH - m.chipH()
		if vpH < 5 {
			vpH = 5
		}
		if !m.ready {
			m.vp = viewport.New(mainW, vpH)
			m.sideVp = viewport.New(m.sideInnerW(), m.sideContentH())
			m.chatContent = "" // fresh viewport holds no content yet
			m.ready = true
		} else {
			m.vp.Width = mainW
			m.vp.Height = vpH
			m.sideVp.Width = m.sideInnerW()
			m.syncSideH() // reserves the quit-arm footer line while armed
			if m.cmdOpen || m.atOpen || m.isInlineUI() || m.inputOpen() || m.teamPanelActive() {
				// Resizing with a popup open must keep the winH budget:
				// shrink the chat like a keystroke would (and clamp the
				// popup scroll offset to its new window). The live team
				// panel reserves rows the same way, so a resize has to
				// re-sync it too or the panel would sit on the full chat.
				m.ensureCmdVisible()
				m.applyPopupH()
			}
		}
		m.ta.SetWidth(mainW - 6)
		m.Refresh()
		return m, nil

	case selectionTickMsg:
		// 33 ms edge-scroll pulse while a drag is held at the viewport edge.
		return m.updateSelectionTick()

	case subagentsTickMsg:
		m.refreshSubagents(false)
		m.Refresh()
		return m, subagentsTickCmd()

	case connectedMsg:
		if m.followRemote {
			return m, nil // an in-flight owned fetch must not replace remote history
		}
		// A fetch queued against an older pi (the self-heal re-arm outlives a
		// respawn) must be dropped, not applied: its client is closed, so its
		// error is about the old child and would paint a fake "cannot connect
		// to pi" over a session that is already healthy.
		if msg.client != nil && msg.client != m.Pi {
			return m, nil
		}
		if msg.err != nil {
			m.connErr = msg.err.Error()
			m.Status = "cannot connect to pi"
			m.Refresh()
			// A budget that ran out on a live-but-slow pi must not dead-end
			// the TUI: keep polling in the background and let a later
			// success clear the red line.
			if msg.retry {
				return m, m.fetchAllLater(m.probeOrDefault().RetryAfter)
			}
			return m, nil
		}
		m.ModelLbl = msg.state.Model.ID
		m.ModelProv = msg.state.Model.Provider
		if m.ModelLbl == "" {
			m.ModelLbl = msg.state.Model.Name
		}
		m.thinkLvl = msg.state.ThinkingLevel
		m.autoCompact = msg.state.AutoCompaction
		m.reconcileCompacting(msg.state)
		m.ctxWindow = msg.state.Model.ContextWindow
		m.sessStart = time.Now()
		m.pushRecent(msg.state.Model.Provider, m.ModelLbl, m.ModelLbl)
		if msg.state.SessionName != "" {
			m.session = msg.state.SessionName
		} else {
			m.session = ShortID(msg.state.SessionID)
		}
		m.Stats = msg.stats
		m.sessBreak = pirpc.UsageBreakdown(msg.entries)
		m.Cmds = mergeCommands(m.builtins, msg.cmds)
		m.refreshCmds() // reconnect can replace Cmds under an open / popup (stale indices panic render)
		m.Todos = restoreTodos(msg.msgs)
		m.syncTaskRuntime()
		m.MCP = getMcpServers()
		m.Plugins = getPlugins()
		m.sessionFile = msg.state.SessionFile
		m.refreshPiTasks() // store file covers /tasks-menu edits (no RPC)
		m.Subagents = restoreSubagentsFromMessages(msg.msgs)
		m.refreshSubagents(true)
		m.blocks = nil
		m.jumpBlock = -1 // a jump mark belongs to the transcript it was set in
		m.unsend = nil   // its block index belongs to that transcript too
		m.tools = make(map[string]int)
		m.progressByKey = make(map[string]int)
		m.hist = nil
		m.histIdx = -1
		// A fresh pi process has no bash running and no retry in flight;
		// stale latches would block Esc and "!cmd" forever.
		m.bashRunning, m.bashCommand = false, ""
		m.retrying = false
		m.restore(msg.msgs)
		m.Status = "ready"
		// The latch itself was reconciled from get_state above; only the
		// status line is re-stated here, because the connect arm owns it.
		if m.compacting {
			m.Status = "compacting context…"
		}
		m.connErr = "" // a later success clears the startup error line
		m.connected = true
		m.planOn = false // fresh connect: plan latch is live-only
		m.clearTeamWidgetState()
		m.RefreshFollow()
		// Fresh pi: the sidebar's thinking-level list is model-specific and
		// was just thrown away with the old process.
		// The quota snapshot is fetched once here too, stale-only and off
		// the event loop: /quota and the QUOTA section are already populated
		// by the time the first turn ends.
		return m, tea.Batch(m.ensureTaskTick(), m.FetchLevels(), m.RefreshQuota(true))

	case piEventMsg:
		if m.followRemote {
			return m, nil // never mix the owned child's transcript into follow mode
		}
		return m.handleEvent(msg.Event)

	case statsMsg:
		if m.followRemote {
			return m, nil
		}
		if msg.err == nil {
			m.Stats = msg.stats
			if m.ctxWindow == 0 {
				m.ctxWindow = msg.stats.ContextWin
			}
			if m.pendSpeed {
				m.pendSpeed = false
				if !m.turnStart.IsZero() {
					d := time.Since(m.turnStart)
					m.lastDur = d.Round(time.Second)
					if secs := d.Seconds(); secs > 0 {
						if delta := msg.stats.Out - m.turnOutBase; delta > 0 {
							m.lastSpeed = float64(delta) / secs
						} else {
							m.lastSpeed = 0
						}
					}
				}
			}
			m.Refresh()
		}
		return m, nil

	case stateRefreshMsg:
		if m.followRemote {
			return m, nil
		}
		var levelsCmd tea.Cmd // refetched below only if model/level moved
		if msg.err == nil {
			lbl := msg.state.Model.ID
			if lbl == "" {
				lbl = msg.state.Model.Name
			}
			prevLbl, prevLvl := m.ModelLbl, m.thinkLvl
			if lbl != "" {
				m.ModelLbl = lbl
				m.ModelProv = msg.state.Model.Provider
			}
			m.thinkLvl = msg.state.ThinkingLevel
			// The level list belongs to the model: refetch when either the
			// model or the active level changed. stateRefreshMsg fires on
			// every poll, so an unconditional fetch would spam pi with RPC.
			if lbl != prevLbl || m.thinkLvl != prevLvl {
				levelsCmd = m.FetchLevels()
			}
			m.autoCompact = msg.state.AutoCompaction
			m.reconcileCompacting(msg.state)
			if msg.state.Model.ContextWindow > 0 {
				m.ctxWindow = msg.state.Model.ContextWindow
			}
			m.pushRecent(msg.state.Model.Provider, m.ModelLbl, m.ModelLbl)
			if msg.state.SessionFile != "" {
				m.sessionFile = msg.state.SessionFile
				// New identity → new store file: re-read now, otherwise the
				// sidebar keeps the old session's list until the next tool
				// event or menu step (looks like a "delayed" update).
				m.refreshPiTasks()
				m.refreshSubagents(true)
			}
			if !msg.state.IsStreaming && m.thinking && !m.taskActive() && !m.hasInProgressTask() && !m.hasRunningTool() {
				// A settle swallowed behind an open dialog: the turn really
				// ended. (A just-sent prompt self-heals: agent_start
				// re-anchors the pet and flips the status back.) Only reset
				// when no tool/task is still running: pi can report not
				// streaming between tool rounds, and resetting then would
				// make a live turn look idle (and Esc stop working).
				m.thinking = false
				m.Status = "ready"
				m.Refresh()
				return m, tea.Batch(m.petSettled(), levelsCmd)
			}
			m.Refresh()
		}
		return m, levelsCmd

	case wsTickMsg:
		return m, tea.Batch(m.wsRefresh(), m.pollWs())

	case wsMsg:
		m.ws = msg.data
		m.MCP = getMcpServers()
		m.Plugins = getPlugins()
		m.Refresh()
		return m, nil

	case sentAckMsg:
		if msg.prompt && m.unsend != nil && m.unsend.text == msg.text {
			// Refused or healed into the follow-up queue: there is no turn
			// of its own to take back. Accepted: pi started the run, so an
			// abort from now on reaches it.
			if msg.err != nil || msg.queued {
				m.unsend = nil
			} else {
				u := *m.unsend
				u.started = true
				m.unsend = &u
			}
		}
		if msg.err != nil {
			// A refused send must not cost the user their words: pi took
			// nothing, so the text (and the image chips it carried) go
			// back into the editor, pi's own reason on top.
			if msg.text != "" {
				m.restoreQueuedToEditor([]string{msg.text})
			}
			if len(msg.tray) > 0 {
				m.imgAtts = append(msg.tray, m.imgAtts...)
				m.applyPopupH()
			}
			m.AddBlock(Block{Kind: "notice", Text: msg.err.Error(), Err: true})
			m.thinking = false
			m.Status = "ready"
			m.Refresh()
			return m, nil
		}
		if msg.queued {
			// Healed: the message is in pi's follow-up queue, not lost.
			m.AddBlock(Block{Kind: "notice", Text: "pi was still streaming — queued as a follow-up"})
			m.Refresh()
		}
		return m, nil

	case PiOpMsg:
		return m.handlePiOp(msg)

	case shellOutMsg:
		// One shell line finished: rendered as a chat block. A result
		// from a shell we already dropped is discarded (handleShellOut).
		return m.handleShellOut(msg)

	case escAbortMsg:
		// Queued steer/follow-up text goes back above whatever the user
		// has typed now; only the abort itself is reported. A taken-back
		// prompt goes back too, on top, and leaves the transcript.
		if msg.unsent != nil {
			m.takeBack(msg.unsent, msg.restored)
			m.unsend = nil
		} else if len(msg.restored) > 0 {
			m.restoreQueuedToEditor(msg.restored)
		}
		if msg.unsendErr != nil {
			m.AddBlock(Block{Kind: "notice", Text: "could not take the message back: " + msg.unsendErr.Error(), Err: true})
		}
		if msg.err != nil {
			m.AddBlock(Block{Kind: "notice", Text: msg.err.Error(), Err: true})
			m.thinking = false
			m.Status = "ready"
		} else if !m.thinking {
			// An abort that did not correspond to a live streaming turn
			// (e.g. a stale running tool/task) has nothing left to settle,
			// so drop the "cancelling…" label instead of leaving it stuck.
			m.Status = "ready"
		}
		m.Refresh()
		return m, nil

	case extensionCmdAckMsg:
		// A synchronous extension command may own a visible lifecycle
		// (beginExtCmd/endExtCmd in src/app/extui_state.go). When it does,
		// the ack closes that window with the real error instead of printing
		// a bare inline notice — so a command never reports failure twice
		// and never looks silent. Commands with no lifecycle keep the
		// original inline notice.
		if msg.err != nil {
			if m.extCmdPending(msg.name) {
				m.endExtCmd(msg.name, msg.err, false)
				m.Refresh()
			} else {
				m.AddBlock(Block{Kind: "notice", Text: msg.err.Error(), Err: true})
				m.Refresh()
			}
		}
		return m, nil

	case teamWatchdogMsg:
		// The deadline for one dispatched /team. handleTeamWatchdog drops
		// stale ticks (already delivered, superseded, or never armed) and
		// only the live token can close the window with a visible reason.
		m.handleTeamWatchdog(msg)
		return m, nil

	case pasteDoneMsg:
		m.applyPaste(msg)
		return m, nil

	case orcaTermDoneMsg:
		host := msg.host
		if host == "" {
			host = "pane host"
		}
		switch {
		case errors.Is(msg.err, errNoSurfaceCtl):
			// Host-agnostic degradation, not a failure: no pane host here.
			m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("%s — no pane host installed, %s left untouched", msg.handle, host)})
		case msg.err != nil:
			// The retry hint must be the failing host's own discovery verb.
			// Hardcoding one here rendered `cmux terminal list --json` on a
			// cmux row — another host's grammar, on a command that does not
			// exist for this host.
			retry := msg.hints.list
			if retry == "" {
				m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("%s %s failed (%s) — pane untouched", host, msg.action, msg.err), Err: true})
				break
			}
			m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("%s %s failed (%s) — pane untouched (retry: %s)", host, msg.action, msg.err, retry), Err: true})
		default:
			m.AddBlock(Block{Kind: "notice", Text: msg.label})
		}
		m.Refresh()
		return m, nil

	case toastTickMsg:
		m.Refresh()
		if len(m.toasts) > 0 {
			scheduleToastTick() // countdown keeps ticking; expiry prunes
		}
		return m, nil

	case clearCopyHintMsg:
		// A newer copy bumped the generation, so this timer is stale and
		// the newer hint still owns the footer.
		if msg.gen == m.copyGen {
			m.copyHint = ""
			m.applyPopupH()
			m.Refresh()
		}
		return m, nil

	case quitDisarmMsg:
		if msg.gen == m.quitGen {
			m.quitArm = time.Time{}
			m.syncSideH()
			m.Refresh()
		}
		return m, nil
	case escDisarmMsg:
		if msg.gen == m.escGen {
			m.escArm = time.Time{}
			if m.turnBusy() {
				m.Status = "pi is running…"
				m.Refresh()
			}
		}
		return m, nil
	case petTickMsg:
		// One timer drives the pet animation, the task spinner and the
		// elapsed counter. It keeps running while the pet is busy/flashing,
		// a task is active, or the pet section is simply on screen — a
		// visible block blinks, sways and rotates even with pi idle. Hiding
		// the section drops the last reason and the loop stops. In the
		// classic look the tick only animates the faces — the animals do
		// not wander, so rotation is skipped (the anchor stays put).
		if m.petLooping() {
			m.pet.tick++
			setBlink(m.pet.tick%2 == 0)
			// Lazily seed the rotation clock: a hand-built Model (tests) has
			// a zero at, and time.Since on it is a huge bogus duration.
			if m.pet.shown == "" {
				m.pet.shown = pet.Resolve(m.PetName).Name
				m.pet.at = time.Now()
			}
			if !m.petClassic() && time.Since(m.pet.at) >= petRotateEvery {
				m.pet.shown = pet.Rotate(m.pet.shown, 1)
				m.pet.at = time.Now()
			}
			m.Refresh()
			// Re-arm at the cadence the current state needs: fast for the
			// elapsed counter, slow for a merely animated pet.
			return m, petTickCmd(m.petInterval())
		}
		m.pet.ticking = false
		return m, nil

	case shimmerTickMsg:
		if !m.ready || !m.shimmering() {
			m.shimmerTicking = false
			return m, nil
		}
		advanceShimmer()
		m.Refresh()
		return m, shimmerTickCmd()

	case petFlashMsg:
		// Stale timers (an older flash generation) must not cut a new status.
		if msg.gen == m.pet.gen && (m.pet.status == petSuccess || m.pet.status == petError) {
			m.pet.status = petIdle
			m.Refresh()
		}
		return m, nil

	case streamFlushMsg:
		// Trailing paint for a coalesced streaming burst.
		m.flushStreaming()
		return m, nil

	case SessionResetMsg:
		if msg.Err != nil {
			// pi refused the switch (an extension vetoed it through
			// session_before_switch, or the RPC failed). The session did
			// NOT change, so the transcript must stay: clearing it here is
			// how a veto used to look like a successful new session with
			// an empty chat.
			m.AddBlock(Block{Kind: "notice", Text: msg.Err.Error(), Err: true})
			m.Status = "ready"
			m.Refresh()
			return m, nil
		}
		m.blocks = nil
		m.jumpBlock = -1 // a jump mark belongs to the transcript it was set in
		m.unsend = nil   // its block index belongs to that transcript too
		m.tools = make(map[string]int)
		m.progressByKey = make(map[string]int)
		m.curAsst, m.curThink = -1, -1
		m.asstDelta, m.thinkDelta = false, false
		m.thinking = false
		m.escArm = time.Time{} // new session drops a stale cancel arm
		m.pet = petState{}
		m.Status = "ready"
		m.planOn = false // new session: plan latch is live-only
		m.Todos = nil
		m.task = taskRuntime{}
		// Drop the old session identity: its task store must not leak into
		// the new session via refreshPiTasks (re-adopted from get_state below).
		m.sessionFile = ""
		m.clearTeamWidgetState()
		m.imgAtts = nil // pending chips belong to the old session
		m.trayFocus = false
		m.histIdx = -1 // keep sent history across /new, back to live input
		m.applyPopupH()
		m.sessStart = time.Now()
		m.turnStart, m.promptStart = time.Time{}, time.Time{}
		m.pendSpeed = false
		m.lastDur, m.lastSpeed = 0, 0
		m.RefreshFollow()
		// No model restore: pi's NewSession resets to its own default and
		// the label is re-read from get_state below, exactly like pi.
		// (The saved pick is only applied at process start, not here.)
		return m, m.queryStats()

	case ModelCycleMsg:
		if msg.Err != nil {
			m.Status = "ready"
			m.AddBlock(Block{Kind: "notice", Text: "model switch failed: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		} else {
			m.ModelLbl = msg.Label
			if msg.Provider != "" {
				m.ModelProv = msg.Provider
			}
			id := msg.ID
			if id == "" {
				id = msg.Label
			}
			m.pushRecent(msg.Provider, id, msg.Label)
			// ModelCycleMsg only ever comes from an explicit user pick
			// (/model, /recent), never from a get_state readback — so this
			// is the "user chose a model" signal worth persisting for the
			// next process start. The connected/state-refresh paths must
			// NOT write here: they echo pi's own default.
			m.SetCurrentModel(msg.Provider, id)
			m.Status = "ready"
			m.AddBlock(Block{Kind: "notice", Text: "model switched → " + msg.Label})
			m.Refresh()
			// fetchStateOnce re-reads get_state because setModel also
			// adjusts the thinking level for the new model (pi parity):
			// the footer and /thinking picker must not keep the old one.
			// The list itself is refreshed here too: fetchStateOnce only
			// refetches on a model/level *change*, and SetModelByID already
			// moved both.
			return m, tea.Batch(m.fetchStateOnce(), m.FetchLevels())
		}

	case ThinkLevelsMsg:
		// Sidebar level list. A failure is silent on purpose: the list is
		// decoration next to the model row, and the /thinking picker still
		// surfaces the same RPC error when the user asks for it.
		if msg.Err == nil {
			m.thinkLevels = msg.Levels // empty is a real answer: model has none
			m.Refresh()
		}
		return m, nil

	case ModelProbeMsg:
		// Ctrl+T from the model picker: probe finished; stored so the
		// picker's details column shows the last result under the specs.
		pr := ModelProbe{Dur: msg.Dur}
		if msg.Err != nil {
			pr.Err = msg.Err.Error()
			m.NotifyErr("model test failed: " + msg.Label + ": " + msg.Err.Error())
		} else {
			pr.Ok = true
			m.Notify("model test ok: " + msg.Label)
		}
		if m.Probes == nil {
			m.Probes = map[string]ModelProbe{}
		}
		m.Probes[msg.Key] = pr
		m.Refresh()
		return m, nil

	case PickerMsg:
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "failed to load list: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		title := "Select model"
		if msg.Kind == "thinking" {
			title = "Thinking level"
		}
		if msg.Kind == "pet" {
			title = "Select pet"
		}
		if msg.Kind == "sessions" {
			title = "Resume session (current)"
			if msg.Scope == "all" {
				title = "Resume session (all)"
			}
		}
		if msg.Kind == "fork" {
			title = "Fork from a previous message"
		}
		if msg.Replace && len(m.Dialogs) > 0 && m.Dialogs[0].Kind == msg.Kind {
			// Tab scope swap: keep the typed filter, reload rows in place.
			d := m.Dialogs[0]
			d.Title = title
			d.Scope = msg.Scope
			d.Options, d.Descs, d.Paths, d.Payload = msg.Options, msg.Descs, msg.Paths, msg.Payload
			d.Reindex()
			for i, ri := range d.FIdx {
				if ri < len(d.Paths) && d.Paths[ri] == msg.Current {
					d.Cursor = i
					break
				}
			}
			m.Status = "ready"
			m.Refresh()
			return m, nil
		}
		d := &Dialog{Kind: msg.Kind, Title: title, Options: msg.Options, Descs: msg.Descs, Providers: msg.Providers, Models: msg.Models, Paths: msg.Paths, Payload: msg.Payload, Filter: msg.Filter, Scope: msg.Scope, Current: msg.Current}
		if msg.Kind == "model" {
			// two-pane picker: left = providers, right = their models
			d.Provs = buildProvs(msg.Providers)
			d.ProvConn = provConn(m.KeyPath, msg.Providers)
			sortProvsConn(d.Provs, d.ProvConn)
			d.FavSet = m.favSet
			d.ProvCursor, d.ProvFocus = 0, true
			for i, o := range d.Options {
				if o == msg.Current {
					if p := normProv(providerAt(msg.Providers, i)); p != "" {
						for pi, pv := range d.Provs {
							if pv == p {
								d.ProvCursor = pi
								break
							}
						}
					}
					break
				}
			}
			d.Reindex()
			for i, ri := range d.FIdx {
				if d.Options[ri] == msg.Current {
					d.Cursor = i
					break
				}
			}
			m.Dialogs = append(m.Dialogs, d)
			m.Refresh()
			return m, nil
		}
		// preselect the current value
		for i, o := range d.Options {
			if o == msg.Current {
				d.Cursor = i
				break
			}
		}
		d.Reindex()
		// keep cursor after reindex (sessions match by file path)
		for i, ri := range d.FIdx {
			if d.Options[ri] == msg.Current || (ri < len(d.Paths) && d.Paths[ri] == msg.Current) {
				d.Cursor = i
				break
			}
		}
		m.Dialogs = append(m.Dialogs, d)
		m.Refresh()
		return m, nil

	case SettingsMsg:
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "settings error: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		opts, descs := msg.Opts, msg.Descs
		if len(m.Dialogs) > 0 && m.Dialogs[0].Kind == "settings" {
			d := m.Dialogs[0]
			cur := ""
			if d.ProvCursor >= 0 && d.ProvCursor < len(d.Provs) {
				cur = d.Provs[d.ProvCursor]
			}
			d.Options, d.Descs, d.Settings = opts, descs, msg.St
			if len(msg.Cats) > 0 {
				d.Providers = msg.Cats
				d.Provs = uniqueGroups(msg.Cats)
				d.ProvCursor = 0
				for i, g := range d.Provs {
					if g == cur {
						d.ProvCursor = i
						break
					}
				}
			}
			d.Reindex()
		} else {
			d := &Dialog{Kind: "settings", Title: "Agent settings",
				Message: "type to filter · Enter changes value · file rows reconnect pi",
				Options: opts, Descs: descs, Providers: msg.Cats, Settings: msg.St, Filter: msg.Filter}
			d.Provs = uniqueGroups(msg.Cats)
			d.ProvCursor, d.ProvFocus = 0, true
			if strings.TrimSpace(msg.Filter) != "" {
				// seeded filter (/settings network): search globally for
				// the first match, jump to its group, land on the matches.
				d.ProvFocus = true
				d.Reindex()
				if len(d.FIdx) > 0 {
					if g := providerAt(msg.Cats, d.FIdx[0]); g != "" {
						for i, gg := range d.Provs {
							if gg == g {
								d.ProvCursor = i
								break
							}
						}
					}
				}
				d.ProvFocus = false
				d.Cursor = 0
				d.Reindex()
			} else {
				d.Reindex()
			}
			m.Dialogs = append(m.Dialogs, d)
		}
		m.Refresh()
		return m, nil

	case TreeMsg:
		return m.openTreeMsg(msg)

	case treeNavMsg:
		return m.handleTreeNav(msg)

	case treeLabelMsg:
		if msg.err != nil {
			m.treeStatus(msg.err.Error(), true)
		}
		return m, nil

	case McpMsg:
		m.openMcpListMsg(msg)
		return m, nil

	case McpActionMsg:
		// A sign-in/out changes what the server reports (needs-auth or
		// not), so the list is re-read: `pi mcp list` is also what
		// connects, so this doubles as the reconnect.
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "mcp " + msg.Action + " failed: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		notice := msg.Done()
		if msg.Notice != "" {
			notice += " — " + msg.Notice
		}
		m.AddBlock(Block{Kind: "notice", Text: notice})
		m.PopMcpMenu()
		return m, m.RunBuiltin(BuiltinMcpList, "")

	case McpConfigMsg:
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "mcp: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		if msg.Notice != "" {
			m.AddBlock(Block{Kind: "notice", Text: msg.Notice})
		}
		m.PopMcpMenu()
		return m, m.RunBuiltin(BuiltinMcpList, "")

	case TrajectoryMsg:
		if msg.Live {
			m.applyTrajLive(msg)
			return m, m.trajLiveDone()
		}
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "trajectory error: " + msg.Err.Error(), Err: true})
		} else if len(msg.Options) == 0 {
			m.AddBlock(Block{Kind: "notice", Text: "no trajectory entries yet"})
		} else {
			scope := msg.Scope
			if scope == "" {
				scope = "all"
			}
			d := &Dialog{Kind: "trajectory", Title: "Trajectory (" + scope + ")",
				Message: "harness-style run trace · ↑↓ move · Enter views the full step · type filters",
				Options: msg.Options, Descs: msg.Descs, Payload: msg.Payload, Scope: scope, Filter: msg.Filter,
				TrajIDs: msg.IDs}
			d.Reindex()
			trajFocusNewest(d, msg.Newest) // open on the newest step
			m.Dialogs = append(m.Dialogs, d)
		}
		m.Refresh()
		return m, nil

	case SessionMsg:
		m.Status = "ready"
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "session error: " + msg.Err.Error(), Err: true})
		} else {
			m.sessBreak = msg.Break
			m.AddBlock(Block{Kind: "session", Text: msg.Text})
		}
		m.Refresh()
		return m, nil

	case QuotaMsg:
		// A snapshot fetched BEFORE the one on screen is stale: a slow
		// agent_settled fetch can land after the user's explicit Enter
		// refresh, and letting it win would put the older numbers back on
		// screen. The guard is skipped for an empty snapshot (At zero = no
		// rows were fetched), which must still be able to clear the panel
		// after the last key is deleted.
		if !msg.At.IsZero() && msg.At.Before(m.quotaAt) {
			return m, nil
		}
		// The fetch ran off the event loop; the snapshot feeds the sidebar
		// panel AND an open /quota dialog, which is rebuilt in place so a
		// refetch lands in the rows the user is looking at. quotaAt is the
		// snapshot's own clock, not time.Now(): a cache-served snapshot must
		// print its real age instead of "just now".
		m.quota = msg.Quotas
		m.quotaAt = msg.At
		if msg.Err != nil {
			m.NotifyErr("quota: " + msg.Err.Error())
		}
		m.RefreshQuotaDialog()
		m.Refresh()
		return m, nil

	case SettingsRefreshMsg:
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: msg.Err.Error(), Err: true})
		} else {
			if msg.Level != "" {
				m.thinkLvl = msg.Level
			}
			if msg.Notice != "" {
				m.AddBlock(Block{Kind: "notice", Text: msg.Notice})
			}
			if msg.CostNotice != "" {
				m.AddBlock(Block{Kind: "costnotice", Text: msg.CostNotice})
			}
		}
		m.Status = "ready"
		m.Refresh()
		return m, nil

	case LoginKeyMsg:
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "failed to save key: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		m.AddBlock(Block{Kind: "notice", Text: "saved key " + msg.Provider + " → pi — reconnecting…"})
		// Stay on /login: refresh the picker in place, reconnect behind it.
		if len(m.Dialogs) > 0 && m.Dialogs[0].Kind == "login" {
			d := m.Dialogs[0]
			m.RefreshLoginKeys(d)
			// cursor follows the new active key
			if nk := loginKeysLen(d); nk > 0 {
				d.KeyCursor = d.KeyActive
				if d.KeyCursor < 0 || d.KeyCursor >= nk {
					d.KeyCursor = nk - 1
				}
			}
			d.ProvFocus = false
			m.Refresh()
			return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())
		}
		return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())

	case RenameKeyMsg:
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "rename failed: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		if len(m.Dialogs) > 0 && m.Dialogs[0].Kind == "login" {
			m.RefreshLoginKeys(m.Dialogs[0])
			m.Refresh()
		} else {
			m.Refresh()
		}
		return m, nil

	case LoginSwitchMsg:
		m.RefreshLoginKeys(msg.D)
		if msg.Acct != "" {
			m.AddBlock(Block{Kind: "notice", Text: "switched " + msg.Prov + " to OAuth account " + msg.Acct + " → pi — reconnecting…"})
		} else {
			m.AddBlock(Block{Kind: "notice", Text: "switched " + msg.Prov + " to key " + msg.Masked + " → pi — reconnecting…"})
		}
		m.Refresh()
		return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())

	case LoginDeleteMsg:
		m.RefreshLoginKeys(msg.D)
		if msg.D.KeyCursor >= len(msg.D.Options) {
			msg.D.KeyCursor = 0
		}
		if !msg.Active {
			m.Refresh()
			return m, nil
		}
		if len(msg.Left) == 0 {
			m.AddBlock(Block{Kind: "notice", Text: "deleted key " + msg.Prov + " " + msg.Masked + " (last key) → pi — reconnecting…"})
		} else {
			m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("deleted key %s %s — switched to %s (%d left) → pi, reconnecting…",
				msg.Prov, msg.Masked, pirpc.MaskKey(msg.Left[0]), len(msg.Left))})
		}
		m.Refresh()
		return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())

	case LoginRenameOpenMsg:
		// Push the rename prompt on top of /login (login stays at [1] so
		// Enter/Esc returns to it, never to the main screen).
		pre := ""
		if msg.OAuth {
			pre = msg.Name
		} else if msg.Idx < len(msg.Items) {
			pre = msg.Items[msg.Idx].Name
		}
		r := &Dialog{Kind: "rename", Title: "Rename key — " + msg.Provider, RenameOAuth: msg.OAuth,
			Message:       "Name is display-only (pitago keystore). Empty clears it. Enter saves, Esc back to /login.",
			Filter:        pre,
			LoginProvider: msg.Provider, LoginEnv: msg.Env,
			RenameIdx: msg.Idx}
		m.Dialogs = append([]*Dialog{r}, m.Dialogs...)
		m.Refresh()
		return m, nil

	case LogoutListMsg:
		if len(msg.Opts) == 0 {
			m.AddBlock(Block{Kind: "notice", Text: "nothing to remove — no keys or pi logins"})
			m.Refresh()
			return m, nil
		}
		d := &Dialog{Kind: "logout", Title: "Remove login",
			Message: "Pick a provider: deletes its ACTIVE key, or disconnects OAuth (pi too).",
			Options: msg.Opts, Descs: msg.Descs}
		if msg.Arg != "" {
			d.Filter = msg.Arg
		}
		d.Reindex()
		m.Dialogs = append(m.Dialogs, d)
		m.Refresh()
		return m, nil

	case LogoutDoneMsg:
		switch msg.Kind {
		case "no-keys":
			m.AddBlock(Block{Kind: "notice", Text: "no saved keys for " + msg.Provider})
			m.Refresh()
			return m, nil
		case "failed":
			m.AddBlock(Block{Kind: "notice", Text: "failed to delete key: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		if len(msg.Left) == 0 {
			m.AddBlock(Block{Kind: "notice", Text: "deleted key " + msg.Provider + " " + msg.Masked + " (last key) → pi — reconnecting…"})
		} else {
			m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("deleted active key %s %s — switched to %s (%d left) → pi, reconnecting…",
				msg.Provider, msg.Masked, pirpc.MaskKey(msg.Left[0]), len(msg.Left))})
		}
		m.Refresh()
		return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())

	case LoginSyncedMsg:
		// The picker build needs the real Model and the union-import that
		// just landed, so it re-enters src/builtin's hidden continuation
		// instead of running as another blocking step.
		return m, m.RunBuiltin(BuiltinLoginDialog, msg.Arg)

	case LoginReloadMsg:
		// In-place "reload models" on an open /login: refresh the picker
		// first, then re-count models (same order as before). D is nil when
		// the OAuth guide was closed over no /login dialog.
		if msg.D != nil {
			m.RefreshLoginKeys(msg.D)
		}
		m.Status = "reloading models…"
		m.Refresh()
		return m, func() tea.Msg {
			models, err := m.Pi.GetModels()
			if err != nil {
				return SettingsRefreshMsg{Err: err}
			}
			return SettingsRefreshMsg{Notice: fmt.Sprintf("pi sees %d models", len(models))}
		}

	case OAuthGoneMsg:
		if msg.Err != nil {
			m.AddBlock(Block{Kind: "notice", Text: "failed to disconnect " + msg.Prov + ": " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		if msg.D != nil {
			m.RefreshLoginKeys(msg.D)
			msg.D.KeyCursor = loginKeysLen(msg.D) // land on the guide row
		}
		m.AddBlock(Block{Kind: "notice", Text: "disconnected OAuth " + msg.Prov + " (pi + pitago) — reconnecting…"})
		m.Refresh()
		return m, tea.Batch(m.RespawnPi(), m.quotaKeyChanged())

	case SettingWrittenMsg:
		if msg.Err != nil {
			m.Status = "ready"
			m.AddBlock(Block{Kind: "notice", Text: "settings write failed: " + msg.Err.Error(), Err: true})
			m.Refresh()
			return m, nil
		}
		// The write already landed, so respawning here makes pi pick the
		// new value up — the same write-then-respawn order as before.
		if msg.Path == "terminal.showImages" || msg.Path == "terminal.imageWidthCells" {
			m.ApplyImageSettings() // this TUI owns rendering; invalidate it immediately
		}
		msg.D.Options, msg.D.Descs, msg.D.Providers, msg.D.Settings = msg.Opts, msg.Descs, msg.Cats, msg.St
		msg.D.Reindex()
		m.Status = "reconnecting pi…"
		m.Refresh()
		return m, m.RespawnPi()

	case UpdateCheckMsg:
		m.handleUpdateCheck(msg)
		return m, nil

	case UpdateDoneMsg:
		m.handleUpdateDone(msg)
		return m, nil

	case respawnMsg:
		m.respawning = false
		if msg.err != nil {
			m.Status = "ready"
			m.AddBlock(Block{Kind: "notice", Text: "pi reconnect failed: " + msg.err.Error() + " — restart the TUI", Err: true})
			m.Refresh()
			return m, nil
		}
		m.Pi = msg.client
		m.agentShells = nil
		m.bashRunning, m.bashCommand = false, ""
		if m.liveBridge != nil {
			m.liveBridge.SetOwnPID(msg.client.PID())
		}
		msg.client.SetOnEvent(func(e pirpc.Event) { Post(piEventMsg{e}) })
		m.Status = "reloading…"
		m.Refresh()
		return m, m.fetchAll()

	case CmdsRefreshMsg:
		if msg.Err == nil {
			merged := mergeCommands(m.builtins, msg.Cmds)
			if cmdSig(merged) != cmdSig(m.Cmds) {
				if msg.Announce {
					old := make(map[string]bool, len(m.Cmds))
					for _, c := range m.Cmds {
						old[c.Source+"/"+c.Name] = true
					}
					var added []string
					for _, c := range merged {
						if !old[c.Source+"/"+c.Name] {
							added = append(added, "/"+c.Name)
						}
					}
					if len(added) == 0 {
						m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("no new commands (total %d)", len(merged))})
					} else {
						m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("new commands: %s (total %d)", strings.Join(added, ", "), len(merged))})
					}
				}
				m.Cmds = merged
				m.refreshCmds()
				m.refreshAt()
				m.Status = "ready"
				m.Refresh()
			} else if msg.Announce {
				m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("no new commands (total %d)", len(m.Cmds))})
				m.Status = "ready"
				m.Refresh()
			}
		} else if msg.Announce {
			m.AddBlock(Block{Kind: "notice", Text: "failed to load commands: " + msg.Err.Error(), Err: true})
			m.Status = "ready"
			m.Refresh()
		}
		return m, m.pollCmds()

	case MarketSearchMsg:
		// Debounced keystroke: fire at most one remote search, and only
		// while the hub still shows the query the user typed.
		return m, m.marketSearchCmd(msg.Query)

	case MarketMsg:
		q := marketQuery(msg.Query)
		// a superseded result must not unlatch the fetch the user is
		// actually waiting on
		if q == marketInflightQuery {
			marketInflight = false
		}
		visible := q == m.MarketQuery() // hub shows this page? (browse "" counts)
		switch {
		case msg.Err != nil:
			// only the page on screen reports; a search the user typed
			// past failed quietly and must not litter the chat
			if visible {
				m.MarketErr = Short(msg.Err.Error(), 80)
				m.AddBlock(Block{Kind: "notice", Text: "marketplace failed: " + m.MarketErr, Err: true})
				m.refreshHubSection(PsecMarket)
				m.Refresh()
			}
		default:
			// warm the cache first: a result for a query the user has
			// already typed past is still worth keeping
			entries, _, _ := marketCached(q)
			if msg.Append {
				marketStore(q, append(append([]MarketEntry{}, entries...), msg.Entries...), msg.More)
			} else {
				marketStore(q, msg.Entries, msg.More)
			}
			if !msg.Append {
				// a fresh page has to be re-ordered by stars
				delete(marketSorted, q)
			}
			if visible {
				m.MarketErr = "" // only the page on screen owns the error state
				if msg.Append {
					m.Market = append(m.Market, msg.Entries...)
				} else {
					m.Market = msg.Entries
				}
				marketMore = msg.More
				m.Status = "ready"
				m.refreshHubSection(PsecMarket)
				m.Refresh()
			}
		}
		// only the page on screen orders itself; a typed search keeps
		// npm's relevance ranking. The sort runs FIRST: it must claim
		// the head of the page before the window hydration latches
		// those same repos busy.
		cmd := m.hydrateMarketStarsCmd(m.hubDialog())
		if visible {
			cmd = tea.Batch(m.marketSortCmd(q), cmd)
		}
		return m, cmd

	case MarketSortMsg:
		// Star counts that reorder the browse page. Same bookkeeping as
		// the plain hydration batch: hits resolve, misses go bad.
		q := marketQuery(msg.Query)
		for repo, n := range msg.Stars {
			marketStars[repo] = n
			delete(marketStarsBad, repo)
			delete(marketStarsBusy, repo)
		}
		for _, repo := range msg.Asked {
			if _, ok := msg.Stars[repo]; !ok {
				marketStarsBad[repo] = true // no stars upstream: never retry
			}
			delete(marketStarsBusy, repo)
		}
		for i, e := range m.Market {
			if e.Repo == "" || e.StarsKnown {
				continue
			}
			if n, ok := marketStars[e.Repo]; ok {
				m.Market[i].Stars, m.Market[i].StarsKnown = n, true
			}
		}
		if q != m.MarketQuery() {
			return m, nil // the user typed on: the cache is warm, list untouched
		}
		marketSorted[q] = true
		m.Status = "ready"
		// reorder + repaint in one step: even when the order holds, the
		// rows just gained their star chips
		m.sortMarketVisible()
		return m, nil

	case MarketStarsMsg:
		// A miss is judged against this batch's own request list: a repo
		// another in-flight batch asked for is none of our business.
		patched := false
		for repo, n := range msg.Stars {
			marketStars[repo] = n
			delete(marketStarsBad, repo)
			delete(marketStarsBusy, repo)
		}
		for _, repo := range msg.Asked {
			if _, ok := msg.Stars[repo]; !ok {
				marketStarsBad[repo] = true // no stars upstream: never retry
			}
			delete(marketStarsBusy, repo)
		}
		for i, e := range m.Market {
			if e.Repo == "" || e.StarsKnown {
				continue
			}
			if n, ok := marketStars[e.Repo]; ok {
				m.Market[i].Stars, m.Market[i].StarsKnown = n, true
				patched = true
			}
		}
		if patched {
			m.refreshHubSection(PsecMarket)
			m.Refresh()
		}
		return m, nil

	case PluginTickMsg:
		// Spinner frame for the running plugin op, plus the self-clearing
		// hub note. Both live in the ROWS and the section header, so each
		// frame has to rebuild them: a bare Refresh() would freeze the
		// glyph and the elapsed counter. The chain stops once nothing is
		// running and no note is showing.
		switch {
		case m.plugBusyAction != "":
			m.plugBusyFrame++
			m.reloadHubRows("")
			m.Refresh()
			return m, pluginTickCmd()
		case m.plugNote != "" && !time.Now().After(m.plugNoteHide):
			return m, pluginTickCmd() // still inside the note's window
		case m.plugNote != "":
			m.clearPlugNote()
		}
		return m, nil

	case PluginChangeMsg:
		pluginCacheAt = time.Time{} // force getPlugins to refetch
		// the op is over: stop the spinner on both paths, success or fail
		m.plugBusyAction, m.plugBusySpec, m.plugBusyAt, m.plugBusyFrame = "", "", time.Time{}, 0
		m.Plugins = getPlugins()
		if msg.Err != nil {
			detail := msg.Out
			if detail == "" {
				detail = msg.Err.Error()
			}
			m.AddBlock(Block{Kind: "notice",
				Text: fmt.Sprintf("%s %s failed: %s", msg.Action, msg.Spec, detail), Err: true})
			m.Status = "ready"
			// the hub is modal: the chat notice above is invisible until
			// it closes, so the result also lands inside the dialog
			m.setPlugNote("✗ "+msg.Action+" "+msg.Spec+" failed: "+shortOut([]byte(detail)), plugNoteResultWindow)
			m.reloadHubRows("")
			m.Refresh()
			return m, pluginTickCmd()
		}
		verb := "installed"
		if msg.Action == "remove" {
			verb = "removed"
		}
		m.AddBlock(Block{Kind: "notice", Text: fmt.Sprintf("%s %s — reconnecting pi to load it…", verb, msg.Spec)})
		m.Status = "ready" // the success path used to rely on RespawnPi
		m.setPlugNote("✓ "+verb+" "+msg.Spec, plugNoteResultWindow)
		m.reloadHubRows("")
		m.Refresh()
		return m, tea.Batch(m.RespawnPi(), pluginTickCmd())

	case tea.MouseMsg:
		// Sidebar divider drag (ttt-style resize): press on the sidebar's
		// left border, drag, release. Checked first so the press never
		// starts a chat selection or a sidebar click.
		if m2, handled := m.updateSideDrag(msg); handled {
			return m2, nil
		}
		// Header / status-line buttons (tview runtime): click the header for
		// session info, the input's status line for the model picker.
		if cmd, ok := m.barClick(msg); ok {
			return m, cmd
		}
		// Hover highlight: the filter forwards motion only when the
		// clickable row under the pointer changed.
		if msg.Action == tea.MouseActionMotion && !m.sel.Active {
			m.setHover(msg)
			return m, nil
		}
		// Jump-to-latest chip: a click on the floating chip pulls the
		// transcript back to the newest message. Checked before the selector
		// because the chip floats over a transcript row — a press there would
		// otherwise start a drag selection instead of hitting the button.
		if m.jumpLatestAt(msg) {
			m.JumpToLatest()
			return m, nil
		}
		if m.Mouse && m.ready && !m.followRemote && !m.sel.Active &&
			msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft &&
			msg.X >= 2 && msg.X < min(m.winW, m.mainW())-2 {
			top, _ := m.inputRows()
			if row := msg.Y - top - 1; row >= 0 && row < m.ta.Height() {
				cmd := m.ta.SetCursorAt(msg.X-2, row)
				return m, cmd
			}
		}
		if msg.Action == tea.MouseActionRelease && !m.sel.Active && (msg.Button == tea.MouseButtonLeft || msg.Button == tea.MouseButtonNone) {
			if row, ok := m.shellWidgetAt(msg.X, msg.Y); ok {
				m.Dialogs = append(m.Dialogs, &Dialog{Kind: shellDetailKind, shellDetail: &row})
				return m, nil
			}
		}
		// App-owned chat drag selection (left press/motion/release).
		// Sidebar clicks/wheel/dialogs fall through untouched.
		if m2, cmd, handled := m.updateSelection(msg); handled {
			return m2, cmd
		}
		// Right-click on an assistant chat block → semantic copy menu.
		// Chat-only: sidebars keep their own click handlers below. The
		// bound is the painted chat frame, not m.vp — rows below it are the
		// task widget or a plugin panel, not transcript blocks.
		// ttt-style context menu at the pointer when the runtime can draw
		// one; otherwise the full-screen block-actions dialog below.
		if m.Mouse && msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonRight {
			if cmd, ok := m.rightClickMenu(msg); ok {
				return m, cmd
			}
		}
		if m.Mouse && msg.Action == tea.MouseActionPress &&
			msg.Button == tea.MouseButtonRight && !m.overSide(msg.X) &&
			msg.Y >= 1 && msg.Y <= m.chatViewport().Height {
			if idx := m.chatRowToBlock(msg.Y); idx >= 0 && m.blocks[idx].Kind == "assistant" {
				if m.OpenBlockActions(idx) {
					return m, nil
				}
			}
		}
		// Click (release) on the sidebar: PLUGINS header collapses/expands,
		// a recent model switches to it. Terminals report release with
		// Button None (SGR `m` / X10 code 3 carry no button), so match any
		// Release — requiring Left never fires on a real terminal.
		if msg.Action == tea.MouseActionRelease {
			if m.pluginToggleAt(msg.X, msg.Y) {
				m.TogglePlugins()
				return m, nil
			}
			// MCP Servers / Todos / WORKSPACE headers fold like PLUGINS.
			if key := m.sideFoldAt(msg.X, msg.Y); key != "" {
				m.ToggleSideFold(key)
				return m, nil
			}
			if row, ok := m.shellRowAt(msg.X, msg.Y); ok {
				m.Dialogs = append(m.Dialogs, &Dialog{Kind: shellDetailKind, shellDetail: &row})
				return m, nil
			}
			// SUBAGENTS truncation line → herd overlay (RECENT MODELS
			// style: click the affordance, not a command name).
			if m.subagentsMoreAt(msg.X, msg.Y) {
				m.OpenSubagentHerd()
				return m, nil
			}
			// SUBAGENTS row click → that row's detail, open directly.
			if id := m.subagentRowAt(msg.X, msg.Y); id != "" {
				row, ok := subagentRowByID(m, id)
				if !ok {
					return m, nil
				}
				m.OpenSubagentHerd()
				if len(m.Dialogs) > 0 {
					// Show the row's own scope, so backing out lands on a
					// list that actually contains it.
					if row.Status == SubagentDone || row.Status == SubagentStalled || row.Status == SubagentError {
						m.Dialogs[0].Scope = subagentsScopeFinished
						rebuildSubagentsOptions(m, m.Dialogs[0])
					}
					openSubagentsDetail(m, m.Dialogs[0], row)
					m.applyPopupH()
					m.Refresh()
				}
				return m, nil
			}
			if lvl, ok := m.thinkLevelAt(msg.X, msg.Y); ok {
				if lvl == m.thinkLvl || m.Pi == nil {
					return m, nil // already current
				}
				return m, m.SetThinking(lvl)
			}
			if idx, ok := m.recentAt(msg.X, msg.Y); ok {
				r := m.recentModels[idx]
				if r.ID == m.ModelLbl || r.DispLabel() == m.ModelLbl {
					return m, nil // already current
				}
				return m, m.SwitchToRecent(idx)
			}
		}
		// else: fall through so viewport/textarea get wheel-scroll etc.

	case tea.KeyMsg:
		// Alt+M: toggle mouse capture (mnemonic; Ctrl+M == Enter in terminals).
		if msg.Alt && msg.Type == tea.KeyRunes && len(msg.Runes) == 1 &&
			(msg.Runes[0] == 'm' || msg.Runes[0] == 'M') {
			return m, m.ToggleMouse("")
		}
		// Alt+1..5: jump straight to a recent model (best-effort per terminal).
		if msg.Alt && len(msg.Runes) == 1 {
			if n := int(msg.Runes[0] - '1'); n >= 0 && n < len(m.recentModels) && n < maxRecent {
				return m, m.SwitchToRecent(n)
			}
		}
		// Hub-assigned Alt shortcuts: stage the /command for review
		// (Enter sends, like palette Enter). Stale entries (uninstalled
		// since) toast instead of firing into "unknown command".
		if label, ok := shortcutLabelOf(msg); ok && !shortcutReserved(label) {
			if cmd, ok := m.findCmdShortcut(label); ok {
				if m.hasCmd(cmd) {
					m.FillCommand(cmd)
				} else {
					m.AddBlock(Block{Kind: "notice", Text: "/" + cmd + " not installed — shortcut kept"})
					m.Refresh()
				}
				return m, nil
			}
		}
		// Shell mode owns the input box: pi's own bindings must not fire
		// under a half-typed command (see piKeyTakenByShell). Sits above
		// the Alt+digit / hub-Alt blocks, which they also cover, and
		// below Alt+M — selecting the shell output needs the mouse on.
		if m.shellOn && piKeyTakenByShell(msg) {
			return m, nil
		}
		// Alt+↑↓ PgUp PgDn Home End, or Ctrl+↑↓ PgUp PgDn Home End:
		// scroll sidebar without a mouse. Wheel needs --mouse; Alt is
		// broken on some terminals (macOS Option), so Ctrl is the
		// reliable default. Plain ↑↓ stays on chat scroll.
		if m.showSide() {
			if msg.Alt {
				switch msg.Type {
				case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
					km := msg
					km.Alt = false // viewport KeyMap matches "up", not "alt+up"
					var c tea.Cmd
					m.sideVp, c = vpUpdate(m.sideVp, km)
					return m, c
				}
			}
			if plain, ok := sideScrollKey(msg.Type); ok {
				km := msg
				km.Type = plain // viewport KeyMap matches plain keys
				var c tea.Cmd
				m.sideVp, c = vpUpdate(m.sideVp, km)
				return m, c
			}
		}
		if m.atOpen && m.handleAtKey(msg) {
			if msg.Type == tea.KeyEsc {
				m.escArm = time.Time{} // Esc closed a popup: reset cancel arm
			}
			return m, nil
		}
		if m.cmdOpen && m.handleCmdKey(msg) {
			if msg.Type == tea.KeyEsc {
				m.escArm = time.Time{} // Esc closed a popup: reset cancel arm
			}
			return m, nil
		}
		// trayFocus: nav keys stay in the tray, everything else exits it
		// and processes normally (typing lands in the input, Enter sends).
		if m.trayFocus {
			if cmd, done := m.handleTrayKey(msg); done {
				if msg.Type == tea.KeyEsc {
					m.escArm = time.Time{} // Esc left the tray: reset cancel arm
				}
				return m, cmd
			}
			m.exitTray()
		}
		switch msg.Type {
		case tea.KeyCtrlC:
			// A shell-mode line in flight: ^C interrupts that command,
			// like in a terminal. The shell itself (cwd, variables) and
			// any typed-ahead line in the editor are kept.
			if m.shellOn && m.shellRunning && shellCanInterrupt {
				m.interruptShell()
				return m, nil
			}
			// pi parity (app.clear): the first ^C clears a non-empty
			// editor, and only an *empty* one arms the double-press quit.
			// One stray ^C on a half-typed prompt can therefore never cost
			// the text or quit the app.
			if m.clearInput() {
				return m, nil
			}
			// Double-press to quit within 3s: a stray Ctrl+C only arms
			// (warning pinned to the sidebar corner) and auto-disarms.
			// Esc is the double-press mid-turn cancel key (same window).
			if m.quitArmed() {
				return m, tea.Quit
			}
			m.quitArm = time.Now()
			m.quitGen++
			m.syncSideH()
			m.Refresh()
			return m, quitDisarmCmd(m.quitGen)
		case tea.KeyCtrlE:
			m.ToggleSide()
			return m, nil
		case tea.KeyCtrlY:
			return m, m.YankLast()
		case tea.KeyCtrlV:
			// Owned here (not the textarea): multi-backend read + visible
			// errors instead of the silent built-in paste.
			m.histIdx = -1 // pasting edits live input, leaves history browse
			return m, m.pasteCmd(false)
		case tea.KeyShiftUp:
			// Explicit recall: terminals never emit Shift+↑↓ for wheel
			// (with mouse reporting off wheel arrives as plain ↑↓), so
			// this is wheel-proof in both mouse modes.
			if m.shellOn {
				// The shell's own history, never the messages sent to pi:
				// Enter here runs the line (see shell.go).
				if m.tryShellHistPrev() {
					return m, nil
				}
			} else if m.tryHistPrev() {
				return m, nil
			}
		case tea.KeyShiftDown:
			if m.shellOn {
				if m.tryShellHistNext() {
					return m, nil
				}
			} else if m.tryHistNext() {
				return m, nil
			}
		case tea.KeyUp:
			// Empty single-line input → recall previous sent message.
			// While browsing, ↑ keeps going older (stays at oldest).
			// Mouse-off guard: with reporting off the terminal turns
			// wheel scrolls into plain ↑↓ (indistinguishable from keys),
			// which must scroll the chat, never rewrite the input.
			// Shell mode recalls commands instead (shell.go), with the
			// same mouse-off guard.
			if m.shellOn {
				if m.Mouse && m.tryShellHistPrev() {
					return m, nil
				}
			} else if m.Mouse && m.tryHistPrev() {
				return m, nil
			}
		case tea.KeyDown:
			// While browsing, ↓ goes newer (tray waits — history wins).
			// Empty input + tray → cursor moves into the [Image N] row.
			// Same mouse-off guard as ↑ (plain ↓ may be a wheel scroll).
			if m.shellOn {
				// No tray and no pi history in shell mode: a plain ↓
				// must never fall through to either, or a recalled
				// prompt would land in a shell line.
				if m.Mouse && m.tryShellHistNext() {
					return m, nil
				}
			} else if m.histBrowsing() {
				if m.Mouse && m.tryHistNext() {
					return m, nil
				}
			} else if len(m.imgAtts) > 0 && m.onLastLine() {
				m.enterTray()
				return m, nil
			} else if m.Mouse && m.tryHistNext() {
				return m, nil
			}
		case tea.KeyBackspace:
			// Empty input + tray → pop the last [Image N] chip.
			if m.ta.Value() == "" && len(m.imgAtts) > 0 {
				m.imgAtts = m.imgAtts[:len(m.imgAtts)-1]
				m.applyPopupH()
				m.Refresh()
				return m, nil
			}
		case tea.KeyRunes:
			// "!" alone on an empty editor opens shell mode (see
			// shell.go). Only a lone bang on an empty line: "!ls" is pi's
			// own bash escape (which the model sees), and once shell mode
			// is on "!" is just another character of the command.
			if !msg.Alt && !msg.Paste && !m.shellOn && len(msg.Runes) == 1 &&
				msg.Runes[0] == '!' && m.ta.Value() == "" && len(m.imgAtts) == 0 {
				m.enterShellMode()
				return m, nil
			}
		case tea.KeyTab:
			// Tab toggles plan mode (/plan), opencode-style. Sits below
			// the @/palette popup handlers (which own Tab for completion)
			// and above the textarea tail, so it can neither steal their
			// Tab nor leak a tab character into the prompt.
			return m, m.togglePlanMode()
		case tea.KeyCtrlO:
			return m, m.OpenYank()
		case tea.KeyCtrlG:
			m.expandTools = !m.expandTools
			m.RefreshFollow()
			return m, nil
		case tea.KeyCtrlR:
			return m, m.OpenRecents()
		case tea.KeyCtrlT:
			return m, m.CycleThinking()
		case tea.KeyCtrlN:
			m.Status = "opening new session…"
			m.Refresh()
			return m, func() tea.Msg {
				// NewSessionResult, not NewSession: pi answers
				// new_session with {cancelled} when an extension vetoes the
				// switch through session_before_switch, and the old
				// wrapper dropped that flag — a cancelled Ctrl+N looked
				// like a new session while the conversation stayed put.
				res, err := m.Pi.NewSessionResult("")
				return SessionResetMsg{Err: res.VetoErr("new_session", err)}
			}
		case tea.KeyCtrlP:
			m.Status = "switching model…"
			m.Refresh()
			return m, func() tea.Msg {
				label, err := m.Pi.CycleModel()
				return ModelCycleMsg{Label: label, Err: err}
			}
		case tea.KeyEsc:
			// Shell mode owns Esc while it is on: leave the local shell
			// (killing the process) instead of arming a turn cancel. No
			// turn can be running from a shell line, so nothing else in
			// this switch applies.
			if m.shellOn {
				m.exitShellMode()
				return m, nil
			}
			// History browse wins even mid-turn: first Esc leaves the
			// recalled message, it never aborts the turn.
			if m.histBrowsing() {
				m.clearHistInput()
				m.escArm = time.Time{}
				return m, nil
			}
			// A compaction owns the whole Esc gesture: pi REPLACES the
			// editor's Esc handler with session.abortCompaction() at
			// compaction_start (interactive-mode.js:2883-2887) and restores it
			// at compaction_end, so it outranks bash, auto-retry and the
			// double-press turn cancel below. One press, no arm — pi does not
			// arm here either.
			if m.compacting {
				return m, m.abortCompactionCmd()
			}
			// A /tree branch summary owns Esc the same way: pi swaps the
			// editor's Esc to session.abortBranchSummary() while it runs.
			if m.branchSummarizing {
				return m, m.abortBranchSummaryCmd()
			}
			// A running !cmd is cancelled with one Esc (pi: onEscape →
			// isBashRunning → session.abortBash(),
			// interactive-mode.js:2336-2338). No turn is streaming then,
			// so this never races the double-Esc turn cancel below.
			if m.bashRunning {
				return m, m.abortBashCmd()
			}
			// Same for pi's auto-retry loop: pi swaps Esc to abortRetry()
			// while auto_retry_start is live (interactive-mode.js:2921-2929).
			if m.retrying {
				return m, m.abortRetryCmd()
			}
			if m.turnBusy() {
				// Double-press within 3s to cancel (Ctrl+C parity):
				// a stray Esc only arms + auto-disarms. turnBusy also covers
				// a running tool/task whose m.thinking drifted out of sync, so
				// Esc reaches it instead of being treated as an idle keypress.
				// A turn already cancelling is cancelled again on the next
				// press instead of re-arming, so repeated Esc keeps pushing
				// the abort through instead of starting a new 3s window.
				if m.escArmed() || m.Status == "cancelling…" {
					m.escArm = time.Time{}
					m.Status = "cancelling…"
					m.Refresh()
					un := m.unsendable()
					return m, func() tea.Msg {
						// Pi parity: an abort first pulls every queued
						// steer/follow-up back into the editor
						// (restoreQueuedMessagesToEditor) — the text the
						// user already sent must survive the cancel.
						if m.Pi == nil {
							return escAbortMsg{err: fmt.Errorf("pi is not connected")}
						}
						steer, follow, _ := m.Pi.ClearQueue()
						restored := append(steer, follow...)
						_, err := m.Pi.Abort()
						msg := escAbortMsg{restored: restored, err: err}
						if err != nil || un == nil {
							return msg
						}
						// The model had not answered: take the prompt back
						// too, so it is as if it was never sent. pi keeps
						// it if the answer started in the meantime.
						ok, uerr := m.Pi.Unsend(un.at)
						switch {
						case ok:
							msg.unsent = un
						case uerr != nil && !errors.Is(uerr, pirpc.ErrUnsendUnavailable):
							msg.unsendErr = uerr
						}
						return msg
					}
				}
				m.escArm = time.Now()
				m.escGen++
				m.Status = "press Esc again to cancel…"
				m.Refresh()
				return m, escDisarmCmd(m.escGen)
			}
			// Idle with an empty editor: pi's double-Esc opens /tree.
			if nm, cmd, ok := m.doubleEscape(); ok {
				return nm, cmd
			}
			return m, nil
		case tea.KeyEnter:
			if m.shellOn && strings.TrimSpace(m.ta.Value()) == "/shells" {
				m.ta.Reset()
				return m, m.OpenShells()
			}
			// Shell mode: Enter runs the line in the local persistent
			// shell. Nothing is sent to pi.
			if m.shellOn {
				return m, m.submitShell()
			}
			// Alt+Enter queues a follow-up while pi is streaming, exactly
			// like pi (prompt(text,{streamingBehavior:'followUp'}),
			// interactive-mode.js:3546); idle, it is a plain submit.
			if msg.Alt {
				return m, m.submitFollowUp()
			}
			return m, m.submitInput()
		}
	}

	var cmds []tea.Cmd
	var cmd tea.Cmd
	// Chat scroll: single-line input yields scroll keys to the viewport,
	// so input cursor and chat don't move together.
	if km, ok := msg.(tea.KeyMsg); ok && !strings.Contains(m.ta.Value(), "\n") {
		switch km.Type {
		case tea.KeyEnd:
			// Jump back to the newest message. Wired here rather than left to
			// the viewport: bubbles v1's viewport keymap has no End binding at
			// all (Page/Up/Down only), so End was silently doing nothing. It
			// is the key the jump-to-latest chip advertises, so the chip and
			// this case have to land in the same place.
			m.JumpToLatest()
			return m, nil
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome:
			m.vp, cmd = vpUpdate(m.vp, msg)
			return m, cmd
		}
	}
	// Mouse events never reach the textarea (it has no mouse handling —
	// feeding them in only risks echoing reports as text), just viewports.
	if _, isMouse := msg.(tea.MouseMsg); !isMouse {
		oldVal := ""
		wasBrowsing := m.histBrowsing()
		if wasBrowsing {
			oldVal = m.ta.Value()
		}
		m.ta, cmd = taUpdate(m.ta, msg)
		cmds = append(cmds, cmd)
		if wasBrowsing && m.ta.Value() != oldVal {
			m.histIdx = -1 // edited a recalled message → back to live input
		}
		if km, ok := msg.(tea.KeyMsg); ok && km.Paste {
			m.collectDrops() // terminal drop/paste: long paths → [Image N] chips
		}
	}
	if m.ready {
		// wheel over the sidebar scrolls it, not the chat
		if mm, ok := msg.(tea.MouseMsg); ok && mm.Action == tea.MouseActionPress &&
			(mm.Button == tea.MouseButtonWheelUp || mm.Button == tea.MouseButtonWheelDown) &&
			m.overSide(mm.X) {
			m.sideVp, cmd = vpUpdate(m.sideVp, msg)
		} else {
			m.vp, cmd = vpUpdate(m.vp, msg)
		}
		cmds = append(cmds, cmd)
	}
	m.refreshCmds()
	m.refreshAt()
	m.Refresh()
	return m, tea.Batch(cmds...)
}

// quitDisarmCmd expires the arm after the window (gen guards stale ticks).
func quitDisarmCmd(gen int) tea.Cmd {
	return tea.Tick(quitArmWindow, func(time.Time) tea.Msg {
		return quitDisarmMsg{gen: gen}
	})
}

// escDisarmCmd expires the Esc cancel arm after the window (Ctrl+C parity).
func escDisarmCmd(gen int) tea.Cmd {
	return tea.Tick(escArmWindow, func(time.Time) tea.Msg {
		return escDisarmMsg{gen: gen}
	})
}

// stampTurnFoot records the opencode-style footer on the reply that closed
// the turn: which model answered, at what thinking level, how long the
// prompt took, and the wall-clock time it finished (issue #15). The duration
// anchors on agent_start: a prompt that runs tool rounds spans several
// turn_start events, and measuring from the last one would report only the
// final round. Only blocks from the turn that just ran are eligible: a turn
// that produced no prose (tool calls only) has nothing to stamp, and the
// previous turn's reply keeps the footer it already earned.
func (m *Model) stampTurnFoot() {
	start := m.turnStart
	if !m.promptStart.IsZero() {
		start = m.promptStart
	}
	if start.IsZero() {
		return
	}
	parts := make([]string, 0, 3)
	if lbl := m.ModelLbl; lbl != "" && lbl != "…" {
		parts = append(parts, lbl)
	}
	if lvl := m.thinkLvl; lvl != "" {
		parts = append(parts, lvl)
	}
	parts = append(parts, fmtTurnDur(time.Since(start)))
	parts = append(parts, "done "+time.Now().Format("15:04:05"))
	foot := strings.Join(parts, " · ")
	for i := len(m.blocks) - 1; i >= m.turnFrom && i >= 0; i-- {
		if m.blocks[i].Kind == "assistant" {
			m.blocks[i].Foot = foot
			return
		}
	}
}

// handleEvent applies one pi event, then asks for a fresh /trajectory
// snapshot when the event may have added a step (see trajectory_live.go).
func (m Model) handleEvent(ev pirpc.Event) (tea.Model, tea.Cmd) {
	nm, cmd := m.applyEvent(ev)
	if mm, ok := nm.(Model); ok {
		if tcmd := mm.trajLiveReload(ev.Type); tcmd != nil {
			return mm, tea.Batch(cmd, tcmd)
		}
		return mm, cmd
	}
	return nm, cmd
}

func (m Model) applyEvent(ev pirpc.Event) (tea.Model, tea.Cmd) {
	var pcmd tea.Cmd
	switch ev.Type {
	case "agent_start":
		m.thinking = true
		m.escArm = time.Time{}     // fresh turn drops a stale cancel arm
		m.promptStart = time.Now() // one anchor per prompt run: tool rounds re-emit turn_start
		m.Status = "pi is running…"
		pcmd = m.petAnchor()
	case "turn_start":
		m.curAsst, m.curThink = -1, -1
		m.asstDelta, m.thinkDelta = false, false
		m.turnStart = time.Now()
		m.turnOutBase = m.Stats.Out
		m.turnFrom = len(m.blocks)
	case "message_update":
		pcmd = m.applyDelta(ev.Raw)
	case "message_end":
		pcmd = m.applyMessageEnd(ev.Raw)
		m.curAsst, m.curThink = -1, -1
		m.asstDelta, m.thinkDelta = false, false
	case "tool_execution_start":
		var p struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Args       json.RawMessage `json:"args"`
			Details    json.RawMessage `json:"details"`
			Input      json.RawMessage `json:"input"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		i := m.ensureTool(p.ToolCallID, p.ToolName)
		m.setToolArgs(i, p.ToolName, string(p.Args))
		m.blocks[i].ToolStatus = "running"
		if isTodoTool(p.ToolName) {
			m.updateTodosFromRaw(p.Args, p.Details, p.Input)
		}
		if isSubagentTool(p.ToolName) {
			m.trackSubagentStart(p.ToolCallID, p.ToolName, p.Args)
		}
		pcmd = m.petSet(petWorking)
	case "tool_execution_update":
		var p struct {
			ToolCallID    string `json:"toolCallId"`
			PartialResult struct {
				Content []pirpc.ContentBlock `json:"content"`
			} `json:"partialResult"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		i := m.ensureTool(p.ToolCallID, "")
		m.blocks[i].ToolResult = joinText(p.PartialResult.Content)
	case "tool_execution_end":
		var p struct {
			ToolCallID string `json:"toolCallId"`
			ToolName   string `json:"toolName"`
			Result     struct {
				Content []pirpc.ContentBlock `json:"content"`
				Details json.RawMessage      `json:"details"`
			} `json:"result"`
			IsError bool `json:"isError"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		i := m.ensureTool(p.ToolCallID, p.ToolName)
		if p.IsError {
			m.blocks[i].ToolStatus = "error"
		} else {
			m.blocks[i].ToolStatus = "done"
		}
		m.blocks[i].ToolResult = joinText(p.Result.Content)
		// Images the tool returned (screenshots, charts) ride the block
		// for terminal render, like pi's tool image components.
		if imgs := chatImagesBlocks(p.Result.Content); len(imgs) > 0 {
			m.blocks[i].Images = imgs
		}
		// Always keep the diff, even when content is non-empty: pi's edit
		// tool always reports a "Successfully replaced ..." line, so
		// falling back to the diff only when ToolResult is empty means the
		// change is never rendered.
		m.blocks[i].ToolDiff = diffOfDetails(p.Result.Details)
		if m.blocks[i].ToolResult == "" {
			m.blocks[i].ToolResult = m.blocks[i].ToolDiff
		}
		if isTodoTool(p.ToolName) {
			f := envFields(ev.Raw, "details", "result")
			m.updateTodosFromRaw(p.Result.Details, todosOf(p.Result.Details),
				f["details"], f["result"],
				json.RawMessage(joinText(p.Result.Content)))
			// pi-tasks single-task ops (no full list): fold in place.
			m.applyPiTaskResult(p.ToolName, m.blocks[i].ToolArgsRaw, m.blocks[i].ToolResult)
			if isPiTaskStoreTool(p.ToolName) {
				m.refreshPiTasks() // store file is fresh on disk by now
			}
		}
		if isSubagentTool(p.ToolName) {
			m.trackSubagentEnd(p.ToolCallID, p.ToolName,
				json.RawMessage(m.blocks[i].ToolArgsRaw), joinText(p.Result.Content), p.IsError)
			m.refreshSubagents(false)
		}
	case "agent_settled":
		m.thinking = false
		m.escArm = time.Time{} // turn over: cancel arm no longer applies
		m.unsend = nil         // and nothing is left to take back
		m.Status = "ready"
		m.stampTurnFoot()
		m.pendSpeed = true
		m.MCP = getMcpServers()
		m.Plugins = getPlugins()
		m.refreshPiTasks()
		m.refreshSubagents(false)
		m.Refresh()
		// The turn just spent tokens, so the quota snapshot is the stale one;
		// RefreshQuota(true) is a no-op inside the 90s TTL (no extra traffic
		// on a burst of replies) and a single fetch outside it.
		return m, tea.Batch(m.queryStats(), m.fetchCmdsOnce(), m.fetchStateOnce(), m.wsRefresh(), m.petSettled(), m.RefreshQuota(true))
	case "agent_end":
		// Per-round boundary, NOT turn end: pi runs agent_start…agent_end
		// per round and agent_settled once when fully idle (see pi's
		// _runAgentPrompt: prompt/continue loop, settled in finally).
		// Keep thinking/Status/pet untouched so the footer keeps showing
		// "running" + ticking Working/Thinking across thinking↔tool
		// rounds; agent_settled (+ the IsStreaming reconciler) owns the
		// terminal reset.
		m.Refresh()
		return m, nil
	case "extension_ui_request":
		return m.handleUIRequest(ev.Raw), nil
	case "queue_update":
		m.queue = pirpc.ParseQueue(ev.Raw)
	case "compaction_start":
		// pi shows CompactionStatusIndicator in the editor's top border, not
		// a chat line, and swaps Esc for session.abortCompaction() for the
		// duration. pitago has no abort_compaction RPC command, so Esc keeps
		// its normal meaning and only the indicator is mirrored; the reason
		// picks the label (see compactionLabel).
		var cp struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(ev.Raw, &cp)
		m.compacting = true
		m.compactReason = cp.Reason
		m.compactAborted = false // a fresh run may be cancelled again
		m.Status = "compacting context…"
		m.Refresh()
	case "compaction_end":
		// pi's compaction_end (dist/core/agent-session.d.ts:72-77) carries
		// {reason, result?, aborted, willRetry, errorMessage?}.
		var p struct {
			Reason       string `json:"reason"`
			Aborted      bool   `json:"aborted"`
			WillRetry    bool   `json:"willRetry"`
			ErrorMessage string `json:"errorMessage"`
			Result       *struct {
				Summary      string            `json:"summary"`
				TokensBefore int               `json:"tokensBefore"`
				Usage        *pirpc.EntryUsage `json:"usage"`
			} `json:"result"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		m.compacting = false
		m.compactReason = "" // the indicator goes with the latch
		if p.Reason != "manual" {
			m.compactAborted = false // only a cancelled /compact leaves it set
		}
		// The status line the indicator replaced is restored: a turn that
		// survived an auto-compaction is still running, an idle one is ready
		// again (pi's clearStatusIndicator does the same).
		if m.thinking {
			m.Status = "pi is running…"
		} else {
			m.Status = "ready"
		}
		switch {
		case p.Aborted:
			// pi: showError("Compaction cancelled") for a manual abort,
			// a status line for an auto-compaction one. compactAborted marks
			// the manual case so the compact command's rethrown error
			// (agent-session.js:2223) is suppressed in handlePiOp — one
			// cancellation, one report.
			if p.Reason == "manual" {
				m.compactAborted = true
				m.AddBlock(Block{Kind: "notice", Text: "Compaction cancelled", Err: true})
			} else {
				m.AddBlock(Block{Kind: "notice", Text: "Auto-compaction cancelled"})
			}
		case p.Result != nil && m.thinking:
			// Auto-compaction fired mid-turn: the summarizing call ends the
			// turn's context, so the block has to land here. Rebuilding the
			// transcript from get_messages instead would drop the in-flight
			// tool blocks pi is still going to append to.
			m.AddBlock(Block{Kind: "compaction", Text: p.Result.Summary,
				TokensBefore: p.Result.TokensBefore})
			m.addCompactionCostNotice("Compaction", p.Result.Usage)
		case p.Result != nil:
			// Idle (the /compact path): the reload that follows rebuilds the
			// transcript from get_messages, and the compactionSummary entry
			// arrives through restore(). Adding it here too would show it
			// twice.
		case p.ErrorMessage != "":
			// pi's compact() emits compaction_end{reason:"manual",
			// errorMessage} and then rethrows, so the event ALWAYS precedes
			// the RPC error pitago reports through PiOpMsg.Err. Toasting both
			// would show the same failure twice, so the manual case is left to
			// handlePiOp, which owns the single report. An automatic
			// compaction has no rethrown error behind it and renders here,
			// in pi's error colour (interactive-mode.js:2925-2932).
			if p.Reason != "manual" {
				m.AddBlock(Block{Kind: "notice", Text: p.ErrorMessage, Err: true})
			}
		}
		m.Refresh()
	case "auto_retry_start":
		m.retrying = true // Esc now aborts the retry (pi parity)
		m.AddBlock(Block{Kind: "notice", Text: "provider error, retrying… (Esc to stop)"})
	case "auto_retry_end":
		m.retrying = false
		var p struct {
			Success bool `json:"success"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		if !p.Success {
			m.AddBlock(Block{Kind: "notice", Text: "retry failed", Err: true})
		}
	case "extension_error":
		var p struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(ev.Raw, &p)
		m.AddBlock(Block{Kind: "notice", Text: "extension error: " + p.Error, Err: true})
	case "pi_exited":
		m.thinking = false
		m.escArm = time.Time{}
		m.bashRunning, m.bashCommand = false, ""
		m.retrying = false
		m.compacting = false
		m.compactReason = ""
		m.compactAborted = false
		m.pet = petState{}
		m.clearTeamWidgetState()
		if m.respawning {
			break // intentional reconnect, respawnMsg will follow
		}
		m.Status = "pi has exited"
		text := "pi has exited — Ctrl+C to close the TUI"
		if reason := pirpc.StderrTail(); reason != "" {
			text = "pi has exited (" + reason + ") — Ctrl+C to close the TUI"
		}
		m.AddBlock(Block{Kind: "notice", Text: text, Err: true})
	}
	taskCmd := m.ensureTaskTick()
	// High-frequency streaming events share one paint per frame (plus a
	// trailing flush tick); everything else repaints immediately.
	if ev.Type == "message_update" || ev.Type == "tool_execution_update" {
		if flush := m.refreshStreaming(); flush != nil {
			return m, tea.Batch(pcmd, taskCmd, flush)
		}
		return m, tea.Batch(pcmd, taskCmd)
	}
	m.Refresh()
	return m, tea.Batch(pcmd, taskCmd)
}

func (m *Model) applyDelta(raw []byte) tea.Cmd {
	var mu pirpc.MessageUpdate
	if err := json.Unmarshal(raw, &mu); err != nil {
		return nil
	}
	d := mu.Event
	switch d.Type {
	case "text_start":
		m.ensureAsst()
		if m.pet.inTurn {
			return m.petSet(petWriting)
		}
	case "text_delta":
		m.asstDelta = true
		m.blocks[m.ensureAsst()].Text += d.Delta
		if m.pet.inTurn {
			return m.petSet(petWriting)
		}
	case "thinking_start":
		m.ensureThink()
		if m.pet.inTurn {
			return m.petSet(petThinking)
		}
	case "thinking_delta":
		m.thinkDelta = true
		m.blocks[m.ensureThink()].Text += d.Delta
		if m.pet.inTurn {
			return m.petSet(petThinking)
		}
	case "toolcall_start":
		m.ensureTool(d.ID, d.ToolName)
		if m.pet.inTurn {
			return m.petSet(petWorking)
		}
	case "toolcall_end":
		if d.ToolCall != nil {
			i := m.ensureTool(d.ToolCall.ID, d.ToolCall.Name)
			m.setToolArgs(i, d.ToolCall.Name, string(d.ToolCall.Arguments))
		}
		if m.pet.inTurn {
			return m.petSet(petWorking)
		}
	case "done":
		// stop → the model is done for good; any other reason means
		// more rounds are coming (tools already flipped us to working).
		if d.Reason == "stop" {
			m.pet.sawStop = true
			if m.pet.inTurn {
				return m.petSet(petSuccess)
			}
		}
	case "error":
		m.pet.inTurn = false
		return m.petSet(petError)
	}
	return nil
}

func (m *Model) applyMessageEnd(raw []byte) tea.Cmd {
	var env struct {
		Message pirpc.AgentMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	msg := env.Message
	if msg.Role == "assistant" && msg.Usage != nil {
		// message_end is the authoritative per-message total; unlike the
		// streaming snapshot it also covers tool-only assistant messages.
		m.addTaskUsage(msg.Usage.Input, msg.Usage.Output)
	}
	switch msg.Role {
	case "user":
		if t := withImages(pirpc.TextOf(msg.Content), pirpc.ImageCount(msg.Content)); strings.TrimSpace(t) != "" {
			m.AddBlock(Block{Kind: "user", Text: t, Images: chatImages(msg.Content)})
		}
	case "custom":
		if !msg.Display {
			break
		}
		text := strings.TrimSpace(pirpc.TextOf(msg.Content))
		if text == "" {
			break
		}
		if isTeamDashboardText(text) {
			m.openTeamDashboard(text)
		} else if isTeamDetailText(text) {
			m.openTeamDetail(text)
		} else {
			m.addChatNotice(text, false)
		}
	case "assistant":
		if msg.StopReason == "error" && msg.ErrorMessage != "" {
			m.AddBlock(Block{Kind: "notice", Text: "pi error: " + msg.ErrorMessage, Err: true})
			m.pet.inTurn = false
			return m.petSet(petError)
		}
		for _, b := range pirpc.BlocksOf(msg.Content) {
			switch b.Type {
			case "text":
				if m.asstDelta {
					break // already streamed — re-adding would duplicate
				}
				if m.curAsst >= 0 && m.blocks[m.curAsst].Text == "" {
					m.blocks[m.curAsst].Text = b.Text
				} else if strings.TrimSpace(b.Text) != "" {
					m.curAsst = m.AddBlock(Block{Kind: "assistant", Text: b.Text})
				}
			case "thinking":
				if m.thinkDelta {
					break // already streamed — re-adding would duplicate
				}
				if m.curThink >= 0 && m.blocks[m.curThink].Text == "" {
					m.blocks[m.curThink].Text = b.Thinking
				} else if strings.TrimSpace(b.Thinking) != "" {
					m.curThink = m.AddBlock(Block{Kind: "thinking", Text: b.Thinking})
				}
			case "toolCall":
				i := m.ensureTool(b.ID, b.Name)
				m.setToolArgs(i, b.Name, string(b.Arguments))
			}
		}
	case "toolResult":
		text := joinTextBlocks(pirpc.BlocksOf(msg.Content))
		if text == "" {
			text = pirpc.TextOf(msg.Content)
		}
		if text == "" {
			text = diffOfDetails(msg.Details)
		}
		if isTodoTool(msg.ToolName) {
			m.updateTodosFromRaw(msg.Details, msg.Content)
			if t := strings.TrimSpace(text); t != "" {
				m.updateTodosFromRaw(json.RawMessage(t))
			}
			argsRaw := ""
			if i, ok := m.tools[msg.ToolCallID]; ok {
				argsRaw = m.blocks[i].ToolArgsRaw
			}
			m.applyPiTaskResult(msg.ToolName, argsRaw, text)
			if isPiTaskStoreTool(msg.ToolName) {
				m.refreshPiTasks()
			}
		}
		status := "done"
		if msg.IsError {
			status = "error"
		}
		if i, ok := m.tools[msg.ToolCallID]; ok {
			if m.blocks[i].ToolStatus == "running" {
				m.blocks[i].ToolStatus = status
			}
			// Same as the live path: keep the diff regardless of content so
			// reopening a live session shows the change, not the receipt.
			if d := diffOfDetails(msg.Details); d != "" {
				m.blocks[i].ToolDiff = d
			}
			if m.blocks[i].ToolResult == "" {
				m.blocks[i].ToolResult = text
			}
			if imgs := chatImages(msg.Content); len(imgs) > 0 {
				m.blocks[i].Images = imgs
			}
		} else if strings.TrimSpace(msg.ToolName) != "" {
			i := m.ensureTool(msg.ToolCallID, msg.ToolName)
			m.blocks[i].ToolStatus = status
			m.blocks[i].ToolResult = text
			if imgs := chatImages(msg.Content); len(imgs) > 0 {
				m.blocks[i].Images = imgs
			}
		}
	case "bashExecution":
		// Strip before the cut: truncating first could slice an escape
		// sequence in half and leave the dangling bytes in the block.
		// Same reason as shell mode (see shell.go): coloured output must
		// never reach the chroma lexer that renders bash blocks.
		out := stripANSI(msg.Output)
		if len(out) > 2000 {
			out = out[:2000] + "…"
		}
		m.AddBlock(Block{Kind: "bash", Text: "$ " + msg.Command + "\n" + out})
	case "compactionSummary", "branchSummary":
		// A followed session (src/live/tail.go) turns every transcript row
		// into a message_end event, so the two summary pseudo-messages reach
		// this switch too. Without this case they would fall through a switch
		// with no default and vanish — the file tail showing no summary block
		// while an in-process /compact shows one.
		m.addSummaryBlock(msg)
	}
	return nil
}

// reconcileCompacting re-derives the compaction latch from pi's own get_state
// (dist/modes/rpc/rpc-types.d.ts:152), the way IsStreaming heals m.thinking.
// compaction_end is the normal signal; this is the backstop that keeps a
// dropped or late compaction_end from wedging the status line on
// "compacting context…" forever.
//
// The status line is only rewritten when the latch actually flipped, so a
// periodic get_state cannot stomp the "pi is running…" of a live turn.
func (m *Model) reconcileCompacting(st pirpc.State) {
	if st.IsCompacting == m.compacting {
		return
	}
	m.compacting = st.IsCompacting
	if !st.IsCompacting {
		// The reason only means something while a compaction runs; clearing
		// it with the latch keeps the indicator label from outliving it.
		m.compactReason = ""
		m.compactAborted = false
		if m.Status == "compacting context…" {
			if m.thinking {
				m.Status = "pi is running…"
			} else {
				m.Status = "ready"
			}
		}
	}
}

// restore converts get_messages into blocks (two-pass via m.tools map).

func (m *Model) restore(msgs []pirpc.AgentMessage) {
	// Summary pseudo-messages are collected, not rendered where the loop
	// finds them (see the case below); every other role renders in place.
	var summaries []pirpc.AgentMessage
	for _, msg := range msgs {
		switch msg.Role {
		case "user":
			if t := withImages(strings.TrimSpace(pirpc.TextOf(msg.Content)), pirpc.ImageCount(msg.Content)); t != "" {
				m.AddBlock(Block{Kind: "user", Text: t, Images: chatImages(msg.Content)})
			}
			m.pushHist(strings.TrimSpace(pirpc.TextOf(msg.Content)))
		case "custom":
			if text := strings.TrimSpace(pirpc.TextOf(msg.Content)); msg.Display && text != "" {
				m.addChatNotice(text, false)
			}
		case "assistant":
			for _, b := range pirpc.BlocksOf(msg.Content) {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						m.AddBlock(Block{Kind: "assistant", Text: b.Text})
					}
				case "toolCall":
					m.ensureTool(b.ID, b.Name)
					idx := m.tools[b.ID]
					m.blocks[idx].ToolStatus = "done"
					m.setToolArgs(idx, b.Name, string(b.Arguments))
				}
			}
			if t := strings.TrimSpace(pirpc.TextOf(msg.Content)); t != "" && len(pirpc.BlocksOf(msg.Content)) == 0 {
				m.AddBlock(Block{Kind: "assistant", Text: t})
			}
		case "toolResult":
			text := joinTextBlocks(pirpc.BlocksOf(msg.Content))
			if text == "" {
				text = pirpc.TextOf(msg.Content)
			}
			if text == "" {
				text = diffOfDetails(msg.Details)
			}
			if i, ok := m.tools[msg.ToolCallID]; ok {
				m.blocks[i].ToolStatus = "done"
				if msg.IsError {
					m.blocks[i].ToolStatus = "error"
				}
				m.blocks[i].ToolResult = text
				if imgs := chatImages(msg.Content); len(imgs) > 0 {
					m.blocks[i].Images = imgs
				}
				// Restoring a past session must show the diff too, not just
				// the receipt line the tool also reported.
				if d := diffOfDetails(msg.Details); d != "" {
					m.blocks[i].ToolDiff = d
				}
			}
		case "bashExecution":
			m.AddBlock(Block{Kind: "bash", Text: "$ " + msg.Command})
		case "compactionSummary", "branchSummary":
			// The two context pseudo-messages pi keeps in get_messages
			// (createCompactionSummaryMessage / createBranchSummaryMessage,
			// dist/core/messages.js:40-55). They are context entries, so
			// dropping them by role is what left /compact showing nothing
			// but a text notice.
			//
			// They are collected instead of appended here: pi's get_messages
			// hoists the compaction to the FRONT of the array
			// (buildContextEntries, dist/core/session-manager.js:194-230),
			// while pi's own manual /compact puts its summary block at the
			// BOTTOM, next to the notice
			// (chatContainer.clear(); renderSessionEntries(entries.slice(1));
			// addMessageToChat(...), interactive-mode.js:2913-2918). Rendering
			// them where get_messages lists them would leave the block far
			// above the fold in a bottom-pinned transcript — the user runs
			// /compact and sees nothing new. So they are appended after the
			// loop, in the order get_messages listed them.
			summaries = append(summaries, msg)
		}
	}
	for _, msg := range summaries {
		m.addSummaryBlock(msg)
	}
	m.curAsst, m.curThink = -1, -1
	m.asstDelta, m.thinkDelta = false, false
}

// addSummaryBlock turns one compaction/branch pseudo-message into the block
// pi renders for it, followed by pi's billing line when the entry carried the
// usage pi persisted on it. Both callers (restore and the live tail's
// message_end projection) use it, so the two paths cannot drift apart.
func (m *Model) addSummaryBlock(msg pirpc.AgentMessage) {
	kind, label := "compaction", "Compaction"
	if msg.Role == "branchSummary" {
		kind, label = "branch", "Branch summary"
	}
	m.AddBlock(Block{Kind: kind, Text: msg.Summary, TokensBefore: msg.TokensBefore})
	// The usage is persisted on pi's summary entry, so this reappears on
	// every re-render exactly like pi's, which derives the line from the
	// entry too (interactive-mode.js:2919-2924).
	m.addCompactionCostNotice(label, msg.Usage)
}

func joinText(blocks []pirpc.ContentBlock) string {
	out := ""
	for _, b := range blocks {
		if b.Type == "text" {
			out += b.Text
		}
	}
	// pi caps tool output at 51200 bytes / 2000 lines; the collapsible
	// preview handles display, so keep the full text here (a 211-line
	// file is ~8KB and must survive for expand).
	if len(out) > maxToolResultChars {
		out = out[:maxToolResultChars] + "…"
	}
	return out
}

func joinTextBlocks(blocks []pirpc.ContentBlock) string { return joinText(blocks) }

// chatImagesBlocks preserves image payloads from parsed RPC content blocks
// for terminal render. Cap the count like the send path: every image rides
// every repaint as a place sequence, and stale uploads linger in the
// terminal until purged.
func chatImagesBlocks(blocks []pirpc.ContentBlock) []chat.Image {
	var out []chat.Image
	for _, b := range blocks {
		if b.Type != "image" || b.Data == "" || b.MimeType == "" {
			continue
		}
		out = append(out, chat.NewImage(b.Data, b.MimeType))
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// chatImages preserves image payloads from RPC user blocks for terminal render.
func chatImages(raw json.RawMessage) []chat.Image {
	var out []chat.Image
	for _, img := range pirpc.ImagesOf(raw) {
		if img.Data == "" || img.MimeType == "" {
			continue
		}
		out = append(out, chat.NewImage(img.Data, img.MimeType))
	}
	return out
}

// withImages appends a 📷 suffix for vision echoes (pi returns user content
// as text + image blocks; TextOf drops the images, so count them back).
func withImages(t string, n int) string {
	if n <= 0 {
		return t
	}
	s := "📷 1 image attached"
	if n > 1 {
		s = fmt.Sprintf("📷 %d images attached", n)
	}
	if strings.TrimSpace(t) == "" {
		return s
	}
	return t + "\n" + s
}

// diffOfDetails pulls an edit diff out of a toolResult details payload
// ({"diff": "..."}), so edit blocks can preview the change like pi.
func diffOfDetails(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var d struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return ""
	}
	return d.Diff
}

// extension UI ---------------------------------------------------------------

// fireUI answers an extension_ui_request. Pi is nil in tests
// (New(nil, …)) where nobody waits — skip the write instead of panicking.
func (m Model) fireUI(cmd pirpc.Command) {
	if m.Pi != nil {
		_ = m.Pi.Fire(cmd)
	}
}

// handleUIRequest routes extension_ui_request events.
// Protocol knowledge (methods, defaults, response shape) lives in
// src/extension; this only mutates UI state.
func (m Model) handleUIRequest(raw []byte) Model {
	var req pirpc.UIRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		// A payload we cannot read must still resolve on pi's side: the
		// extension stays blocked on this request until it is answered or
		// times out. Recover the id leniently and cancel. When even that
		// fails there is no id in the payload, so pi has nothing pending
		// under that request and there is nothing to answer.
		if id, ok := looseUIRequestID(raw); ok {
			m.AddBlock(Block{Kind: "notice", Text: "plugin UI không đọc được — đã hủy: " + id, Err: true})
			m.fireUI(extension.FallbackResponse(id))
			m.Refresh()
		}
		return m
	}
	// Follow mode is one-way and read-only, and the owned session keeps
	// running underneath it. The bridge exports remote events and never
	// carries an answer back, while fireUI would reply on the OWNED pi, which
	// has no pending request under this id: a dialog would trap the user
	// behind a prompt a read-only view cannot answer. And a remote
	// set_editor_text would overwrite the user's OWN prompt textbox — they
	// would unknowingly send the subagent's prefill to their own pi. So an
	// explicit allowlist (notify/setStatus/setWidget/setTitle, the pure
	// information the remote window already shows) is all a follower renders;
	// everything else, known or added to pi later, is refused by default.
	if m.followRemote && !extension.IsFollowSafeUI(req.Method) {
		// addChatNotice, not a toast: the remote user is waiting on that
		// prompt, so the refusal belongs in the transcript.
		m.addChatNotice("remote plugin prompt ignored while following: "+req.Method, false)
		m.refreshPiTasks()
		m.Refresh()
		return m
	}
	switch {
	case req.Method == "select" || req.Method == "confirm":
		kind := "ui"
		title := extension.TitleFor(req.Method, req.Title)
		if pirpc.IsAskUserSelect(req) {
			kind = "askUser"
			if req.Title == "" {
				title = "Ask User"
			}
		}
		d := &Dialog{
			ID: req.ID, Method: req.Method, Kind: kind,
			Title: title, Message: req.Message,
			Options: extension.OptionsFor(req), Descs: extension.DescriptionsFor(req),
		}
		d.Reindex()
		m.Dialogs = append(m.Dialogs, d)
		m.applyPopupH()
	case extension.IsTextMethod(req.Method):
		// free-text prompt: ui.input (pi-tasks createTask subject/description)
		// and ui.editor, which pi renders with the same input component and
		// answers with {value}/{cancelled:true}. One dialog serves both: a
		// real typing field, Esc cancels, Enter submits.
		// pi seeds ui.editor with `prefill` and hints ui.input with
		// `placeholder`; both are the value the extension means the user to
		// start from. Seed the buffer from the prefill (tolerating the older
		// `text` field) and keep the hint for an empty buffer, so the reply
		// carries what the extension offered instead of a bare empty string.
		prefill := req.Prefill
		if prefill == "" {
			prefill = req.Text
		}
		d := &Dialog{
			ID: req.ID, Method: req.Method, Kind: "input",
			Title:       extension.TextTitleFor(req.Method, req.Title),
			Message:     req.Message,
			Filter:      prefill,
			Placeholder: req.Placeholder,
		}
		m.Dialogs = append(m.Dialogs, d)
		m.applyPopupH()
	case req.Method == "notify":
		// Subagent integrations report worker progress through notify. Keep
		// those updates in the chat transcript; ordinary extension notices
		// remain ephemeral toasts.
		if isSubagentProgressMessage(req.Message) {
			m.addChatNotice(req.Message, req.NotifyType == "error")
		} else {
			m.AddBlock(Block{Kind: "notice", Text: req.Message, Err: req.NotifyType == "error"})
		}
	case req.Method == "setStatus":
		// pi-agents-team keeps first refusal for its own key (its status
		// feeds the dashboard, not the footer). Everything else lands in
		// the per-key registry: the old single `m.extStat` slot was
		// last-writer-wins, so any plugin — pi-lens, lsp, fff, web-activity,
		// plan-mode, mcp — silently stole the footer from the team and
		// from every sibling.
		if !m.setTeamStatus(req.StatusKey, req.StatusText) {
			m.setExtStatus(req.StatusKey, req.StatusText)
		}
	case req.Method == "set_editor_text":
		m.ta.SetValue(req.Text)
		m.histIdx = -1
	case req.Method == "setWidget":
		// RPC mode carries string arrays only (component factories are
		// ignored pi-side). Two keys stay special-cased because they are
		// load-bearing and covered by tests: the team dashboard replaces
		// the editor block in place, and the async subagent progress
		// widget keeps its single in-place transcript block.
		// Every other key now gets a real panel — downgrading it to a
		// one-shot notice is what made pi-lens / plan-mode / web-activity
		// appear for an instant and then vanish.
		switch {
		case isTeamWidget(req.WidgetKey):
			// A team widget drawn as a TUI component factory cannot cross a
			// process boundary, so the bridge reports it as opaque and the
			// live per-worker detail is simply unavailable. The worker roster
			// itself is not lost: the followed session writes it to disk, so
			// rebuild it from there instead of leaving the widget blank.
			if req.WidgetOpaque {
				m.refreshTeamFromSession()
			} else {
				m.setTeamWidget(req.WidgetLines, req.WidgetPlacement)
			}
		case isAgentProgressWidget(req.WidgetKey):
			if len(req.WidgetLines) == 0 {
				m.clearChatProgressWidget(req.WidgetKey)
			} else {
				m.setChatProgressWidget(req.WidgetKey, extWidgetText(req.WidgetKey, req.WidgetLines), false)
			}
		case strings.TrimSpace(stripANSI(req.WidgetKey)) == btwWindowKey:
			// BTW side-conversation transcript: rendered inside the btw
			// window (see btw_window.go), never as an editor panel — a
			// thread panel above the chat was exactly the noise the
			// window replaces.
			m.setBtwWindow(req.WidgetLines)
		default:
			// Empty lines is pi's "this widget is gone" signal, and
			// setExtWidget routes it to clearExtWidget: one key only.
			m.setExtWidget(req.WidgetKey, req.WidgetLines, req.WidgetPlacement)
		}
	case req.Method == "setTitle":
		// terminal window title: no TUI surface, ignore per protocol
		// (fire-and-forget methods may be ignored).
	default:
		// Unknown future method: toast so it stays visible, then cancel
		// so a dialog-like request never hangs the agent. Pi ignores
		// responses with no pending request, so this is equally safe
		// for fire-and-forget-likes.
		m.AddBlock(Block{Kind: "notice", Text: "plugin UI chưa hỗ trợ: " + req.Method, Err: true})
		m.fireUI(extension.FallbackResponse(req.ID))
	}
	// Any fresh extension prompt arrives after the extension ran code that
	// may have rewritten its store file (e.g. pi-tasks createTask writes
	// between the description answer and the reopened menu), so sync the
	// sidebar here — answering time is one step too early.
	m.refreshPiTasks()
	m.Refresh()
	return m
}

// extWidgetText formats a widget payload the way the transcript block
// expects: an owner tag, then the plugin's own lines verbatim.
func extWidgetText(key string, lines []string) string {
	label := strings.TrimSpace(stripANSI(key))
	if label == "" {
		label = "plugin"
	}
	return "[" + label + "]\n" + strings.Join(lines, "\n")
}

// maxQueuedDialogs bounds the parked extension dialog queue. Past this the
// oldest entry is cancelled, so a plugin that spams menus can never grow
// the queue without limit — and, more importantly, can never leave one of
// its requests unanswered.
const maxQueuedDialogs = 32

// queueDialogRequest parks a raw extension_ui_request while a dialog is
// open. FIFO: plugins ask permission in causal order (pi-tasks
// createTask → description → menu) and a reorder would answer the wrong
// question. Overflow cancels the oldest so nothing blocks forever.
func (m *Model) queueDialogRequest(raw []byte) {
	if len(raw) == 0 {
		return
	}
	if len(m.queuedDialogs) >= maxQueuedDialogs {
		oldest := m.queuedDialogs[0]
		m.queuedDialogs = m.queuedDialogs[1:]
		m.cancelQueuedRequest(oldest)
	}
	m.queuedDialogs = append(m.queuedDialogs, append([]byte(nil), raw...))
}

// cancelQueuedRequest answers a parked request we are refusing to show.
// Fire-and-forget payloads carry no dialog, so this is the only thing that
// keeps a dropped request from stalling the extension.
func (m *Model) cancelQueuedRequest(raw []byte) {
	var req pirpc.UIRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
		return
	}
	m.AddBlock(Block{Kind: "notice", Text: "plugin menu bị bỏ qua (hàng đợi đầy): " + req.ID, Err: true})
	m.fireUI(extension.FallbackResponse(req.ID))
}

// drainQueuedDialogs promotes the oldest parked request once the dialog
// stack is empty. Fire-and-forget payloads never open a dialog, so the loop
// cannot spin: each pass either consumes one queue entry or leaves a dialog
// on the stack and stops. maxQueuedDialogs bounds it as a second guard.
func (m *Model) drainQueuedDialogs() {
	for i := 0; len(m.Dialogs) == 0 && i < maxQueuedDialogs; i++ {
		if len(m.queuedDialogs) == 0 {
			return
		}
		raw := m.queuedDialogs[0]
		m.queuedDialogs = m.queuedDialogs[1:]
		*m = m.handleUIRequest(raw)
	}
}

// looseUIRequestID recovers the request id from a payload that failed the
// strict UIRequest decode. Best effort on purpose: with no id there is no
// pending request to answer, and a guessed id would cancel someone else's
// dialog.
func looseUIRequestID(raw []byte) (string, bool) {
	var loose struct {
		ID any `json:"id"`
	}
	if err := json.Unmarshal(raw, &loose); err != nil {
		return "", false
	}
	switch v := loose.ID.(type) {
	case string:
		return v, v != ""
	case float64:
		return fmt.Sprintf("%.0f", v), true
	}
	return "", false
}

// clearChatProgressWidget retires one plugin's in-place transcript block
// and leaves sibling progress widgets alone. Empty widgetLines is pi's
// "widget is gone" signal; the old len>0 guard swallowed it, so the block
// stayed on screen for the rest of the session. The row is marked done
// rather than spliced out: deleting a mid-transcript block would shift
// every index behind it, including the other plugins' progress rows.
func (m *Model) clearChatProgressWidget(key string) {
	key = strings.ToLower(strings.TrimSpace(stripANSI(key)))
	i, ok := m.progressByKey[key]
	if !ok {
		return
	}
	delete(m.progressByKey, key)
	if i >= 0 && i < len(m.blocks) && m.blocks[i].Kind == "notice" {
		label := strings.TrimSpace(stripANSI(key))
		if label == "" {
			label = "plugin"
		}
		m.blocks[i].Text = "[" + label + "] done"
	}
}

// filterableDialog reports pickers whose typing filters the option list.
//
// isFilterKind (src/app/pconfig.go) is deliberately NOT extended: it is the
// generic-list predicate shared with the settings/login/session pickers, and
// the extension pickers need one extra discriminator those do not have —
// method. A "ui" *select* is a long, plugin-authored option list that was
// unnavigable without typing; a "ui" *confirm* must not swallow y/n as
// filter text, which is how the shortcuts are scoped.
func filterableDialog(d *Dialog) bool {
	if d == nil {
		return false
	}
	if isFilterKind(d.Kind) || d.Kind == "askUser" {
		return true
	}
	return d.Kind == "ui" && d.Method == "select"
}

func (m Model) updateDialog(km tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := m.Dialogs[0]
	switch d.Kind {
	case focusKind:
		return m.updateFocusDialog(km, d)
	case treeKind:
		return m.updateTreeDialog(km, d)
	case treeSummaryKind:
		return m.updateTreeSummary(km, d)
	case treeCustomKind:
		return m.updateTreeCustom(km, d)
	case shellDetailKind:
		return m.updateShellDetail(d, km)
	}
	if d.Kind == "btw" {
		return m.updateBtwDialog(km, d)
	}
	if d.Kind == "pet" {
		return m.updatePetDialog(km, d)
	}
	if d.Kind == oauthKind {
		return m.updateOAuthDialog(km, d)
	}
	if d.Kind == "team" {
		return m.updateTeamDashboardDialog(km, d)
	}
	if d.Kind == "pconfig" && len(d.Provs) > 0 {
		return m.updatePconfigDialog(km, d)
	}
	if d.Kind == "model" && len(d.Provs) > 0 {
		return m.updateModelDialog(km, d)
	}
	if d.Kind == "login" && len(d.Provs) > 0 {
		return m.updateLoginDialog(km, d)
	}
	if d.Kind == "settings" && len(d.Provs) > 0 {
		return m.updateSettingsDialog(km, d)
	}
	if d.Kind == shortcutKind {
		return m.updateShortcutDialog(km, d)
	}
	if d.Kind == "subagent-herd" || d.Kind == "subagents-steer" {
		return m.updateSubagentsDialog(km, d)
	}
	// The /mcp ROOT list is the one picker with keys of its own on the
	// selected row (space toggles enabled, ^A signs in, ^R reconnects,
	// ^D toggles, ? widens the search, ^C closes). Everything it does
	// not claim — ↑↓, Enter, typing, Backspace, Esc — is the ordinary
	// list behaviour, so it falls through untouched.
	if d.Kind == "mcp" {
		if nm, cmd, handled := m.updateMcpList(km, d); handled {
			return nm, cmd
		}
	}
	return m.updateListDialog(km, d)
}

// updateListDialog is the generic one-pane list: ↑↓ moves, typing
// filters, Enter confirms, Esc/^C dismisses. Every dialog kind that
// has no handler of its own ends up here.
func (m Model) updateListDialog(km tea.KeyMsg, d *Dialog) (tea.Model, tea.Cmd) {
	n := len(d.FIdx)
	switch km.Type {
	case tea.KeyUp:
		if n > 0 {
			if d.Cursor > 0 {
				d.Cursor--
			} else {
				d.Cursor = n - 1
			}
			d.TrajOff = 0 // new step → detail back to top
		}
		return m, nil
	case tea.KeyDown:
		if n > 0 {
			if d.Cursor < n-1 {
				d.Cursor++
			} else {
				d.Cursor = 0
			}
			d.TrajOff = 0 // new step → detail back to top
		}
		return m, nil
	case tea.KeyLeft, tea.KeyRight:
		return m, nil
	case tea.KeyPgUp, tea.KeyPgDown:
		if d.Kind == "trajectory" {
			m.trajPage(d, km.Type == tea.KeyPgDown)
		} else if d.Kind == "notification" {
			m.notificationPage(d, km.Type == tea.KeyPgDown)
		}
		return m, nil
	case tea.KeyCtrlC:
		// Dialog capture runs before the global ^C quit arm, so without an
		// explicit case here a full-height plugin picker had no way out:
		// ^C fell through to the rune/junk tail and did nothing.
		return m.dismissDialog(d)
	case tea.KeyBackspace:
		if (filterableDialog(d) || d.Kind == "secret" || d.Kind == "rename" || d.Kind == "input") && d.Filter != "" {
			r := []rune(d.Filter) // rune-wise: byte trim corrupts Vietnamese
			d.Filter = string(r[:len(r)-1])
			d.Reindex()
			m.applyPopupH() // unwrapped lines give rows back to the chat
			return m, nil
		}
		if d.Kind == "sessions" {
			return m.DeleteResumeSession(d) // ⌫ on empty filter deletes (login parity)
		}
		return m, nil
	case tea.KeyDelete:
		if d.Kind == "sessions" {
			return m.DeleteResumeSession(d)
		}
		return m, nil
	case tea.KeyCtrlD:
		if d.Kind == "sessions" {
			return m.DeleteResumeSession(d)
		}
		return m, nil
	case tea.KeyCtrlV:
		if d.Kind == "secret" || d.Kind == "input" {
			return m, m.pasteCmd(true) // paste into the dialog buffer
		}
		return m, nil
	case tea.KeyCtrlY:
		// Copies the selected row and leaves the dialog open. Must sit
		// above the rune tail: every unmodified rune is filter text, so
		// Ctrl+Y is the only shape this can take.
		if dialogCopyable(d) {
			return m, m.copyDialogSelection(d)
		}
		return m, nil
	case tea.KeyEsc:
		return m.dismissDialog(d)
	case tea.KeyTab:
		if d.Kind == "sessions" {
			return m, m.ReloadResumeScope(d) // pi: Tab toggles Current/All
		}
		return m, nil
	case tea.KeyEnter:
		return m.confirmDialog(d)
	}
	if km.Type == tea.KeySpace {
		// space arrives as its own key (not Runes): typing contexts take
		// it literally, option lists keep ignoring it.
		if filterableDialog(d) {
			d.Filter += " "
			d.Reindex()
			return m, nil
		}
		if d.Kind == "secret" || d.Kind == "rename" || d.Kind == "input" {
			d.Filter += " "
			m.applyPopupH() // long input wraps: keep the winH budget
			return m, nil
		}
	}
	if km.Type == tea.KeyRunes {
		if filterableDialog(d) {
			// type to filter the picker
			d.Filter += km.String()
			d.Reindex()
			return m, nil
		}
		if d.Kind == "secret" || d.Kind == "rename" || d.Kind == "input" {
			d.Filter += km.String()
			m.applyPopupH() // long input wraps: keep the winH budget
			return m, nil
		}
		s := strings.ToLower(km.String())
		// y/n are confirm-only. Scoped to d.Method (not d.Kind) so they
		// never fire on a *select* — the old `d.Kind == "ui"` guard
		// answered a select with its last option, silently committing a
		// choice the user never looked at. Runes never reach here for a
		// select (filterableDialog), so this is belt-and-braces.
		if d.Method == "confirm" && s == "y" {
			m.answerDialog(d, 0)
			return m, nil
		}
		if d.Method == "confirm" && s == "n" {
			m.answerDialog(d, len(d.Options)-1)
			return m, nil
		}
	}
	return m, nil
}

// updateModelDialog navigates the two-pane model picker: left = providers,
// right = their models. ↑↓ moves in the focused pane, ←/→/Tab switches
// pane, typing filters, Enter on the left opens the right, Enter confirms.
func (m Model) updateModelDialog(km tea.KeyMsg, d *Dialog) (tea.Model, tea.Cmd) {
	n := len(d.FIdx)
	switch km.Type {
	case tea.KeyCtrlT:
		// quick probe of the highlighted model (throwaway pi subprocess,
		// result arrives as ModelProbeMsg; the picker stays open).
		// The details column shows "calling…" while it runs — no status
		// line churn, the footer already lists the keys.
		if prov, id, label := d.modelProbeTarget(); prov != "" {
			if m.Probes == nil {
				m.Probes = map[string]ModelProbe{}
			}
			m.Probes[probeKey(prov, id)] = ModelProbe{Pending: true}
			m.Refresh()
			return m, m.probeModelCmd(prov, id, label)
		}
		return m, nil
	case tea.KeyUp:
		if d.ProvFocus {
			if len(d.Provs) > 0 {
				if d.ProvCursor > 0 {
					d.ProvCursor--
				} else {
					d.ProvCursor = len(d.Provs) - 1
				}
				d.Reindex()
				d.Cursor = 0
			}
		} else if n > 0 {
			if d.Cursor > 0 {
				d.Cursor--
			} else {
				d.Cursor = n - 1
			}
		}
		return m, nil
	case tea.KeyDown:
		if d.ProvFocus {
			if len(d.Provs) > 0 {
				if d.ProvCursor < len(d.Provs)-1 {
					d.ProvCursor++
				} else {
					d.ProvCursor = 0
				}
				d.Reindex()
				d.Cursor = 0
			}
		} else if n > 0 {
			if d.Cursor < n-1 {
				d.Cursor++
			} else {
				d.Cursor = 0
			}
		}
		return m, nil
	case tea.KeyLeft:
		if !d.ProvFocus {
			d.ProvFocus = true
			d.Reindex()
			d.Cursor = 0
		}
		return m, nil
	case tea.KeyRight:
		if d.ProvFocus {
			d.ProvFocus = false
			d.Reindex()
			d.Cursor = 0
		}
		return m, nil
	case tea.KeyBackspace:
		if d.Filter != "" {
			r := []rune(d.Filter)
			d.Filter = string(r[:len(r)-1])
			d.Reindex()
		}
		return m, nil
	case tea.KeyCtrlV:
		return m, nil
	case tea.KeyEsc:
		return m.dismissDialog(d)
	case tea.KeyTab:
		d.ProvFocus = !d.ProvFocus
		d.Reindex()
		d.Cursor = 0
		return m, nil
	case tea.KeyCtrlL:
		// jump straight to provider login
		m.Dialogs = m.Dialogs[1:]
		m.Refresh()
		return m, m.RunBuiltin("login", "")
	case tea.KeyCtrlF:
		// star/unstar the highlighted model (stays in the picker)
		if d.Cursor >= 0 && d.Cursor < len(d.FIdx) {
			ri := d.FIdx[d.Cursor]
			m.toggleFav(d, ri)
			d.Reindex()
			for i, v := range d.FIdx { // cursor follows the toggled model
				if v == ri {
					d.Cursor = i
					break
				}
			}
			m.Refresh()
		}
		return m, nil
	case tea.KeyEnter:
		if d.ProvFocus {
			d.ProvFocus = false
			d.Reindex()
			d.Cursor = 0
			return m, nil
		}
		return m.confirmDialog(d)
	}
	if km.Type == tea.KeyRunes {
		d.Filter += km.String()
		d.Reindex()
		// filter scope follows the focused pane (providers = global,
		// models = scoped), so typing stays where the user is.
		d.Cursor = 0
		return m, nil
	}
	return m, nil
}

// updateSettingsDialog navigates the two-pane /settings picker: left =
// groups, right = the selected group's rows. ↑↓ moves in the focused
// pane, ←/→/Tab switches pane, typing filters (left = global, right =
// scoped to the group), Enter on the left dives right, Enter on the
// right changes the value (confirm lives in src/builtin).
func (m Model) updateSettingsDialog(km tea.KeyMsg, d *Dialog) (tea.Model, tea.Cmd) {
	switch km.Type {
	case tea.KeyUp, tea.KeyDown:
		down := km.Type == tea.KeyDown
		if d.ProvFocus {
			if n := len(d.Provs); n > 0 {
				if down {
					d.ProvCursor = (d.ProvCursor + 1) % n
				} else {
					d.ProvCursor = (d.ProvCursor - 1 + n) % n
				}
				d.Reindex()
				d.Cursor = 0
			}
		} else if n := len(d.FIdx); n > 0 {
			if down {
				d.Cursor = (d.Cursor + 1) % n
			} else {
				d.Cursor = (d.Cursor - 1 + n) % n
			}
		}
		return m, nil
	case tea.KeyLeft:
		if !d.ProvFocus {
			d.ProvFocus = true
			d.Reindex()
			d.Cursor = 0
		}
		return m, nil
	case tea.KeyRight:
		if d.ProvFocus {
			d.ProvFocus = false
			d.Reindex()
			d.Cursor = 0
		}
		return m, nil
	case tea.KeyTab:
		d.ProvFocus = !d.ProvFocus
		d.Reindex()
		d.Cursor = 0
		return m, nil
	case tea.KeyBackspace:
		if d.Filter != "" {
			r := []rune(d.Filter) // rune-wise: byte trim corrupts Vietnamese
			d.Filter = string(r[:len(r)-1])
			d.Reindex()
			d.Cursor = 0
		}
		return m, nil
	case tea.KeyEsc:
		return m.dismissDialog(d)
	case tea.KeyEnter:
		if d.ProvFocus {
			d.ProvFocus = false
			d.Reindex()
			d.Cursor = 0
			return m, nil
		}
		return m.confirmDialog(d)
	}
	if km.Type == tea.KeySpace {
		d.Filter += " "
		d.Reindex()
		d.Cursor = 0
		return m, nil
	}
	if km.Type == tea.KeyRunes {
		d.Filter += km.String()
		d.Reindex()
		d.Cursor = 0
		return m, nil
	}
	return m, nil
}

// uniqueGroups collects section names in first-appearance order, with an
// "All" entry on top that never scopes (model-picker parity).
func uniqueGroups(cats []string) []string {
	seen := map[string]bool{}
	out := []string{"All"}
	for _, c := range cats {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// confirmDialog handles Enter per dialog kind.

func (m Model) confirmDialog(d *Dialog) (tea.Model, tea.Cmd) {
	if d.Kind == "ui" || d.Kind == "askUser" {
		if len(d.FIdx) == 0 {
			return m, nil
		}
		choice := d.FIdx[d.Cursor]
		// /tasks → Settings can't cross RPC (pi stubs ui.custom as a
		// no-op, so answering it would just bounce back to the menu):
		// answer cancelled so the extension menu exits cleanly, and open
		// the native Tasks tab instead.
		if tasksSettingsJump(d, choice) {
			m.answerDialog(d, -1)
			m.openTasksSettings()
			m.Refresh()
			return m, nil
		}
		m.answerDialog(d, choice)
		return m, nil
	}
	if d.Kind == "secret" {
		// input dialog: no Options/FIdx, Enter saves the typed key
		if fn, ok := m.confirm["secret"]; ok {
			return fn(&m, d, 0)
		}
		return m, nil
	}
	if d.Kind == "rename" {
		// rename pops itself (login stays underneath) and saves via msg
		// so the pipeline works even with the picker open. The keystore
		// write is blocking file I/O, so it runs in the Cmd and reports
		// back with the same message.
		name := strings.TrimSpace(d.Filter)
		prov, env, idx, oauth := d.LoginProvider, d.LoginEnv, d.RenameIdx, d.RenameOAuth
		keyPath := m.KeyPath
		m.Dialogs = m.Dialogs[1:]
		m.drainQueuedDialogs()
		m.Refresh()
		return m, func() tea.Msg {
			msg := RenameKeyMsg{Provider: prov, Env: env, Idx: idx, Name: name}
			if oauth {
				msg.Err = pirpc.RenameOAuth(keyPath, prov, idx, name)
				return msg
			}
			msg.Err = pirpc.RenameKey(keyPath, env, idx, name)
			return msg
		}
	}
	if d.Kind == "input" {
		// free-text prompt (ui.input / ui.editor): Enter submits the typed
		// value (even empty — the extension treats empty as back/cancel).
		m.answerInput(d, false)
		return m, nil
	}
	if d.Kind == suggestAddKind {
		// Ctrl+F's prompt: the typed name joins the ★ list in prefs.json
		// and the hub rows rebuild underneath (empty = cancel).
		name := strings.TrimSpace(d.Filter)
		m.Dialogs = m.Dialogs[1:]
		if name != "" {
			m.AddSuggestPlugin(name) // saves prefs + mirrors the list
		}
		m.reloadHubRows("") // the ★ rows must see the new pick
		m.Refresh()
		return m, nil
	}
	if d.Kind == McpAddKind {
		// The /mcp add form: the typed buffer is the whole input, so
		// Enter hands it to the verb and pops back to the list, which
		// then re-reads itself when the write reports back. An empty
		// buffer is not a submit — the user opened the form and simply
		// has not typed yet, so the form stays open rather than
		// vanishing on the way to a usage notice.
		line := strings.TrimSpace(d.Filter)
		if line == "" {
			return m, nil
		}
		m.Dialogs = m.Dialogs[1:]
		m.drainQueuedDialogs()
		m.Refresh()
		if fn, ok := m.confirm[McpAddKind]; ok {
			return fn(&m, d, 0)
		}
		return m, nil
	}
	if len(d.FIdx) == 0 {
		return m, nil
	}
	ri := d.FIdx[d.Cursor]
	if d.Kind == shellListKind {
		m.Dialogs = append([]*Dialog{{Kind: shellDetailKind, shellDetail: &d.shellChoices[ri]}}, m.Dialogs...)
		return m, nil
	}
	if fn, ok := m.confirm[d.Kind]; ok {
		before := len(m.Dialogs)
		nm, cmd := fn(&m, d, ri)
		// A picker just closed mid-turn: re-check get_state so a settle
		// swallowed behind it can't stick the pet on Working....
		if um, ok := nm.(Model); ok && len(um.Dialogs) < before && um.thinking {
			if rc := um.ReconcileTurnCmd(); rc != nil {
				return um, tea.Batch(cmd, rc)
			}
		}
		return nm, cmd
	}
	return m, nil
}

// CloseAllDialogs drops the whole dialog stack — the action menu AND the tree
// behind it, which no key can do: Esc is pi's "back to the tree with the same
// row selected" and must keep popping one at a time. It is the "close" action
// of the menu, and it still promotes a parked extension request, so an
// extension blocked on our UI is not stranded.
func (m *Model) CloseAllDialogs() {
	if len(m.Dialogs) == 0 {
		return
	}
	m.Dialogs = nil
	m.jumpBlock = -1 // the marked block belonged to the transcript behind it
	m.refreshPiTasks()
	m.drainQueuedDialogs()
	m.Refresh()
}

// answerInput replies to an extension free-text dialog (ui.input /
// ui.editor). Enter submits the typed value, Esc cancels. Either way the
// extension resumes — e.g. pi-tasks createTask advances to the description
// prompt or back to its menu.
// dismissDialog closes the top dialog the way Esc does — used by Esc and by
// the new Ctrl+C case — and promotes the next parked extension request.
func (m Model) dismissDialog(d *Dialog) (tea.Model, tea.Cmd) {
	if d.Kind == "ui" || d.Kind == "askUser" {
		m.answerDialog(d, -1)
	} else if d.Kind == "input" {
		m.answerInput(d, true)
	} else {
		m.Dialogs = m.Dialogs[1:]
		// Events stay swallowed while a dialog is open: re-sync
		// the sidebar in case task writes landed meanwhile.
		m.refreshPiTasks()
		m.drainQueuedDialogs()
		m.Refresh()
		return m, m.ReconcileTurnCmd()
	}
	m.drainQueuedDialogs()
	return m, nil
}

func (m *Model) answerInput(d *Dialog, cancelled bool) {
	m.Dialogs = m.Dialogs[1:]
	// fireUI, not m.Pi.Fire: Esc on a queued input dialog is now a routine
	// path (the drain promotes one after every close), and a nil client —
	// tests, or the window before a respawn reconnects — used to panic and
	// take the whole TUI down.
	m.fireUI(extension.TextResponse(d.ID, d.Filter, cancelled))
	m.refreshPiTasks() // /tasks-menu writes land in the store file
	m.applyPopupH()
	m.drainQueuedDialogs()
	m.Refresh()
}

// answerDialog replies to an extension permission dialog
// (response shape built by src/extension).
// Plan latch heuristic lives in ext (pi-extension domain, no plan flag in
// get_state); this stays the thin MVC controller.
func (m *Model) answerDialog(d *Dialog, choice int) {
	if (d.Kind == "ui" || d.Kind == "askUser") && choice >= 0 && choice < len(d.Options) {
		if v, ok := ext.ShouldLatchPlan(d.Options[choice]); ok {
			m.planOn = v
		}
	}
	m.Dialogs = m.Dialogs[1:]
	m.fireUI(extension.Response(d.ID, d.Method, choice, d.Options))
	// 'Clear all' in the extension menu answers this very dialog and emits
	// no tool result, so the store file is the only signal. Re-sync here or
	// the sidebar Todos panel and the above-editor widget keep the old list.
	m.refreshPiTasks()
	m.applyPopupH()
	m.drainQueuedDialogs()
	m.Refresh()
}

// normProv labels an empty provider for the left pane.
func normProv(p string) string {
	if strings.TrimSpace(p) == "" {
		return "other"
	}
	return p
}

// providerAt safely reads the parallel provider per model option.
func providerAt(provs []string, i int) string {
	if i < 0 || i >= len(provs) {
		return ""
	}
	return provs[i]
}

// buildProvs collects the left pane: "All" + unique sorted providers from
// the model list plus every loginable provider (even with no models yet).
func buildProvs(providers []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = normProv(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range providers {
		add(p)
	}
	for _, p := range pirpc.ProviderEnvsAll() {
		add(p.Provider)
	}
	sort.Strings(out)
	return append([]string{"All"}, out...)
}

// sortProvsConn floats connected providers above the rest (after "All"),
// keeping alphabetical order inside each group.
func sortProvsConn(provs []string, conn map[string]bool) {
	if len(provs) < 2 {
		return
	}
	sort.SliceStable(provs[1:], func(i, j int) bool {
		return conn[provs[1+i]] && !conn[provs[1+j]]
	})
}

// provConn marks connected providers: listed models, a saved keystore key,
// a preset env var, or a pi auth entry (api_key or OAuth). Unknown ids
// (no env mapping) prove via models or pi auth.
func provConn(keyPath string, providers []string) map[string]bool {
	inModels := map[string]bool{}
	for _, p := range providers {
		inModels[normProv(p)] = true
	}
	keys := pirpc.LoadKeys(keyPath)
	piAuth := map[string]bool{}
	for _, e := range pirpc.ListPiAuth() {
		piAuth[e.Provider] = true
	}
	out := map[string]bool{}
	for _, prov := range buildProvs(providers) {
		if prov == "All" {
			continue
		}
		if inModels[prov] {
			out[prov] = true
			continue
		}
		if piAuth[prov] {
			out[prov] = true
			continue
		}
		if env := pirpc.LookupEnv(prov); env != "" {
			_, hasKey := keys[env]
			out[prov] = hasKey || os.Getenv(env) != ""
		}
	}
	return out
}

// selProv is the provider filter for the right pane ("" = All).
func (d *Dialog) selProv() string {
	if d.Kind != "model" || len(d.Provs) == 0 {
		return ""
	}
	if d.ProvCursor < 0 || d.ProvCursor >= len(d.Provs) {
		return ""
	}
	if d.Provs[d.ProvCursor] == "All" {
		return ""
	}
	return d.Provs[d.ProvCursor]
}

// descSearchable reports whether the filter should also be matched
// against the row descriptions. Every picker has always done so, and
// keeps it; the /mcp list is the exception, because a server's
// description carries its state ("connected · 12 tools · codemode"),
// so matching it by default would make a one-letter filter match half
// the list. Its `?` key (d.SearchDesc) turns it back on.
func (d *Dialog) descSearchable() bool {
	return d.Kind != "mcp" || d.SearchDesc
}

// reindex recomputes the visible list from Filter.
// Scope follows the focused pane: on the providers pane a non-empty
// Filter searches globally across all providers (the provider id itself
// is also matchable so typing "anthropic" finds its models); on the
// models pane the filter stays scoped to the selected provider. With an
// empty Filter the right pane previews the cursor provider's models.
// Login dialogs filter providers into PIdx (right pane is keys, unfiltered).
func (d *Dialog) Reindex() {
	if d.Kind == "login" {
		d.PIdx = d.PIdx[:0]
		f := strings.ToLower(strings.TrimSpace(d.Filter))
		for i, prov := range d.Provs {
			if f == "" {
				d.PIdx = append(d.PIdx, i)
				continue
			}
			label, env := pirpc.ProviderLabel(prov), pirpc.LookupEnv(prov)
			if strings.Contains(strings.ToLower(prov), f) ||
				strings.Contains(strings.ToLower(label), f) ||
				strings.Contains(strings.ToLower(env), f) {
				d.PIdx = append(d.PIdx, i)
			}
		}
		if d.ProvCursor >= len(d.PIdx) {
			d.ProvCursor = 0
		}
		return
	}
	d.FIdx = d.FIdx[:0]
	f := strings.ToLower(d.Filter)
	if d.Kind == "pconfig" && d.CurPsec() == PsecMarket {
		// Marketplace search runs against npm: m.Market already IS the
		// result set for the filter, so re-filtering it locally would
		// only hide packages the registry ranked for us.
		for i := range d.Options {
			d.FIdx = append(d.FIdx, i)
		}
		if d.Cursor >= len(d.FIdx) {
			d.Cursor = 0
		}
		return
	}
	prov := d.selProv()
	if d.Kind == "settings" && len(d.Provs) > 0 {
		// two-pane groups: empty filter (or typing on the right) scopes
		// to the selected group; typing on the left searches globally.
		// "All" never scopes (like the model picker's All providers).
		if f == "" || !d.ProvFocus {
			if d.ProvCursor >= 0 && d.ProvCursor < len(d.Provs) {
				prov = d.Provs[d.ProvCursor]
				if prov == "All" {
					prov = ""
				}
			}
		}
	} else if f != "" && d.ProvFocus {
		prov = ""
	}
	for i := range d.Options {
		if prov != "" && normProv(providerAt(d.Providers, i)) != prov {
			continue
		}
		// The provider haystack only applies to pickers that actually carry
		// one: normProv("") is "other", so a pet/theme/notification option
		// would otherwise match any filter containing an "o" (e.g. "owl")
		// and the list would never narrow.
		provHay := ""
		if len(d.Providers) > 0 {
			provHay = strings.ToLower(normProv(providerAt(d.Providers, i)))
		}
		// /mcp searches NAMES by default and the row descriptions only
		// when ? is on (d.SearchDesc): a server's description carries its
		// state, so always matching it would make one "n" select every
		// "connected" server. Every other picker keeps matching both, as
		// before — the toggle is scoped to the kind that advertises it.
		descHay := strings.ToLower(DescOf(d, i))
		if f == "" || strings.Contains(strings.ToLower(d.Options[i]), f) ||
			(d.descSearchable() && strings.Contains(descHay, f)) ||
			strings.Contains(provHay, f) ||
			strings.Contains(d.specHay(i), f) {
			d.FIdx = append(d.FIdx, i)
		}
	}
	// starred models float above the rest, stable (below keeps pi's order)
	if d.Kind == "model" && len(d.FavSet) > 0 {
		sort.SliceStable(d.FIdx, func(a, b int) bool {
			return d.isFavIdx(d.FIdx[a]) && !d.isFavIdx(d.FIdx[b])
		})
	}
	if d.Cursor >= len(d.FIdx) {
		d.Cursor = 0
	}
	d.TrajOff = 0 // re-filtered list → detail back to top (only trajectory reads it)
}

// SelLoginProv is the selected provider in the two-pane login dialog
// ("" = none). ProvCursor indexes the filtered PIdx, not raw Provs.
func (d *Dialog) SelLoginProv() string {
	if d.Kind != "login" || len(d.Provs) == 0 || len(d.PIdx) == 0 {
		return ""
	}
	if d.ProvCursor < 0 || d.ProvCursor >= len(d.PIdx) {
		return ""
	}
	i := d.PIdx[d.ProvCursor]
	if i < 0 || i >= len(d.Provs) {
		return ""
	}
	return d.Provs[i]
}

// loginKeysLen is the number of key rows: Payload holds raw keys for key
// rows and "" for action rows, so it stays correct with dynamic actions.
func loginKeysLen(d *Dialog) int {
	n := 0
	for _, p := range d.Payload {
		if p != "" {
			n++
		}
	}
	return n
}

// oauthDesc renders an OAuth state for display ("OAuth · acct · exp").
func oauthDesc(exp int64, acct string) string {
	s := "OAuth"
	if acct != "" {
		if r := []rune(acct); len(r) > 12 {
			acct = string(r[:12]) + "…"
		}
		s += " · " + acct
	}
	if exp > 0 {
		s += " · exp " + pirpc.FormatAdded(exp/1000)
	}
	return s
}

// RefreshLoginKeys rebuilds the right pane for the selected provider:
// key rows (name + masked/full key + date) + dynamic actions (add when the
// provider takes API keys, OAuth guide or disconnect, reload), plus
// per-provider key counts and OAuth state. ShowKeys reveals full secrets.
func (m *Model) RefreshLoginKeys(d *Dialog) {
	if d.Kind != "login" {
		return
	}
	store := pirpc.LoadStore(m.KeyPath)
	piOAuth := map[string]bool{}
	piOAuthExp := map[string]int64{}
	piOAuthAcct := map[string]string{}
	for _, e := range pirpc.ListPiAuth() {
		if e.Type == "oauth" {
			piOAuth[e.Provider] = true
			piOAuthExp[e.Provider] = e.Expires
			piOAuthAcct[e.Provider] = e.Account
		}
	}
	if d.LoginCounts == nil {
		d.LoginCounts = map[string]int{}
	}
	for k := range d.LoginCounts {
		delete(d.LoginCounts, k)
	}
	for _, prov := range d.Provs {
		env := pirpc.LookupEnv(prov)
		if env == "" {
			continue
		}
		if e, ok := store[env]; ok && e != nil {
			d.LoginCounts[prov] = len(e.Keys)
		}
	}
	if d.OAuthConn == nil {
		d.OAuthConn = map[string]bool{}
	}
	for k := range d.OAuthConn {
		delete(d.OAuthConn, k)
	}
	for _, prov := range d.Provs {
		d.OAuthConn[prov] = piOAuth[prov]
	}
	// dots: providers with keys first is done at open; here just mark conn
	if d.ProvConn == nil {
		d.ProvConn = map[string]bool{}
	}
	for _, prov := range d.Provs {
		d.ProvConn[prov] = d.LoginCounts[prov] > 0 || piOAuth[prov]
	}
	prov := d.SelLoginProv()
	env := pirpc.LookupEnv(prov)
	d.LoginProvider, d.LoginEnv = prov, env
	d.LoginOAuth = piOAuth[prov]
	d.LoginOAuthExp, d.LoginOAuthAcct = piOAuthExp[prov], piOAuthAcct[prov]
	var items []pirpc.KeyItem
	active := -1
	if env != "" {
		if e, ok := store[env]; ok && e != nil && len(e.Keys) > 0 {
			items = e.Keys
			active = e.Active
			if active < 0 || active >= len(items) {
				active = 0
			}
		}
	}
	d.KeyActive = active
	d.Options = d.Options[:0]
	d.Payload = d.Payload[:0]
	d.Descs = d.Descs[:0]
	d.LoginActions = d.LoginActions[:0]
	for i, it := range items {
		mark := "○ "
		desc := "Enter to use"
		if i == active {
			mark = "● "
			desc = "active"
		}
		secret := pirpc.MaskKey(it.Key)
		if d.ShowKeys {
			secret = it.Key
		}
		label := mark + secret
		if strings.TrimSpace(it.Name) != "" {
			label = mark + strings.TrimSpace(it.Name) + " · " + secret
		}
		if date := pirpc.FormatAdded(it.AddedAt); date != "—" {
			desc += " · " + date
		}
		d.Options = append(d.Options, label)
		d.Payload = append(d.Payload, it.Key)
		d.Descs = append(d.Descs, desc)
	}
	accts, acctActive := pirpc.ListOAuthAccounts(m.KeyPath, prov)
	for i, a := range accts {
		mark, desc := "○ ", "Enter to use"
		if i == acctActive {
			mark, desc = "● ", "active"
		}
		label := a.Label()
		if label == "" {
			label = fmt.Sprintf("account %d", i+1)
		}
		if n := strings.TrimSpace(a.Name); n != "" && a.Account != "" {
			label = n + " · " + a.Account
		}
		d.Options = append(d.Options, mark+"OAuth · "+label)
		d.Payload = append(d.Payload, "")
		if a.Expires > 0 {
			desc += " · exp " + pirpc.FormatAdded(a.Expires/1000)
		}
		d.Descs = append(d.Descs, desc)
		d.LoginActions = append(d.LoginActions, fmt.Sprintf("acct:%d", i))
	}
	if env != "" {
		d.Options = append(d.Options, "＋ Add new key")
		d.Payload = append(d.Payload, "")
		d.Descs = append(d.Descs, "Enter to add")
		d.LoginActions = append(d.LoginActions, "add")
	}
	if info, ok := pirpc.OAuthLoginFor(prov); ok && d.LoginOAuth {
		desc := info.Label
		if desc == "" {
			desc = info.Name
		}
		d.Options = append(d.Options, "＋ Add another OAuth account")
		d.Payload = append(d.Payload, "")
		d.Descs = append(d.Descs, desc)
		d.LoginActions = append(d.LoginActions, "oauth")
	}
	if d.LoginOAuth {
		d.Options = append(d.Options, "⊗ Disconnect ("+oauthDesc(d.LoginOAuthExp, d.LoginOAuthAcct)+")")
		d.Payload = append(d.Payload, "")
		d.Descs = append(d.Descs, "logout "+prov+" in pi too")
		d.LoginActions = append(d.LoginActions, "disconnect")
	} else if info, ok := pirpc.OAuthLoginFor(prov); ok {
		desc := info.Label
		if desc == "" {
			desc = info.Name
		}
		d.Options = append(d.Options, "⇢ Sign in with subscription (OAuth)")
		d.Payload = append(d.Payload, "")
		d.Descs = append(d.Descs, desc)
		d.LoginActions = append(d.LoginActions, "oauth")
	}
	d.Options = append(d.Options, "↻ Reload models")
	d.Payload = append(d.Payload, "")
	d.Descs = append(d.Descs, "refresh model list")
	d.LoginActions = append(d.LoginActions, "reload")
	if d.KeyCursor >= len(d.Options) {
		d.KeyCursor = 0
	}
	if d.KeyCursor < 0 {
		d.KeyCursor = 0
	}
}

// updateLoginDialog navigates the two-pane /login picker: left = providers,
// right = saved keys + actions. ↑↓ moves in the focused pane, ←/→/Tab
// switches pane, typing filters providers (left pane), Enter uses/adds,
// ⌫ deletes a key, s shows/hides secrets, r renames. Everything stays on
// /login: mutations reconnect pi behind the open picker.
func (m Model) updateLoginDialog(km tea.KeyMsg, d *Dialog) (tea.Model, tea.Cmd) {
	switch km.Type {
	case tea.KeyUp:
		if d.ProvFocus {
			if len(d.PIdx) > 0 {
				if d.ProvCursor > 0 {
					d.ProvCursor--
				} else {
					d.ProvCursor = len(d.PIdx) - 1
				}
				m.RefreshLoginKeys(d)
				d.KeyCursor = 0
			}
		} else if len(d.Options) > 0 {
			if d.KeyCursor > 0 {
				d.KeyCursor--
			} else {
				d.KeyCursor = len(d.Options) - 1
			}
		}
		return m, nil
	case tea.KeyDown:
		if d.ProvFocus {
			if len(d.PIdx) > 0 {
				if d.ProvCursor < len(d.PIdx)-1 {
					d.ProvCursor++
				} else {
					d.ProvCursor = 0
				}
				m.RefreshLoginKeys(d)
				d.KeyCursor = 0
			}
		} else if len(d.Options) > 0 {
			if d.KeyCursor < len(d.Options)-1 {
				d.KeyCursor++
			} else {
				d.KeyCursor = 0
			}
		}
		return m, nil
	case tea.KeyLeft:
		d.ProvFocus = true
		return m, nil
	case tea.KeyRight:
		d.ProvFocus = false
		return m, nil
	case tea.KeyTab:
		d.ProvFocus = !d.ProvFocus
		return m, nil
	case tea.KeyBackspace:
		if d.Filter != "" {
			d.Filter = d.Filter[:len(d.Filter)-1]
			d.Reindex()
			d.ProvCursor = 0
			d.ProvFocus = true
			m.RefreshLoginKeys(d)
			d.KeyCursor = 0
			return m, nil
		}
		if d.ProvFocus {
			return m, nil
		}
		return m.deleteLoginKey(d)
	case tea.KeyDelete:
		if !d.ProvFocus {
			return m.deleteLoginKey(d)
		}
		return m, nil
	case tea.KeyEsc:
		m.Dialogs = m.Dialogs[1:]
		m.refreshPiTasks()
		m.Refresh()
		return m, m.ReconcileTurnCmd()
	case tea.KeyCtrlL:
		return m, nil
	case tea.KeyCtrlP:
		// jump straight to the model picker (mirror of ^L in /model;
		// ^M is Enter's keycode so it can't be used — ^P already means
		// model outside dialogs)
		m.Dialogs = m.Dialogs[1:]
		m.Refresh()
		return m, m.RunBuiltin("model", "")
	case tea.KeyCtrlS:
		// show/hide shortcut works from either pane
		d.ShowKeys = !d.ShowKeys
		m.RefreshLoginKeys(d)
		m.Refresh()
		return m, nil
	case tea.KeyEnter:
		if d.ProvFocus {
			d.ProvFocus = false
			return m, nil
		}
		return m.confirmLoginKey(d)
	}
	if km.Type == tea.KeyRunes {
		// Right-pane shortcuts (filter only on the left pane so s/r don't
		// get eaten by search while managing keys).
		if !d.ProvFocus {
			s := km.String()
			nk := loginKeysLen(d)
			onKey := d.KeyCursor >= 0 && d.KeyCursor < nk
			switch strings.ToLower(s) {
			case "s", " ":
				d.ShowKeys = !d.ShowKeys
				m.RefreshLoginKeys(d)
				m.Refresh()
				return m, nil
			case "r":
				if onKey {
					return m.openRenameDialog(d)
				}
				if ai := d.KeyCursor - nk; ai >= 0 && ai < len(d.LoginActions) {
					if idx, ok := acctIdx(d.LoginActions[ai]); ok {
						return m.openOAuthRename(d, idx)
					}
				}
			}
			// other runes fall through to provider filtering below
		}
		d.Filter += km.String()
		d.Reindex()
		d.ProvCursor = 0
		d.ProvFocus = true
		m.RefreshLoginKeys(d)
		d.KeyCursor = 0
		return m, nil
	}
	return m, nil
}

// openRenameDialog pushes a name prompt on top of /login (login stays at
// [1] so Enter/Esc returns to it, never to the main screen). The keystore
// read that prefills it runs off the event loop, so the prompt is pushed
// from the LoginRenameOpenMsg handler.
func (m Model) openRenameDialog(d *Dialog) (tea.Model, tea.Cmd) {
	nk := loginKeysLen(d)
	if d.KeyCursor < 0 || d.KeyCursor >= nk {
		return m, nil
	}
	prov, env, idx := d.LoginProvider, d.LoginEnv, d.KeyCursor
	keyPath := m.KeyPath
	return m, func() tea.Msg {
		items, _ := pirpc.ListKeyItems(keyPath, env)
		return LoginRenameOpenMsg{Provider: prov, Env: env, Items: items, Idx: idx}
	}
}

// confirmLoginKey runs Enter on the right pane: use a key, add one, guide
// OAuth, or reload models. Everything stays on /login: the picker refreshes
// in place while pi reconnects behind it.
func (m Model) confirmLoginKey(d *Dialog) (tea.Model, tea.Cmd) {
	nk := loginKeysLen(d)
	if d.KeyCursor < nk {
		prov, env, idx := d.LoginProvider, d.LoginEnv, d.KeyCursor
		keyPath := m.KeyPath
		// Keystore read, activation and the push to pi are blocking file
		// I/O: all of it runs in the Cmd, so the notice's key is the one
		// that was actually made active.
		return m, func() tea.Msg {
			keys, _ := pirpc.ListKeys(keyPath, env)
			masked := ""
			if idx >= 0 && idx < len(keys) {
				masked = pirpc.MaskKey(keys[idx])
			}
			_ = pirpc.SetActive(keyPath, env, idx)
			// Selecting a key pushes it to pi (auth.json wins over env).
			pirpc.PushActiveFor(keyPath, prov, env)
			return LoginSwitchMsg{Prov: prov, Masked: masked, D: d}
		}
	}
	ai := d.KeyCursor - nk
	if ai < 0 || ai >= len(d.LoginActions) {
		return m, nil
	}
	if d.LoginActions[ai] == "add" { // secret on top, login stays underneath
		prov, env := d.LoginProvider, d.LoginEnv
		if prov == "" || env == "" {
			return m, nil
		}
		s := &Dialog{Kind: "secret", Title: "API key — " + prov,
			Message:       "Save to " + env + " (pitago keystore 0600 + pi auth.json). New key becomes active; pi reconnects, picker stays open.",
			LoginProvider: prov, LoginEnv: env}
		m.Dialogs = append([]*Dialog{s}, m.Dialogs...)
		m.Refresh()
		return m, nil
	}
	return m.loginAction(d, ai)
}

// loginAction runs one trailing action row by kind (see RefreshLoginKeys).
// Everything stays on /login.
func (m Model) loginAction(d *Dialog, ai int) (tea.Model, tea.Cmd) {
	if ai < 0 || ai >= len(d.LoginActions) {
		return m, nil
	}
	switch d.LoginActions[ai] {
	case "add":
		return m, nil // unreachable: add is handled in confirmLoginKey
	case "oauth", "guide":
		return m, m.OpenOAuthFlow(d.LoginProvider)
	case "disconnect":
		return m.disconnectOAuth(d)
	default:
		if idx, ok := acctIdx(d.LoginActions[ai]); ok {
			return m.switchOAuthAcct(d, idx)
		} // reload models — stay open, re-import pi first
		// SyncFromPi + the authState mirror are blocking file I/O; they run
		// off the event loop and land as LoginReloadMsg, which then refreshes
		// the picker and re-counts models in the original order.
		keyPath, authPath := m.KeyPath, m.authPath()
		return m, func() tea.Msg {
			pirpc.SyncFromPi(keyPath)
			pirpc.SyncAuthStateFromPi(authPath)
			return LoginReloadMsg{D: d}
		}
	}
}

// openOAuthRename prefills the rename prompt with the account's label.
func (m Model) openOAuthRename(d *Dialog, idx int) (tea.Model, tea.Cmd) {
	prov, keyPath := d.LoginProvider, m.KeyPath
	return m, func() tea.Msg {
		name := ""
		if accts, _ := pirpc.ListOAuthAccounts(keyPath, prov); idx >= 0 && idx < len(accts) {
			name = strings.TrimSpace(accts[idx].Name)
		}
		return LoginRenameOpenMsg{Provider: prov, Idx: idx, OAuth: true, Name: name}
	}
}

// acctIdx parses an "acct:N" login action row.
func acctIdx(action string) (int, bool) {
	if !strings.HasPrefix(action, "acct:") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(action, "acct:"))
	return n, err == nil
}

// switchOAuthAcct activates saved OAuth account idx (pi follows; respawn
// applies it). Blocking file I/O, so it runs off the event loop.
func (m Model) switchOAuthAcct(d *Dialog, idx int) (tea.Model, tea.Cmd) {
	prov, keyPath := d.LoginProvider, m.KeyPath
	return m, func() tea.Msg {
		_ = pirpc.SwitchOAuth(keyPath, prov, idx)
		label := ""
		if accts, _ := pirpc.ListOAuthAccounts(keyPath, prov); idx >= 0 && idx < len(accts) {
			label = accts[idx].Label()
		}
		if label == "" {
			label = fmt.Sprintf("#%d", idx+1)
		}
		return LoginSwitchMsg{Prov: prov, Acct: label, D: d}
	}
}

// deleteOAuthAcct removes saved OAuth account idx (the active one falls back
// to the next account, or logs pi out when it was the last).
func (m Model) deleteOAuthAcct(d *Dialog, idx int) (tea.Model, tea.Cmd) {
	prov, keyPath := d.LoginProvider, m.KeyPath
	return m, func() tea.Msg {
		_ = pirpc.DeleteOAuthAt(keyPath, prov, idx)
		return OAuthGoneMsg{Prov: prov, D: d}
	}
}

// disconnectOAuth logs a provider out of its pi subscription: drops pi's
// OAuth entry + pitago's mirror, stays on /login, reconnects behind it.
// The teardown is blocking file I/O, so it runs off the event loop and lands
// as OAuthGoneMsg (which refreshes the keys, then respawns).
func (m Model) disconnectOAuth(d *Dialog) (tea.Model, tea.Cmd) {
	prov := d.LoginProvider
	if prov == "" || !d.LoginOAuth {
		return m, nil
	}
	authPath, keyPath := m.authPath(), m.KeyPath
	return m, func() tea.Msg {
		_ = pirpc.DropActiveOAuth(keyPath, prov)
		pirpc.ForgetAuthState(authPath, prov)
		pirpc.SyncAuthStateFromPi(authPath)
		return OAuthGoneMsg{Prov: prov, D: d}
	}
}

// authPath returns pitago's pi-login mirror path ("" when unconfigured).
func (m Model) authPath() string {
	if m.AuthPath != "" {
		return m.AuthPath
	}
	return pirpc.AuthStatePath()
}

// deleteLoginKey removes the selected key (⌫ with empty filter). Both
// active and inactive deletes stay on /login; deleting the active one
// reconnects pi behind the picker so the credential drops immediately.
// ⌫ on the Disconnect action logs the OAuth subscription out too.
func (m Model) deleteLoginKey(d *Dialog) (tea.Model, tea.Cmd) {
	nk := loginKeysLen(d)
	if d.KeyCursor < 0 {
		return m, nil
	}
	if d.KeyCursor >= nk {
		if ai := d.KeyCursor - nk; ai >= 0 && ai < len(d.LoginActions) {
			if d.LoginActions[ai] == "disconnect" {
				return m.disconnectOAuth(d)
			}
			if idx, ok := acctIdx(d.LoginActions[ai]); ok {
				return m.deleteOAuthAcct(d, idx)
			}
		}
		return m, nil
	}
	prov, env := d.LoginProvider, d.LoginEnv
	idx := d.KeyCursor
	isActive := idx == d.KeyActive
	keyPath := m.KeyPath
	// Delete + push + re-read all run in one Cmd: the trailing read must
	// never observe a keystore whose write is still in flight, since its
	// result decides the notice.
	if !isActive {
		return m, func() tea.Msg {
			_ = pirpc.DeleteKeyAt(keyPath, env, idx)
			return LoginDeleteMsg{Prov: prov, D: d}
		}
	}
	return m, func() tea.Msg {
		keysBefore, _ := pirpc.ListKeys(keyPath, env)
		masked := ""
		if idx >= 0 && idx < len(keysBefore) {
			masked = pirpc.MaskKey(keysBefore[idx])
		}
		_ = pirpc.DeleteKeyAt(keyPath, env, idx)
		// Keep pi in sync: last key removes pi's entry, otherwise pi follows
		// the new active key.
		pirpc.PushActiveFor(keyPath, prov, env)
		keys, _ := pirpc.ListKeys(keyPath, env)
		return LoginDeleteMsg{Prov: prov, Masked: masked, Left: keys, Active: true, D: d}
	}
}

// pollCmds periodically reloads pi commands (auto-detects new ones).
func (m Model) pollCmds() tea.Cmd {
	return tea.Tick(45*time.Second, func(time.Time) tea.Msg {
		cmds, err := m.Pi.GetCommands()
		return CmdsRefreshMsg{Cmds: cmds, Err: err}
	})
}

func (m Model) fetchCmdsOnce() tea.Cmd {
	return func() tea.Msg {
		cmds, err := m.Pi.GetCommands()
		return CmdsRefreshMsg{Cmds: cmds, Err: err}
	}
}

// cmdSig is the command-list signature used to detect changes.
func cmdSig(cmds []pirpc.RepoCommand) string {
	parts := make([]string, 0, len(cmds))
	for _, c := range cmds {
		parts = append(parts, c.Source+"/"+c.Name)
	}
	return strings.Join(parts, "\n")
}
