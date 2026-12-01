package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"pitago/src/components/textarea"
	tea "pitago/src/tui/ev"
	"pitago/src/tui/viewport"

	"pitago/src/components/chat"
	"pitago/src/components/favorite"
	"pitago/src/components/mention"
	"pitago/src/components/palette"
	"pitago/src/components/pet"
	"pitago/src/components/recent"
	terminal_image "pitago/src/components/terminal_image"
	"pitago/src/components/theme"
	"pitago/src/live"
	"pitago/src/pirpc"
	"pitago/src/pitago"
)

// Block is one rendered unit in the chat column (see components/chat).
type Block = chat.Block

// Dialog is a modal: extension permission prompt or native picker/settings.

type Dialog struct {
	ID                string
	Method            string // select | confirm (extension UI)
	Kind              string // "ui" | "model" | "thinking" | "settings" | "pconfig" | "login" | "loginDone" | "secret" | "rename" | "sessions" | ...
	Title             string
	Message           string
	Options           []string
	Descs             []string
	Providers         []string              // model picker: parallel provider per option
	Models            []pirpc.ModelInfo     // model picker: full specs parallel to Options
	Provs             []string              // model picker: left pane (unique providers, [0]="All")
	ProvConn          map[string]bool       // model picker: connected providers (green dot)
	ProvCursor        int                   // model picker: left-pane cursor
	ProvFocus         bool                  // model picker: true = providers focused
	BgFocus           bool                  // hub Theme section: the background column has focus (not the palettes)
	PalRow, BgRow     int                   // hub Theme section: last row per column (-1 = not visited yet); d.Cursor is shared
	PsecIDs           []string              // pitago-setting: section id parallel to Provs (left pane)
	Paths             []string              // sessions picker: parallel session file per option
	Scope             string                // sessions picker: "current" | "all" (Tab toggles)
	Payload           []string              // yank picker: full text per option; login: raw keys ("" for action rows)
	BlockIdx          int                   // blockactions: target chat block index (for Payload kinds)
	tree              *treeState            // tree / treeSummary / treeCustom: the /tree flow's state (see tree.go)
	focus             *focusState           // focus: the /focus window's state (see focus.go)
	McpServers        []pirpc.McpServerInfo // mcp: full server record per list row (transport, source, state, tools)
	McpServer         pirpc.McpServerInfo   // mcp: the server an action/exposure dialog belongs to
	Current           string                // the value in use, marked in the grid/list (pet: "●" cell)
	Cursor            int
	Filter            string // picker filter / secret buffer / rename buffer
	SearchDesc        bool   // mcp: also match the filter against the row descriptions (the ? key)
	Placeholder       string // free-text dialog: dim hint shown while the buffer is empty
	FIdx              []int
	FavSet            map[string]bool // model picker: starred provider\x00id (★ column, sorted first)
	PIdx              []int           // login: filtered provider indices into Provs
	KeyCursor         int             // login: cursor in the right (keys) pane
	KeyActive         int             // login: active key index within keys (-1 = none)
	ShowKeys          bool            // login: reveal full keys (s toggles, never persisted)
	RenameIdx         int             // rename flow: key index being renamed (-1 = none)
	LoginActions      []string        // login: action kinds parallel to trailing rows ("add","guide","disconnect","reload")
	RenameOAuth       bool            // rename: target is a saved OAuth account
	LoginOAuth        bool            // login: selected provider has OAuth in pi
	LoginOAuthExp     int64           // login: oauth expiry ms epoch (0 = unknown)
	LoginOAuthAcct    string          // login: oauth account id ("" = unknown)
	OAuthConn         map[string]bool // login: provider -> oauth connected in pi
	LoginCounts       map[string]int  // login: provider -> saved key count
	Settings          SettingsState
	LoginProvider     string             // login flow: provider id
	LoginEnv          string             // login flow: env var
	TrajOff           int                // trajectory/team dialog: detail scroll offset (lines)
	TrajIDs           []string           // trajectory: session entry id per step (keeps the selection across live reloads)
	TrajNewest        string             // trajectory: entry id of the newest step the cursor last jumped to
	TeamTab           string             // team dialog: workers | inspect | console | cost
	TeamFollow        bool               // team dialog: follow worker activity
	TeamDetail        bool               // team dialog: focused worker detail view
	TeamReturnMessage string             // dashboard text restored by Esc from worker detail
	TeamReturnCursor  int                // selected worker restored by Esc from worker detail
	UpdateTo          string             // update flow: target tag (Kind "update")
	ShortcutCmd       string             // cmdshortcut capture: /command being assigned ("" = none)
	shellChoices      []shellActivityRow // stable targets for the /shells picker
	shellDetail       *shellActivityRow
	shellConfirm      bool        // confirm canceling the whole Agent turn
	SubDetail         bool        // subagents overlay: detail pane open
	SubID             string      // subagents overlay: focused row ID (detail + steer target)
	SubSize           int         // subagents overlay: detail size preset (^O cycles)
	SubLines          []string    // subagents overlay: cached detail transcript lines
	SubOffset         int         // subagents overlay: detail scroll offset from tail
	BtwOff            int         // btw window: transcript scroll offset from tail (0 = follow newest)
	SubHeader         string      // subagents overlay: detail activity header
	oauth             *oauthState // oauthFlow: in-TUI OAuth login state
	pickerTag         string      // native picker shown for this dialog under tviewrt ("" = drawn as text)
}

// SettingsState snapshots tunable agent settings.

type SettingsState struct {
	Steering, FollowUp     string
	AutoCompact, AutoRetry bool
	Thinking, Model        string
	Theme                  string
	Vals                   map[string]string // file-backed pi rows (dotted path → display)
	HideThinking           bool              // pitago-local "Hide thinking" row
	Tidy                   bool              // tidy mode: tool blocks render header-only (global pref, all projects)
	AutocompleteMax        int               // pitago-local "Autocomplete max" row
	ShellBinary            string            // pitago-local "Shell binary" row ("$SHELL" = follow the login shell)
}

// RecentModel is one entry of the sidebar list (see components/recent).
type RecentModel = recent.RecentModel

// FavEntry is one starred model (see components/favorite).
type FavEntry = favorite.Fav

type Model struct {
	vp                  viewport.Model
	sideVp              viewport.Model // sidebar scroll: clips content to sideH, Ctrl/Alt+↑↓/PgUp/PgDn or wheel over it scrolls
	ta                  textarea.Model
	SideWidth           int       // sidebar width from dragging its divider (0 = default); see sideW
	sideDrag            bool      // left button held on the sidebar divider
	sideDividerPress    time.Time // last press on the sidebar divider (double-click resets)
	nativePicker        string    // tag of the native picker the runtime has open ("" = none)
	pickerSeq           int       // last native picker tag number
	Pi                  *pirpc.Client
	liveBridge          *live.Bridge     // foreign Pi SSE bridge (read-only)
	liveTail            *live.Tail       // foreign Pi session-file tail (read-only, any running pi)
	liveSource          live.Source      // which transport is attached; empty when none is
	liveSessionFile     string           // owned session file displaced by follow mode, restored on detach
	liveBridgeInstalled bool             // the bridge extension install was already attempted/reported
	liveCands           []live.Candidate // /live picker rows (parallel to the live dialog Options)
	followRemote        bool             // true while rendering a foreign session
	liveConnected       bool
	trajLoading         bool // a live /trajectory reload is in flight
	trajDirty           bool // another step landed while it was in flight
	remoteSession       string
	liveGeneration      uint64 // invalidates transport messages queued before detach
	blocks              []Block
	Probes              map[string]ModelProbe // model picker Ctrl+T results: probeKey -> last result
	toasts              []Toast               // ephemeral popups (model switch, yank…): never in chat history
	notificationHistory []Toast               // session-RAM log of emitted toasts; bounded, never persisted
	copyHint            string                // transient "copied N chars" shown in an open dialog's footer
	copyGen             int                   // guards the copyHint timer: a 2nd copy must not be cleared by the 1st
	tools               map[string]int        // toolCallId -> block index
	progressByKey       map[string]int        // extension widget key -> live chat block index
	curAsst             int
	curThink            int
	asstDelta           bool // text deltas streamed into curAsst (message_end must not re-add)
	thinkDelta          bool // thinking deltas streamed into curThink (same)
	thinking            bool
	Status              string
	extStat             string                     // derived one-line footer summary; source of truth is extStatus
	extStatus           map[string]string          // statusKey -> live text (9 plugins share this surface)
	extStatusSeq        []string                   // LRU order, most recent last
	extWidget           map[string]*extWidgetPanel // widgetKey -> persistent panel (setWidget)
	extWidgetSeq        []string
	BtwLines            []string        // BTW window transcript (btw widget key, see btw_window.go)
	btwDismissed        bool            // user hid the BTW window: updates refresh content, only /btw reopens
	queuedDialogs       [][]byte        // extension_ui_request payloads awaiting a free dialog slot
	extCmdWait          map[string]bool // in-flight synchronous extension commands ("/team")
	TeamWidgetLines     []string        // live pi-agents-team dashboard lines
	TeamWidgetPlacement string          // aboveEditor (default) or belowEditor
	TeamStatus          string          // pi-agent-team status text
	TeamWidgetVisible   bool            // explicit /team visibility preference
	TeamWidgetSeen      bool            // widget state exists in the current cycle
	planOn              bool            // plan-mode latch, live only: set on Start choice, cleared on /new (heuristic, extension has no plan flag in get_state)
	ready               bool
	winW                int
	winH                int
	hideSide            bool // Ctrl+E: hide sidebar for clean drag-select of chat
	Mouse               bool // --mouse: terminal reports clicks (sidebar recent switch)
	baseVpH             int
	cwd                 string
	focusLast           *focusLast // where /focus was left (a bare /focus reopens it)
	ModelLbl            string
	ModelProv           string   // provider id of the active model ("" = unknown); picks the QUOTA panel
	CurAgent            string   // last-picked /subagents entry (shown on the input bar)
	AppVersion          string   // pitago build version for the welcome header ("" = omit)
	UpdateAvail         string   // latest tag when auto-check found newer ("" = up to date) — welcome banner + /update hint
	thinkLvl            string   // thinking level from get_state
	thinkLevels         []string // available levels of the current model (sidebar list)
	autoCompact         bool     // auto-compaction from get_state
	ctxWindow           int      // model context window from get_state/stats
	session             string
	sessStart           time.Time // session clock for sidebar "time"
	turnStart           time.Time // last turn start (for "last" + speed)
	promptStart         time.Time // agent_start of the run: footer duration anchor (a tool round starts a new turn)
	turnFrom            int       // block index where the current turn began (bounds its duration stamp)
	turnOutBase         int       // stats.Out at last turn_start
	pendSpeed           bool      // compute last/speed on next statsMsg
	lastDur             time.Duration
	lastSpeed           float64 // tok/s of last turn
	ws                  wsData  // workspace git status (polled)
	Stats               pirpc.Stats
	sessBreak           []pirpc.CostBreak     // sidebar COST section (connect + /session refresh)
	quota               []pirpc.ProviderQuota // /quota dialog + sidebar QUOTA panel (async fetch, 90s TTL)
	quotaAt             time.Time             // newest ProviderQuota.FetchedAt in quota (age line, stale-message guard)
	queue               pirpc.Queue
	Todos               []TodoItem      // tracked from todo-tool calls (sidebar)
	MCP                 []McpServer     // pi agent-dir MCP snapshot (sidebar)
	Plugins             []Plugin        // installed pi packages (sidebar PLUGINS toggle)
	Market              []MarketEntry   // npm registry pi-package list (marketplace tab)
	MarketErr           string          // last marketplace fetch error ("" = ok/unloaded)
	showPlugins         bool            // PLUGINS expanded (click header or /plugins)
	Side                map[string]bool // sidebar section visibility (nil entry = default; MCP + Plugins + Commands hide)
	SideOrder           []string        // sidebar section key order (nil/empty = default sideOrder)
	Dialogs             []*Dialog
	connErr             string
	probe               startupProbe            // startup readiness budget (zero = defaultProbe)
	connected           bool                    // a connect landed (session identity/state came from pi)
	HideThinking        bool                    // /settings: skip thinking blocks in chat (pi parity, pitago-local)
	ShowImages          bool                    // terminal.showImages
	ImageWidthCells     int                     // terminal.imageWidthCells
	ImageProtocol       terminal_image.Protocol // detected inline-image capability
	imgRender           *imageRenderState       // kitty upload/geometry cache (pointer: survives Model value copies)
	respawning          bool                    // reconnecting pi: skip pi_exited notice
	spawnOpts           pirpc.Options           // for respawning pi (login)
	piSpawnFlags        map[string]bool         // toggled pi spawn flags (ne, ns, ...)
	KeyPath             string                  // keystore API keys
	AuthPath            string                  // mirrored pi logins (oauth state pitago saves)
	sessionFile         string                  // respawn keeps the same session
	Cmds                []pirpc.RepoCommand
	cmdOpen             bool
	cmdCursor           int
	cmdOffset           int   // first visible row of the scroll window
	cmdItems            []int // indices into cmds
	atOpen              bool
	atCursor            int
	atOffset            int // first visible row of the @ scroll window
	atRow               int // input row holding the @ token
	atStart             int // rune index where the @ token starts
	atPrefix            string
	atItems             []mention.Item
	imgAtts             []imgAttach // input tray: dropped/pasted/@-completed images as [Image N] chips
	bashRunning         bool        // a "!cmd" runs through pi right now (Esc aborts it, pi parity)
	retrying            bool        // pi is auto-retrying a failed turn (Esc aborts the retry)
	compacting          bool        // pi is compacting (no abort_compaction RPC, so Esc cannot cancel it)
	compactReason       string      // pi's compaction_start reason: manual | threshold | overflow
	compactAborted      bool        // the last /compact was cancelled by Esc (suppresses its rethrown RPC error)
	branchSummarizing   bool        // a /tree navigation is writing a branch summary (Esc aborts it)
	summaryAborted      bool        // that summary was cancelled by Esc (the tree reopens)
	lastEsc             time.Time   // previous Esc on an idle, empty editor (pi's double-Esc → /tree)
	imgSeq              int         // chip counter, never renumbered
	trayFocus           bool        // cursor moved into the tray (↓ from last input line)
	imgCursor           int         // selected chip while trayFocus
	trayRet             int         // input offset to restore on Esc
	pet                 petState
	shimmerTicking      bool // a fast shimmer ticker is already armed
	task                taskRuntime
	Subagents           []SubagentRow   // subagent presence (sidebar SUBAGENTS + /subagent-herd overlay)
	subagentsAt         time.Time       // last subagent disk scan (throttled by subagentScanTTL)
	dismissed           map[string]bool // X-dismissed row IDs + session files (blocks disk rescan re-add)
	recentModels        []RecentModel
	recentPath          string // persisted recent models ("" = don't persist)
	favModels           []FavEntry
	favSet              map[string]bool   // starred models lookup (see components/favorite)
	favPath             string            // persisted favorites ("" = don't persist)
	hist                []string          // sent messages, oldest→newest (↑↓ recall when input empty)
	histIdx             int               // -1 = live input, else index into hist while browsing
	CmdShortcuts        map[string]string // /command → "alt+x" (hub-assigned Alt shortcuts, persisted in prefs)
	RecentCmds          []string          // last-run /command names, most recent first (top of the "/" popup, persisted in prefs)
	SuggestPlugins      []string          // user's own suggested plugin names (hub Plugins tab ★ rows, Ctrl+F adds, persisted in prefs)
	Tidy                bool              // tidy mode: tool blocks render header-only (global pref, all projects)
	ThemeName           string            // active TUI theme (/theme, --theme flag)
	Background          string            // app surface behind the frame (opencode background slug, "" = terminal background)
	themePath           string            // persisted theme ("" = don't persist)
	PetName             string            // pinned sidebar ASCII pet (/pet, prefs.json)
	PetStyle            string            // sidebar pet look: pet.StyleASCII (default) | pet.StyleClassic
	prefsPath           string            // persisted pitago-local prefs ("" = don't persist)
	savedModel          *ModelRef         // last user-picked model this process wrote (in-memory mirror of prefs.currentModel)
	hideTaskWidget      bool              // suppress the above-editor task widget (prefs.taskWidgetOff); zero = show, so a bare Model{} keeps upstream behaviour
	taskDisplay         taskDisplay       // resolved tasks-config.json display settings, refreshed by loadTaskDisplay
	builtins            []Builtin
	confirm             map[string]ConfirmFunc
	expandTools         bool               // Ctrl+G: expand every tool block (write/read/diff previews), pi-style
	quitArm             time.Time          // first Ctrl+C timestamp (second press within window quits)
	quitGen             int                // arm generation (stale disarm ticks ignored)
	escArm              time.Time          // first Esc timestamp while running (second press within window cancels)
	escGen              int                // arm generation (stale disarm ticks ignored)
	plugAction          string             // pending plugin op awaiting second confirm (auth gate)
	plugSpec            string             // pending plugin spec (cleared on confirm/cancel/timeout)
	plugAt              time.Time          // first press timestamp for the pending plugin op
	plugBusyAction      string             // running plugin op: "install" | "remove" ("" = idle)
	plugBusySpec        string             // running plugin op spec (spinner row + duplicate gate)
	plugBusyAt          time.Time          // when the running op started (elapsed counter)
	plugBusyFrame       int                // spinner frame index, advanced by PluginTickMsg
	plugNote            string             // short-lived hub line: confirm prompt / op result
	plugNoteHide        time.Time          // when plugNote stops showing (0 = no note)
	renderCache         []string           // per-block rendered output (renderBlocks reuses clean history)
	renderCacheKey      []uint64           // fingerprint parallel to renderCache (see blockKey)
	blockLine           []int              // transcript line where each block starts (parallel to m.blocks; hidden/skip blocks share the next visible line)
	blockRows           []int              // rendered start line of each block (mouse hit-testing)
	toolGroup           []int              // head index of each block's folded tool-call run, -1 if none (see toolgroup.go)
	chatLines           []string           // absolute rendered chat content lines (selection source)
	gutterCols          []int              // leading gutter cells per chat line (0 or 2), parallel to chatLines
	sel                 Selection          // chat-column drag selection state
	LastPressAt         time.Time          // last single-click timestamp (double-click detection)
	LastPressLine       int                // line of last single-click
	jumpBlock           int                // block index carrying the "jumped here" mark (-1 = no mark; New sets it, a Model literal without it would mark block 0)
	chatContent         string             // transcript string currently loaded into vp (setChatContent skips an unchanged re-measure)
	hoverOn             bool               // pointer rests on a clickable sidebar row
	hoverBlock          int                // 1 + index of the tool/thinking block under the pointer, 0 none
	hoverY              int                // screen row of that pointer
	hoverLevel          string             // thinking level under the pointer, "" none
	sideCache           string             // last built sidebar content (streaming reuses within sideThrottle)
	sideCacheAt         time.Time          // last sidebar rebuild
	sideShellRows       []shellActivityRow // hit targets for the cached sidebar, not a fresh live list
	lastPaint           time.Time          // last chat viewport paint (streaming coalesces to streamFrame)
	pendingPaint        bool               // a coalesced paint is waiting on its flush tick

	toolGroupFooters map[int]int // absolute Collapse button row → group head

	// unsend is the prompt a double-Esc cancel can still take back (nil =
	// none). It is replaced, never mutated: Model copies share the pointer.
	unsend *pendingUnsend

	// piTaskSeen records that a real pi-tasks store file was read for
	// piTaskSeenFor. refreshPiTasks uses it to tell "no store configured"
	// (extension absent, PI_TASKS=off, memory scope) from "the store we read
	// was unlinked by 'Clear all'", which is an authoritative empty list.
	piTaskSeen    bool
	piTaskSeenFor string // session file the flag was armed for; a switch invalidates it

	// Shell mode: a lone "!" on an empty editor swaps the editor for a
	// local, long-lived sh (see shell.go). Local only — nothing here ever
	// reaches pi. shell is that process, nil until the first command
	// starts one.
	shellOn      bool // shell mode is latched
	shellRunning bool // a line is in flight (one at a time)
	shell        *shellProc
	shellGen     int                         // bumped on exit: in-flight results from the old shell are dropped
	shellBin     string                      // resolved program (prefs override, else $SHELL, else sh)
	shellBinPref string                      // stored spelling of the "Shell binary" prefs row ($SHELL by default)
	bashCommand  string                      // current Pi "!cmd"
	bashSeq      int                         // distinguishes consecutive Pi "!cmd" runs
	agentShells  map[string]shellActivityRow // owned Pi shell tools keyed by live tool call ID

	shellHist    []string // commands run in this session, oldest→newest (shell-mode ↑↓)
	shellHistIdx int      // -1 = live line, else index into shellHist while browsing
}

// quitArmWindow is the double-press window for Ctrl+C quit.
const quitArmWindow = 3 * time.Second

// escArmWindow is the double-press window for Esc cancel (Ctrl+C parity:
// one press arms, second press within the window aborts the running turn).
const escArmWindow = 3 * time.Second

// streamFrame caps streaming repaints (~30fps): text/thinking deltas mutate
// blocks on every event but SetContent runs at most once per frame, with a
// trailing flush tick so the UI never stays stale.
const streamFrame = 33 * time.Millisecond

// sideThrottle caps sidebar rebuilds while streaming: the sidebar barely
// moves mid-turn (status/pet tick), so bursts reuse sideCache briefly.
const sideThrottle = 500 * time.Millisecond

// streamFlushMsg paints a previously coalesced streaming update.
type streamFlushMsg struct{}

func streamFlushCmd(d time.Duration) tea.Cmd {
	if d <= 0 {
		d = streamFrame
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return streamFlushMsg{} })
}

type connectedMsg struct {
	state   pirpc.State
	msgs    []pirpc.AgentMessage
	stats   pirpc.Stats
	cmds    []pirpc.RepoCommand
	entries []pirpc.SessionEntry // usage attribution for the COST breakdown
	err     error
	// client is the pi this fetch ran against. A result whose client is no
	// longer m.Pi belongs to a respawned session and is dropped, so a queued
	// self-heal re-arm cannot paint a stale error over a healthy session.
	client *pirpc.Client
	// retry marks an error the readiness probe can recover from (pi alive
	// but not answering yet): the handler re-arms a slow fetchAll instead
	// of leaving the session dead-ended.
	retry bool
}

type piEventMsg struct{ pirpc.Event }

type statsMsg struct {
	stats pirpc.Stats
	err   error
}

type stateRefreshMsg struct {
	state pirpc.State
	err   error
}

type wsTickMsg struct{}

type wsMsg struct {
	data wsData
}

// sentAckMsg reports a submitted message. err is set only when pi refused
// the message outright; text is then handed back to the editor so a refused
// send never silently drops what the user wrote. queued marks the self-heal
// path: pitago believed pi was idle, pi was still streaming, and the message
// went into pi's follow-up queue instead of being lost.
type sentAckMsg struct {
	err    error
	text   string
	queued bool
	prompt bool        // a plain prompt (not a steer or follow-up): may be pendingUnsend
	tray   []imgAttach // chips consumed by the send, returned on refusal
}

// escAbortMsg reports the double-Esc cancel: cleared steer/follow-up text
// (pi parity — an abort restores the queue into the editor) plus the abort
// error, since the queue restore and the abort are one RPC round trip.
// unsent is set when the cancelled prompt was also taken back (see
// pendingUnsend); unsendErr says why taking it back failed.
type escAbortMsg struct {
	restored  []string
	err       error
	unsent    *pendingUnsend
	unsendErr error
}

// pendingUnsend is the plain prompt pitago just started. Until the model
// shows any output for it, the double-Esc cancel also takes it back
// (Claude Code parity): pi drops it from the session, its blocks leave the
// transcript and the text and image chips return to the input, as if it
// was never sent.
type pendingUnsend struct {
	text    string
	tray    []imgAttach
	at      time.Time // taken before the prompt RPC; pi stamps the message later
	from    int       // len(m.blocks) at submit: the turn's blocks start here
	started bool      // pi acked the prompt, so an abort now reaches the run
}

type quitDisarmMsg struct{ gen int } // quit-arm window elapsed

type escDisarmMsg struct{ gen int } // esc-arm window elapsed

type SessionResetMsg struct{ Err error }

type ModelCycleMsg struct {
	Label    string
	Provider string // may be "" (cycle path); resolved label-only entry
	ID       string // model id when known, else ""
	Err      error
}

type PickerMsg struct {
	Kind                      string
	Options, Descs, Providers []string
	Models                    []pirpc.ModelInfo // model picker: full specs parallel to Options
	Paths                     []string          // sessions picker: parallel session file per option
	Payload                   []string          // sessions picker: parallel multi-line detail per option
	Filter                    string            // sessions picker: pre-typed filter (/resume <arg>)
	Scope                     string            // sessions picker: "current" | "all"
	Replace                   bool              // sessions picker: Tab scope swap into the open dialog
	Current                   string
	Err                       error
}

type SettingsMsg struct {
	St SettingsState
	// Opts/Descs/Cats are precomputed by src/builtin (this package must not
	// import builtin, so the producer ships them in the message).
	// Cats parallels Opts (section header per row); Filter seeds a new
	// dialog's filter (e.g. /settings network), refreshes keep typing.
	Opts, Descs, Cats []string
	Filter            string
	Err               error
}

// TrajectoryMsg carries harness-style run-trace rows for the /trajectory
// window (built by src/builtin; this package only holds the message).
type TrajectoryMsg struct {
	Scope                   string
	Options, Descs, Payload []string
	IDs                     []string // session entry id per step
	Newest                  int      // raw index of the newest step (latest timestamp), -1 = none
	Filter                  string
	Err                     error
	Live                    bool // background refresh of an open window, not a /trajectory run
}

type SessionMsg struct {
	Text  string
	Break []pirpc.CostBreak // per-model cost (sidebar COST section)
	Err   error
}

type SettingsRefreshMsg struct {
	Notice string
	Level  string // thinking change: update sidebar immediately
	Err    error
	// CostNotice is pi's compaction/branch billing line. It travels with
	// Notice because both are appended to the transcript by a command that
	// reloaded it first (see handlePiOp).
	CostNotice string
}

// LoginKeyMsg carries a saved provider key. The keystore write and the
// push to pi's auth.json are blocking file I/O, so the producer runs them
// in its Cmd and reports the outcome here (Err set => nothing was written).
type LoginKeyMsg struct {
	Provider, Env, Key string
	Err                error
}

// RenameKeyMsg carries a key rename, written off the event loop by the
// producer (Err set => the keystore is unchanged).
type RenameKeyMsg struct {
	Provider, Env string
	Idx           int
	Name          string
	Err           error
}

type respawnMsg struct {
	client *pirpc.Client
	err    error
}

type CmdsRefreshMsg struct {
	Cmds     []pirpc.RepoCommand
	Err      error
	Announce bool // manual /reload: reports the result
}

// The messages below carry work that MUST NOT run on the event loop: RPC
// round-trips and settings/auth file I/O. Each is produced by a tea.Cmd and
// finished by a handler in update.go, so the render loop and pi's readLoop
// stay unblocked (msgs is unbuffered — one blocking call freezes both).

// LoginRenameOpenMsg carries the keystore rows read off the event loop so
// the rename prompt can be prefilled and pushed from the handler.
type LoginRenameOpenMsg struct {
	Provider, Env string
	Items         []pirpc.KeyItem
	Idx           int
	OAuth         bool   // rename a saved OAuth account (Idx indexes accounts)
	Name          string // OAuth: current label
}

// LoginSwitchMsg reports that "use this key" finished off the event loop:
// the key became active and was pushed to pi's auth.json. Masked is the key
// as the notice spells it, read before the write.
type LoginSwitchMsg struct {
	Prov, Masked string
	Acct         string // OAuth account label when an OAuth account was activated
	D            *Dialog
}

// LoginDeleteMsg reports that a key delete finished off the event loop. The
// keystore delete, the push to pi and the re-read all happen in one Cmd, so
// Left always describes a keystore that has already been written. Active
// marks the deleted key as the active one: only then does pi respawn, and
// only then does the notice report a switch.
type LoginDeleteMsg struct {
	Prov, Masked string
	Left         []string
	Active       bool
	D            *Dialog
}

// LogoutListMsg carries the logout picker rows read off the event loop, so
// the dialog (and the "nothing to remove" notice) is built on it. An empty
// Opts means there is nothing to remove.
type LogoutListMsg struct {
	Arg         string
	Opts, Descs []string
}

// LogoutDoneMsg reports a /logout teardown that ran off the event loop.
// Which branch the provider took is decided there and carried in Kind, so
// the notice and the respawn still come from one handler.
type LogoutDoneMsg struct {
	Provider string
	Kind     string // "no-keys" | "failed" | "deleted"
	Masked   string
	Left     []string
	Err      error
}

// LoginSyncedMsg reports that /login's off-loop pi re-import finished
// (SyncFromPi union-import + the authState mirror). src/builtin owns the
// picker build, so Update re-enters the hidden BuiltinLoginDialog builtin.
type LoginSyncedMsg struct{ Arg string }

// LoginReloadMsg reports the same re-import for the in-place "reload models"
// action on an open /login dialog: refresh that dialog, then re-count models.
type LoginReloadMsg struct{ D *Dialog }

// OAuthGoneMsg reports an off-loop OAuth teardown (pi's auth.json entry plus
// pitago's mirror). Both disconnect paths share it; D is the /login dialog to
// refresh in place (nil when the caller already popped it).
type OAuthGoneMsg struct {
	Prov string
	D    *Dialog
	Err  error
}

// SettingWrittenMsg reports a settings.json write done off the event loop.
// The rebuilt rows ship with it because settingsOptions lives in src/builtin;
// the handler applies the row and only then respawns pi, so the respawn still
// reads the new value.
type SettingWrittenMsg struct {
	D                 *Dialog
	Path              string
	St                SettingsState
	Opts, Descs, Cats []string
	Err               error
}

// promptPlaceholder is the editor hint while the editor talks to pi. Shell
// mode swaps it for shellPlaceholder (see shell.go).
const promptPlaceholder = "Type a message… (/ commands · ^V paste)"

func New(pi *pirpc.Client, cwd string) Model {
	ta := textarea.New()
	ta.Placeholder = promptPlaceholder
	ta.Focus()
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.Prompt = "❯ "
	// Prompt only on the first display line: bubbles repeats Prompt on
	// every wrapped/new line, which looked like an indent. Continuations
	// get blank padding instead (same width, so the text column stays
	// straight and SetWidth math is unchanged).
	ta.SetPromptFunc(2, func(lineIdx int) string {
		if lineIdx == 0 {
			return "❯ "
		}
		return "  "
	})
	ta.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(cInput)
	ta.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(cMuted)
	ta.BlurredStyle.Prompt = lipgloss.NewStyle().Foreground(cMuted)
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.BlurredStyle.CursorLine = lipgloss.NewStyle()
	return Model{
		ta:            ta,
		Pi:            pi,
		liveBridge:    &live.Bridge{CWD: cwd, OwnPID: pi.PID()},
		tools:         make(map[string]int),
		dismissed:     make(map[string]bool),
		progressByKey: make(map[string]int),
		curAsst:       -1,
		curThink:      -1,
		jumpBlock:     -1, // no "jumped here" mark until JumpToEntry sets one
		histIdx:       -1,
		// Shell mode defaults to the environment ($SHELL, else sh);
		// Configure re-resolves it from the "Shell binary" prefs row
		// once prefs.json has been read (see shell.go).
		shellBin:     resolveShellBinary(""),
		shellHistIdx: -1,
		Status:       "connecting to pi…",
		cwd:          cwd,
		ModelLbl:     "…",
		showPlugins:  true, // PLUGINS starts expanded
		imgRender:    newImageRenderState(),
	}
}

func (m Model) Init() tea.Cmd {
	// No auto-attach: /live is the only way into follow mode, and it starts
	// the transport on demand (see ToggleLiveSession).
	cmds := []tea.Cmd{m.fetchAll(), m.pollCmds(), m.pollWs(), m.CheckUpdatesCmd(true), subagentsTickCmd()}
	// The sidebar pet is on screen from the first frame, so its animation
	// loop has to start at boot instead of waiting for the first turn to
	// arm it (F1: this path arms the loop, so it returns the command).
	if cmd := m.ensurePetTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) AddBlock(b Block) int {
	// Notices are transient popups, not transcript: route them to the
	// toast stack (auto-dismissing, above the input) instead of the
	// chat history. One interception here covers all ~30 call sites.
	if b.Kind == "notice" {
		m.pushToast(b.Text, b.Err)
		return -1
	}
	m.blocks = append(m.blocks, b)
	return len(m.blocks) - 1
}

// BlockCount reports how many transcript blocks exist. It is a test seam:
// src/builtin drives the app through its exported API only, so asserting
// that a tree action posted a block needs a way to count them.
func (m Model) BlockCount() int { return len(m.blocks) }

// LastNotice is the text of the most recent notice, which AddBlock
// routes to the toast stack rather than the transcript. Same reason as
// BlockCount: src/builtin drives the app through its exported API, and
// the /mcp refusals (an unknown action, a name pi would not accept) are
// only observable as notices.
func (m Model) LastNotice() string {
	if n := len(m.toasts); n > 0 {
		return m.toasts[n-1].Text
	}
	if n := len(m.notificationHistory); n > 0 {
		return m.notificationHistory[n-1].Text
	}
	return ""
}

// NoticeCount is how many notices have been emitted. Test seam, same
// reason as BlockCount.
func (m Model) NoticeCount() int { return len(m.toasts) + len(m.notificationHistory) }

// addChatNotice appends a notice that is intentionally part of the
// conversation. Most notices use AddBlock and stay ephemeral; subagent
// progress is an exception because its running state must remain visible
// in the transcript while the child is working.
func (m *Model) addChatNotice(text string, isErr bool) int {
	m.blocks = append(m.blocks, Block{Kind: "notice", Text: text, Err: isErr})
	return len(m.blocks) - 1
}

// setChatProgressWidget keeps a live extension widget in one transcript
// block. setWidget is state replacement, not a new event per refresh, so
// updating in place avoids flooding chat with one row every second.
func (m *Model) setChatProgressWidget(key, text string, isErr bool) int {
	if m.progressByKey == nil {
		m.progressByKey = make(map[string]int)
	}
	key = strings.ToLower(strings.TrimSpace(stripANSI(key)))
	if i, ok := m.progressByKey[key]; ok && i >= 0 && i < len(m.blocks) && m.blocks[i].Kind == "notice" {
		m.blocks[i].Text = text
		m.blocks[i].Err = isErr
		return i
	}
	i := m.addChatNotice(text, isErr)
	m.progressByKey[key] = i
	return i
}

func (m *Model) ensureAsst() int {
	if m.curAsst < 0 {
		m.curAsst = m.AddBlock(Block{Kind: "assistant"})
	}
	return m.curAsst
}

func (m *Model) ensureThink() int {
	if m.curThink < 0 {
		m.curThink = m.AddBlock(Block{Kind: "thinking"})
	}
	return m.curThink
}

func (m *Model) ensureTool(callID, name string) int {
	if i, ok := m.tools[callID]; ok && callID != "" {
		return i
	}
	i := m.AddBlock(Block{Kind: "tool", ToolName: name, ToolStatus: "running", ToolCallID: callID})
	if callID != "" {
		m.tools[callID] = i
	}
	return i
}

// setToolArgs records a tool call's arguments: the raw JSON (so write
// content can render a collapsible preview like pi) plus the pretty
// one-line header. Later (fuller) args overwrite earlier partials.
func (m *Model) setToolArgs(i int, name, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m.blocks[i].ToolArgsRaw = raw
	if h := prettyArgs(name, raw); h != "" {
		m.blocks[i].ToolArgs = h
	}
}

// update -------------------------------------------------------------------

// extensionCmdAckMsg reports extension-command RPC errors without changing
// model-turn state. Successful synchronous commands emit no agent_start.
//
// name is the command that owns a visible lifecycle ("" when none does).
// Update consults it so a command that already opened a lifecycle window
// does not also print a bare inline error: the watchdog that owns that
// window reports the failure once, with the real cause.
type extensionCmdAckMsg struct {
	err  error
	name string
}

// ForwardExtensionCommand sends an extension slash command without entering
// the model-turn "Working..." state. It always uses prompt (not steer), since
// the command handler—not a new agent turn—consumes the request.
func (m *Model) ForwardExtensionCommand(text string) tea.Cmd {
	// An explicit /btw* run is the user asking the window back after Esc:
	// updates alone must never reopen a window they deliberately hid.
	if name, _, ok := splitCommand(text); ok && strings.HasPrefix(strings.ToLower(name), "btw") {
		m.reopenBtwWindow()
	}
	return m.forwardExtensionCommandNamed(text, "")
}

// forwardExtensionCommandNamed is ForwardExtensionCommand with the lifecycle
// owner attached. A caller that armed beginExtCmd passes its own name so the
// ack defers error reporting to endExtCmd/the watchdog.
func (m *Model) forwardExtensionCommandNamed(text, name string) tea.Cmd {
	return func() tea.Msg {
		if m.Pi == nil {
			return extensionCmdAckMsg{name: name, err: fmt.Errorf("pi is not connected")}
		}
		_, err := m.Pi.Prompt(text)
		return extensionCmdAckMsg{name: name, err: err}
	}
}

// sendCmd submits a message. steer keeps pi's steering behaviour (never
// downgraded to a plain prompt); a plain prompt self-heals when pi turns out
// to be streaming anyway — see the AgentBusyError branch below.
func (m *Model) sendCmd(steer bool, text string, images []pirpc.ImageContent) tea.Cmd {
	m.thinking = true
	m.escArm = time.Time{} // fresh turn drops a stale cancel arm
	m.Status = "pi is running…"
	m.RefreshFollow()
	return func() tea.Msg {
		var err error
		if steer {
			// Pi parity: steer is never downgraded to a plain prompt.
			// pi calls session.steer(...) directly; a failure is reported,
			// not silently re-sent as a fresh turn.
			_, err = m.Pi.Steer(text, images...)
			return sentAckMsg{err: err, text: text}
		}
		_, err = m.Pi.Prompt(text, images...)
		if !pirpc.IsAgentBusy(err) {
			return sentAckMsg{err: err, text: text, prompt: true}
		}
		// Self-heal the desync. pitago's streaming flag and pi's isStreaming
		// can disagree (a turn pitago already considers settled, a steer pi
		// has not started draining, a slow agent_settled). pi answers
		// success:false with "Agent is already processing. Specify
		// streamingBehavior ('steer' or 'followUp') to queue the message."
		// (dist/core/agent-session.js:1243-1246) — that refusal is the
		// reliable signal, and it never means the text was taken. Queue it
		// as a follow-up instead of losing it; the follow-up then runs when
		// the turn ends, which is also what pi's own Alt+Enter does
		// (dist/modes/interactive/interactive-mode.js:3546).
		if _, ferr := m.Pi.FollowUp(text, images...); ferr != nil {
			return sentAckMsg{err: ferr, text: text, prompt: true}
		}
		return sentAckMsg{queued: true, text: text, prompt: true}
	}
}

// sendFollowUpCmd queues the input to run after the current turn (pi's
// Alt+Enter: prompt(text,{streamingBehavior:'followUp'})). The message is
// not lost: it waits in pi's queue and the sidebar shows it there.
func (m *Model) sendFollowUpCmd(text string, images []pirpc.ImageContent) tea.Cmd {
	m.thinking = true
	m.escArm = time.Time{}
	m.Status = "queued as follow-up…"
	m.RefreshFollow()
	return func() tea.Msg {
		_, err := m.Pi.FollowUp(text, images...)
		return sentAckMsg{err: err, text: text, queued: err == nil}
	}
}

// Send modes for one submit. pi picks the behaviour from session.isStreaming
// on every submit (interactive-mode.js:2617-2622): Enter steers a running
// turn, Alt+Enter queues a follow-up.
const (
	sendPrompt   = iota // idle: pi starts a new turn
	sendSteer           // streaming + Enter: steers the running turn
	sendFollowUp        // streaming + Alt+Enter: queued for after the turn
)

// submitInput sends the input (or steers mid-turn). Shared by Enter and
// tray-Enter. Empty text + tray sends the images alone.
func (m *Model) submitInput() tea.Cmd {
	return m.submit(sendPrompt)
}

// submitFollowUp is Alt+Enter. pi queues a follow-up while streaming and
// treats Alt+Enter as a plain submit when idle
// (interactive-mode.js:3536-3558).
func (m *Model) submitFollowUp() tea.Cmd {
	return m.submit(sendFollowUp)
}

func (m *Model) submit(mode int) tea.Cmd {
	text := strings.TrimSpace(m.ta.Value())
	if text == "" && len(m.imgAtts) == 0 {
		return nil
	}
	if mode == sendFollowUp && !m.thinking {
		mode = sendPrompt // pi: Alt+Enter is an ordinary submit while idle
	}
	// "!cmd" is pi's shell escape (interactive-mode.js:2587-2601): the
	// command runs in the session cwd through pi's own bash RPC, so its
	// output is a session entry the model can see. pitago never spawns a
	// shell of its own. "!!cmd" keeps the output out of the model's
	// context (excludeFromContext). Images ride a prompt, not a bash call,
	// so a tray full of chips sends the text as a normal message.
	if cmd, exclude, ok := piBashCommand(text); ok && len(m.imgAtts) == 0 {
		return m.runBashCmd(cmd, exclude, text)
	}
	m.pushHist(text)
	m.histIdx = -1
	if b, arg, ok := m.FindBuiltin(text); ok {
		m.noteCmdUse(b.Name) // ran: leads the "/" popup next time
		m.ta.Reset()
		m.refreshCmds()
		m.refreshAt()
		m.Refresh()
		return b.Run(m, arg)
	}
	// A pi-owned command (builtin/extension) is answered by pi's command
	// handler, not by a model turn, so it is forwarded without entering the
	// turn state. Sending it as a prompt would pin "pi is running…" until an
	// agent_settled that never arrives (see FindPiCommand).
	if name, ok := m.FindPiCommand(text); ok {
		m.noteCmdUse(name) // ran: leads the "/" popup next time
		m.ta.Reset()
		m.refreshCmds()
		m.refreshAt()
		m.Refresh()
		return m.ForwardExtensionCommand(text)
	}
	// @image.png → vision attachments (pi CLI parity); the @text
	// stays so history keeps the file ref, images ride the RPC.
	// Tray chips (drops/pastes/Tab-completed @) join in too.
	// Tray chips are consumed by the send; a refused send must give them
	// back, or an image the user picked would silently vanish. Snapshot
	// before takeImages clears the tray.
	tray := append([]imgAttach(nil), m.imgAtts...)
	images, notes := m.takeImages(text)
	for _, n := range notes {
		m.AddBlock(Block{Kind: "notice", Text: n, Err: images == nil})
	}
	if images == nil {
		// Tray image failed to load: abort the send, keep input + tray
		// so the user can fix/remove the chip instead of half-sending.
		m.Refresh()
		return nil
	}
	if mode == sendFollowUp {
		m.ta.Reset()
		m.closeAt()
		m.Refresh()
		return withTrayRestore(m.sendFollowUpCmd(text, images), tray)
	}
	if mode == sendSteer || m.thinking {
		// A steer can join the running turn as a second user message, and
		// taking back only the first would leave it behind. Cancel stays
		// a plain abort for this turn.
		m.unsend = nil
		m.ta.Reset()
		m.closeAt()
		return withTrayRestore(m.sendCmd(true, text, images), tray)
	}
	m.ta.Reset()
	m.closeAt()
	m.Refresh()
	m.unsend = &pendingUnsend{text: text, tray: tray, at: time.Now(), from: len(m.blocks)}
	return withTrayRestore(m.sendCmd(false, text, images), tray)
}

// unsendable returns the prompt a cancel right now would take back, or nil
// when pi has not started it yet or the model already shows output for it.
func (m *Model) unsendable() *pendingUnsend {
	u := m.unsend
	if u == nil || !u.started || u.from > len(m.blocks) {
		return nil
	}
	for _, b := range m.blocks[u.from:] {
		switch b.Kind {
		case "assistant", "thinking":
			if strings.TrimSpace(b.Text) != "" {
				return nil
			}
		case "tool":
			return nil
		}
	}
	return u
}

// takeBack applies a taken-back prompt: its blocks leave the transcript and
// its text (above any cleared queue text and whatever the user typed since)
// and image chips return to the input.
func (m *Model) takeBack(u *pendingUnsend, queued []string) {
	m.dropBlocksFrom(u.from)
	m.restoreQueuedToEditor(append([]string{u.text}, queued...))
	if len(u.tray) > 0 {
		m.imgAtts = append(append([]imgAttach(nil), u.tray...), m.imgAtts...)
		m.applyPopupH()
	}
	m.refreshCmds()
	m.refreshAt()
}

// dropBlocksFrom cuts the transcript back to its first i blocks, and drops
// every index that pointed past the cut.
func (m *Model) dropBlocksFrom(i int) {
	if i < 0 || i >= len(m.blocks) {
		return
	}
	m.blocks = m.blocks[:i]
	for id, bi := range m.tools {
		if bi >= i {
			delete(m.tools, id)
		}
	}
	for key, bi := range m.progressByKey {
		if bi >= i {
			delete(m.progressByKey, key)
		}
	}
	if m.curAsst >= i {
		m.curAsst = -1
	}
	if m.curThink >= i {
		m.curThink = -1
	}
	if m.jumpBlock >= i {
		m.jumpBlock = -1
	}
	if m.hoverBlock > i { // hoverBlock is 1 + index
		m.hoverBlock = 0
	}
}

// withTrayRestore hands the consumed tray chips to the ack so a refused
// send can put them back in the input (a send pi never accepted must not
// cost the user their attachments).
func withTrayRestore(cmd tea.Cmd, tray []imgAttach) tea.Cmd {
	if len(tray) == 0 {
		return cmd
	}
	inner := cmd
	return func() tea.Msg {
		msg := inner()
		if ack, ok := msg.(sentAckMsg); ok {
			ack.tray = tray
			return ack
		}
		return msg
	}
}

// piBashCommand parses pi's shell escape: "!cmd" runs the command,
// "!!cmd" keeps the output out of the model's context. A bare "!" is not a
// command (pi needs a non-empty body) and stays chat text.
func piBashCommand(text string) (string, bool, bool) {
	if !strings.HasPrefix(text, "!") {
		return "", false, false
	}
	exclude := strings.HasPrefix(text, "!!")
	body := text[1:]
	if exclude {
		body = text[2:]
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "", false, false
	}
	return body, exclude, true
}

// restoreQueuedToEditor puts messages cleared off pi's queue back into the
// input, pi parity: on abort pi prepends the queued text to whatever the
// user has typed (restoreQueuedMessagesToEditor → setText(queued ⧺⧺ current)).
// Dropping them would silently discard text the user already sent.
func (m *Model) restoreQueuedToEditor(queued []string) {
	parts := make([]string, 0, 2)
	if joined := strings.Join(queued, "\n\n"); strings.TrimSpace(joined) != "" {
		parts = append(parts, joined)
	}
	if cur := m.ta.Value(); strings.TrimSpace(cur) != "" {
		parts = append(parts, cur)
	}
	m.ta.SetValue(strings.Join(parts, "\n\n"))
	m.histIdx = -1 // restored text is live input, not a recalled message
}

func (m *Model) queryStats() tea.Cmd {
	return func() tea.Msg {
		s, err := m.Pi.GetStats()
		return statsMsg{stats: s, err: err}
	}
}

func (m Model) fetchStateOnce() tea.Cmd {
	return func() tea.Msg {
		st, err := m.Pi.GetState()
		return stateRefreshMsg{state: st, err: err}
	}
}

// ReconcileTurnCmd re-checks get_state after a dialog closes mid-turn: a
// settle swallowed behind the dialog would otherwise stick the pet on
// Working... forever. Quiet (nil) when idle or disconnected.
func (m Model) ReconcileTurnCmd() tea.Cmd {
	if !m.thinking || m.Pi == nil {
		return nil
	}
	return m.fetchStateOnce()
}

// workspace git status ------------------------------------------------------

// wsFile is one changed file with diff counts.

func (m *Model) RespawnPi() tea.Cmd {
	m.respawning = true
	m.Status = "reconnecting pi…"
	m.Refresh()
	m.applySpawnFlagsToOpts()
	opts := m.spawnOpts
	opts.Session = m.sessionFile
	if opts.NoSession {
		opts.Session = ""
	}
	old := m.Pi
	return func() tea.Msg {
		old.Close()
		c, err := pirpc.Spawn(opts)
		if err != nil {
			return respawnMsg{err: err}
		}
		return respawnMsg{client: c}
	}
}

// SwitchSession respawns pi onto another session file (the /resume picker).
// Same reconnect path as RespawnPi; fetchAll repopulates the chat. A
// startup ping turns a silently-dying pi into pi's own reason (e.g. the
// session's folder was deleted after listing) instead of "pi has exited".
func (m *Model) SwitchSession(path string) tea.Cmd {
	if path == "" || path == m.sessionFile {
		m.AddBlock(Block{Kind: "notice", Text: "already on this session"})
		m.Refresh()
		return nil
	}
	m.respawning = true
	m.Status = "switching session…"
	m.Refresh()
	opts := m.spawnOpts
	opts.Session = path
	old := m.Pi
	return func() tea.Msg {
		old.Close()
		c, err := pirpc.Spawn(opts)
		if err != nil {
			return respawnMsg{err: err}
		}
		if _, err := c.GetState(); err != nil {
			select {
			case <-c.Done():
				// pi died at startup: report its reason, not "pi has exited"
				c.Close()
				if reason := pirpc.StderrTail(); reason != "" {
					err = fmt.Errorf("resume failed: %s", reason)
				} else {
					err = fmt.Errorf("resume failed: %w", err)
				}
				return respawnMsg{err: err}
			default:
				// slow starter; fetchAll will confirm
			}
		}
		return respawnMsg{client: c}
	}
}

// paintHook observes every repaint. It is nil in production (one nil check
// per frame) and set only by tests that pin the paint policy — e.g. that a
// forwarded live event is painted once instead of twice.
var paintHook func()

// setChatContent loads a rendered transcript into the chat viewport,
// skipping the re-measure when the string is unchanged.
//
// viewport.SetContent splits the string and then walks every line through
// ansi.StringWidth to find the longest one, so it costs O(transcript) —
// the single largest per-paint cost once a chat gets long, and measured at
// ~79% of a repaint. Skipping an identical string is safe: SetContent never
// resets YOffset (it only re-pins to the bottom when the offset overruns
// the line count), so a redundant call re-measures without moving the view.
func (m *Model) setChatContent(s string) {
	// "" doubles as "nothing loaded yet": an empty transcript still has to
	// go through, or a freshly built viewport would sit blank.
	if s != "" && s == m.chatContent {
		return
	}
	m.chatContent = s
	m.vp.SetContent(s)
}

// wheelTo routes one wheel report at column x to the sidebar when hovered
// and to the chat otherwise, returning the viewport's command.
//
// Scrolling only moves an offset — the transcript and the sidebar text are
// unchanged — so this deliberately does not repaint them. Re-rendering on
// every wheel event cost O(transcript) per event, so a single trackpad
// burst (tens of reports) overran the frame budget, the input queue backed
// up behind Update, and the view caught up long after the wheel stopped.
// Every path that actually changes content (Refresh, RefreshFollow, the
// streaming painters) owns its own SetContent.
func (m *Model) wheelTo(x int, msg tea.MouseMsg) tea.Cmd {
	var c tea.Cmd
	if m.overSide(x) {
		m.sideVp, c = vpUpdate(m.sideVp, msg)
	} else {
		m.vp, c = vpUpdate(m.vp, msg)
	}
	return c
}

func (m *Model) Refresh() {
	if !m.ready {
		return
	}
	if paintHook != nil {
		paintHook()
	}
	// only stick to bottom when already there — no jump while reading history
	follow := m.vp.AtBottom()
	m.setChatContent(m.renderBlocks())
	if follow {
		m.vp.GotoBottom()
	}
	now := time.Now()
	m.refreshSidebar(now)
	m.lastPaint = now
	m.pendingPaint = false
}

func (m *Model) refreshSidebar(now time.Time) {
	if !m.ready {
		return
	}
	m.sideShellRows = m.shellActivities()
	m.sideCache = m.sidebarContent(m.sideShellRows)
	m.sideCacheAt = now
	m.sideVp.SetContent(m.sideCache)
}

// ToggleSide hides/shows the sidebar and reflows chat+input widths
// (same math as the WindowSize handler).

func (m *Model) ToggleSide() {
	m.hideSide = !m.hideSide
	if !m.ready {
		return
	}
	w := m.mainW()
	m.vp.Width = w
	m.ta.SetWidth(w - 6)
	m.Refresh()
}

// SetTidy turns tidy mode on/off and persists it to the global prefs
// (~/.config/pitago/prefs.json), so the choice follows the user across
// every project and restarts. Returns the new value.
//
// The render cache is dropped rather than re-keyed: blockKey already
// folds Tidy in, but clearing is cheap and keeps the two paths honest.
func (m *Model) SetTidy(on bool) bool {
	m.Tidy = on
	m.renderCache = nil
	prefs := LoadPrefs(m.prefsPath)
	prefs.Tidy = on
	_ = SavePrefs(m.prefsPath, prefs)
	m.Refresh()
	return on
}

// ToggleTidy flips tidy mode and toasts the new state.
func (m *Model) ToggleTidy() bool {
	on := m.SetTidy(!m.Tidy)
	state := "on"
	if !on {
		state = "off"
	}
	m.AddBlock(Block{Kind: "notice", Text: "tidy mode " + state + " — tool calls show just their header"})
	return on
}

// TogglePlugins collapses/expands the sidebar PLUGINS list (click its
// header or /plugins). When the section is hidden (Sidebar tab default)
// the first toggle reveals it expanded instead of flipping blind state.
func (m *Model) TogglePlugins() {
	if !m.SideVisible(SidePlugins) {
		m.showPlugins = true
		pluginsFolded.Store(false)
		m.setSideVisible(SidePlugins, true)
	} else {
		m.showPlugins = !m.showPlugins
		pluginsFolded.Store(!m.showPlugins)
	}
	if !m.ready {
		return
	}
	m.Refresh()
	m.revealSideSection(SidePlugins)
}

// ToggleSideFold collapses/expands a foldable sidebar section (MCP servers,
// todos, workspace) from its header click or its command. When the section is
// hidden (Sidebar tab default) the first toggle reveals it expanded instead
// of flipping blind state — same contract as TogglePlugins.
func (m *Model) ToggleSideFold(key string) {
	switch key {
	case SidePlugins:
		m.TogglePlugins()
		return
	case SideLSP:
		m.ToggleLspSection()
		return
	}
	f := sideFold(key)
	if f == nil {
		return
	}
	if m.SideVisible(key) {
		f.Store(!f.Load())
	} else {
		m.setSideVisible(key, true)
		f.Store(false)
	}
	if !m.ready {
		return
	}
	m.Refresh()
	m.revealSideSection(key)
}

// ToggleLspSection collapses/expands the sidebar LSP diagnostics list (/lsp).
// When the section is hidden (Sidebar tab default) the first toggle reveals it
// expanded instead of flipping blind state — same contract as TogglePlugins.
func (m *Model) ToggleLspSection() {
	if !m.SideVisible(SideLSP) {
		m.setSideVisible(SideLSP, true)
		lspCollapsed.Store(false)
	} else {
		ToggleLspCollapsed()
	}
	if !m.ready {
		return
	}
	m.Refresh()
	m.revealSideSection(SideLSP)
}

// ToggleMouse flips mouse capture at runtime (/mouse): on = clickable
// sidebar + wheel scroll, off = native text selection.
// Arg parsing is pitago-owned (src/pitago); this is the thin MVC controller.
func (m *Model) ToggleMouse(arg string) tea.Cmd {
	on := pitago.ResolveMouse(arg, m.Mouse)
	m.Mouse = on
	if on {
		m.AddBlock(Block{Kind: "notice", Text: "mouse on — drag chat to select+copy (sidebar excluded) · right-click copy menu · sidebar click/wheel"})
	} else {
		m.AddBlock(Block{Kind: "notice", Text: "mouse off — native text selection · ↑↓ scrolls · Shift+↑↓ recalls history · sidebar scrolls with Ctrl+↑↓"})
	}
	if !m.ready {
		return nil
	}
	m.Refresh()
	if on {
		return tea.EnableMouseAllMotion
	}
	return tea.DisableMouse
}

// refreshFollow rebuilds content and jumps to bottom (for new content worth seeing).

func (m *Model) RefreshFollow() {
	if !m.ready {
		return
	}
	m.setChatContent(m.renderBlocks())
	m.vp.GotoBottom()
	now := time.Now()
	m.refreshSidebar(now)
	m.lastPaint = now
	m.pendingPaint = false
}

// refreshStreaming paints a high-frequency pi event (text/thinking delta,
// tool partial result) at most once per streamFrame: bursts mutate blocks
// on every event but share one SetContent, with a trailing flush tick so
// the last delta never stays stale. The sidebar rebuilds at most once per
// sideThrottle mid-burst.
func (m *Model) refreshStreaming() tea.Cmd {
	if !m.ready {
		return nil
	}
	if paintHook != nil && (m.lastPaint.IsZero() || time.Since(m.lastPaint) >= streamFrame) {
		paintHook()
	}
	now := time.Now()
	if !m.lastPaint.IsZero() && now.Sub(m.lastPaint) < streamFrame {
		if !m.pendingPaint {
			m.pendingPaint = true
			return streamFlushCmd(streamFrame - now.Sub(m.lastPaint))
		}
		return nil
	}
	follow := m.vp.AtBottom()
	m.setChatContent(m.renderBlocks())
	if follow {
		m.vp.GotoBottom()
	}
	if m.sideCache == "" || now.Sub(m.sideCacheAt) >= sideThrottle {
		m.refreshSidebar(now)
	}
	m.lastPaint = now
	m.pendingPaint = false
	return nil
}

// flushStreaming paints a previously coalesced streaming update.
func (m *Model) flushStreaming() {
	if !m.ready || !m.pendingPaint {
		return
	}
	m.pendingPaint = false
	follow := m.vp.AtBottom()
	m.setChatContent(m.renderBlocks())
	if follow {
		m.vp.GotoBottom()
	}
	now := time.Now()
	if m.sideCache == "" || now.Sub(m.sideCacheAt) >= sideThrottle {
		m.refreshSidebar(now)
	}
	m.lastPaint = now
}

// Cwd is the pi session working directory (picker loaders live outside
// this package and need it to find pi's session dir).
func (m *Model) Cwd() string { return m.cwd }

// ThinkLvl is the current thinking level for the /thinking picker.
func (m *Model) ThinkLvl() string { return m.thinkLvl }

// CycleThinking rotates to the next thinking level (Ctrl+T, no picker).
func (m *Model) CycleThinking() tea.Cmd {
	m.Status = "switching thinking…"
	m.Refresh()
	return func() tea.Msg {
		// Pi parity: pi's cycle command advances its own level order
		// (session.cycleThinkingLevel → {level}); pitago used to
		// recompute "next after current" from get_available_thinking_levels,
		// which drifts from pi the moment the level list or the current
		// level is not what pitago thinks it is.
		level, err := m.Pi.CycleThinkingLevel()
		if err != nil {
			return SettingsRefreshMsg{Err: err}
		}
		if level == "" {
			return SettingsRefreshMsg{Err: fmt.Errorf("no thinking levels")}
		}
		// Toast, not chat: rapid Ctrl+T replaces one popup instead of
		// spamming one line per press — same Notice path as /thinking.
		return SettingsRefreshMsg{Notice: "thinking → " + level, Level: level}
	}
}

// SetThinking switches to a specific thinking level (sidebar click).
func (m *Model) SetThinking(level string) tea.Cmd {
	m.Status = "switching thinking…"
	m.Refresh()
	return func() tea.Msg {
		if err := m.Pi.SetLevel(level); err != nil {
			return SettingsRefreshMsg{Err: err}
		}
		return SettingsRefreshMsg{Notice: "thinking → " + level, Level: level}
	}
}

// ThinkLevelsMsg carries get_available_thinking_levels for the sidebar list.
type ThinkLevelsMsg struct {
	Levels []string
	Err    error
}

// FetchLevels asks pi for the thinking levels of the current model. Fire
// and forget (unlike the blocking render path): the list is filled in when
// the message lands, and a failure just leaves it empty. Same shape as
// OpenThinking's fetch, without the dialog.
func (m *Model) FetchLevels() tea.Cmd {
	if m.Pi == nil {
		return nil
	}
	return func() tea.Msg {
		levels, err := m.Pi.GetLevels()
		return ThinkLevelsMsg{Levels: levels, Err: err}
	}
}

// OpenThinking shows the thinking-level picker (/thinking).
func (m *Model) OpenThinking() tea.Cmd {
	m.Status = "loading thinking levels…"
	m.Refresh()
	cur := m.ThinkLvl()
	return func() tea.Msg {
		levels, err := m.Pi.GetLevels()
		if err != nil {
			return PickerMsg{Kind: "thinking", Err: err}
		}
		return PickerMsg{Kind: "thinking", Options: levels, Current: cur}
	}
}

// SessionFile is the current pi session file ("": ephemeral/unknown).
func (m *Model) SessionFile() string { return m.sessionFile }

// NoSession reports whether this TUI runs without persisting sessions.
func (m *Model) NoSession() bool { return m.spawnOpts.NoSession }

// Builtin is one locally-executed slash command.
//
// Origin tells where the feature comes from and is shown in /help-style
// surfaces: "pi" re-implements one of pi's TUI-level builtins over RPC
// (pi's own builtins never arrive via get_commands), "pitago" is ours.
// Implementations live in src/builtin; this package only holds the table.
type Builtin struct {
	Name, Desc, Usage, Origin string
	Run                       func(m *Model, arg string) tea.Cmd
	// Hidden keeps a continuation entry out of the palette and out of
	// slash-command interception. It exists so a builtin that must do
	// blocking I/O off the event loop can split into "defer the I/O" and
	// "build the UI" halves, with Update re-entering the second half once
	// the first reports back. See BuiltinLoginDialog.
	Hidden bool
}

// BuiltinLoginDialog is the hidden continuation of the /login builtin: the
// picker build that runs on the event loop once the off-loop pi re-import
// (LoginSyncedMsg) has landed. app re-enters it via RunBuiltin, so the
// picker logic stays in src/builtin.
const BuiltinLoginDialog = "login-dialog"

// BuiltinMcpList is the hidden continuation of the /mcp builtin: the
// `pi mcp list --json` run plus the row builder. app re-enters it via
// RunBuiltin after every action that changes a server (sign-in,
// sign-out, exposure, enable, disable, reconnect), because the rows
// are pi-parity wording that belongs in src/builtin, not here.
const BuiltinMcpList = "mcp-list"

// BuiltinTrajectoryLive is the hidden live-refresh of /trajectory: app
// re-enters it (arg = the open window's scope) when pi reports a new step,
// so the open window follows the run without being reopened.
const BuiltinTrajectoryLive = "trajectory-live"

// ConfirmFunc runs the Enter action of a picker dialog kind.
// Implementations live in src/builtin (see Confirmers).
type ConfirmFunc func(m *Model, d *Dialog, ri int) (tea.Model, tea.Cmd)

// UseBuiltins wires the command registry (call once from main).
func (m *Model) UseBuiltins(b []Builtin, c map[string]ConfirmFunc) {
	m.builtins = b
	m.confirm = c
}

// Configure wires spawn options + config paths (call once from main).
func (m *Model) Configure(opts pirpc.Options, keyPath string) {
	m.spawnOpts = opts
	m.piSpawnFlags = map[string]bool{}
	m.KeyPath = keyPath
	m.AuthPath = pirpc.AuthStatePath()
	m.recentPath = pirpc.RecentPath()
	m.recentModels = recent.Load(m.recentPath)
	m.favPath = pirpc.FavPath()
	m.favModels = favorite.Load(m.favPath)
	m.favSet = favorite.Set(m.favModels)
	m.themePath = theme.ThemePath()
	saved := theme.Load(m.themePath)
	ApplyTheme(theme.Get(saved))
	m.ThemeName = theme.Get(saved).Name
	m.prefsPath = PrefsPath()
	prefs := LoadPrefs(m.prefsPath)
	// Spawn flags are session-only: they come from the command line (or
	// in-session toggles) and never persist across pitago restarts.
	m.syncSpawnFlagsFromOpts()
	m.HideThinking = prefs.HideThinking
	m.Tidy = prefs.Tidy
	m.SideWidth = prefs.SideWidth
	// Resolved once here: $SHELL is read from the environment, and a Cmd
	// must never read the model it was built from.
	m.shellBinPref = prefs.ShellBinary
	m.shellBin = resolveShellBinary(prefs.ShellBinary)
	m.Background = prefs.Background
	m.CurAgent = prefs.CurrentSubagent
	// Resolve, not raw read: a hand-edited or stale prefs.json must still
	// yield a drawable pet, never an empty sidebar block.
	m.PetName = pet.Resolve(prefs.Pet).Name
	// Same drift guard for the look: a missing or hand-edited petStyle
	// falls back to ascii rather than rendering an unknown style.
	m.PetStyle = pet.StyleASCII
	if pet.IsStyle(prefs.PetStyle) {
		m.PetStyle = prefs.PetStyle
	}
	m.savedModel = prefs.CurrentModel
	m.Side = prefs.Side
	m.SideOrder = normalizeSideOrder(prefs.SideOrder)
	m.CmdShortcuts = prefs.CmdShortcuts
	m.RecentCmds = prefs.RecentCmds
	m.SuggestPlugins = prefs.SuggestPlugins
	m.hideTaskWidget = !prefs.TaskWidgetVisible()
	m.loadTaskDisplay()
	palette.Win = prefs.EffectiveAutocompleteMax()
	m.ApplyImageSettings()
}

// ApplyImageSettings refreshes rendering from pi settings and invalidates
// image-heavy output after a settings change.
func (m *Model) ApplyImageSettings() {
	cfg := pirpc.ReadPiSettings()
	m.ShowImages = pirpc.PiBool(cfg, "terminal.showImages", true)
	width := pirpc.PiInt(cfg, "terminal.imageWidthCells", 60)
	if width < 10 || width > 200 {
		width = 60
	}
	m.ImageWidthCells = width
	m.ImageProtocol = terminal_image.DetectProtocol()
	m.renderCache = nil
	m.renderCacheKey = nil
}

// splitCommand splits "/name args" into its name and argument.
func splitCommand(text string) (string, string, bool) {
	if len(text) < 2 || text[0] != '/' {
		return "", "", false
	}
	rest := text[1:]
	name, arg := rest, ""
	if i := strings.Index(rest, " "); i >= 0 {
		name, arg = rest[:i], strings.TrimSpace(rest[i+1:])
	}
	if strings.Contains(name, "\n") || name == "" {
		return "", "", false
	}
	return name, arg, true
}

// FindPiCommand reports a slash command pi's own command handler consumes,
// i.e. one listed by get_commands as a builtin or an extension command.
// These are NOT model turns: pi answers them synchronously and — measured on
// `pi --mode rpc`, where `{"type":"prompt","message":"/team"}` emits
// extension_ui_request + message_start/message_end and nothing else — it
// sends no agent_start and no agent_settled.
//
// That is why they must not travel through sendCmd: that path sets
// m.thinking and m.Status = "pi is running…" up front and relies on
// agent_settled (or a get_state push, which only follows an event) to clear
// them. With no such event the footer spins "pi is running…" forever on an
// idle session, and Enter keeps steering instead of prompting.
//
// prompt and skill rows are deliberately excluded: those expand into real
// user text and DO open a turn, so they keep the sendCmd lifecycle.
func (m *Model) FindPiCommand(text string) (string, bool) {
	name, _, ok := splitCommand(text)
	if !ok {
		return "", false
	}
	for _, c := range m.Cmds {
		if !strings.EqualFold(strings.TrimSpace(c.Name), name) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(c.Source)) {
		case "builtin", "extension":
			return name, true
		}
	}
	return "", false
}

// FindBuiltin matches "/name" or "/name args" against the registry.
// Extension commands and chat text fall through to pi; see FindPiCommand
// for the split between a no-turn command forward and a model prompt.
func (m *Model) FindBuiltin(text string) (Builtin, string, bool) {
	name, arg, ok := splitCommand(text)
	if !ok {
		return Builtin{}, "", false
	}
	for _, b := range m.builtins {
		if b.Name == name && !b.Hidden {
			return b, arg, true
		}
	}
	return Builtin{}, "", false
}

// RunBuiltin executes a registry command by name (nil when unknown).
func (m *Model) RunBuiltin(name, arg string) tea.Cmd {
	for _, b := range m.builtins {
		if b.Name == name {
			return b.Run(m, arg)
		}
	}
	return nil
}

// BuiltinRepo exposes the registry as repo-style commands for the / popup.
// Pitago-only commands keep Source "pitago" so the popup shows [pitago]
// instead of [builtin] (pi-parity re-implements stay [builtin]).
func BuiltinRepo(builtins []Builtin) []pirpc.RepoCommand {
	out := make([]pirpc.RepoCommand, 0, len(builtins))
	for _, b := range builtins {
		if b.Hidden {
			continue // continuation entry, not a user command
		}
		src := "builtin"
		if b.Origin == "pitago" {
			src = "pitago"
		}
		out = append(out, pirpc.RepoCommand{Name: b.Name, Description: b.Desc, Source: src})
	}
	return out
}

// mergeCommands keeps the first command for each name. Builtins are passed
// first, so a native /team alias wins over the extension's same-named entry
// without showing duplicate rows in the command palette.
func mergeCommands(builtins []Builtin, cmds []pirpc.RepoCommand) []pirpc.RepoCommand {
	merged := append(BuiltinRepo(builtins), cmds...)
	seen := make(map[string]bool, len(merged))
	out := merged[:0]
	for _, c := range merged {
		key := strings.ToLower(strings.TrimSpace(c.Name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

// Post delivers a message into the running UI program from any goroutine
// (respawns use it to rewire the pi event stream). Set once from main before
// Run; nil in tests, which drive Update directly.
var Post tea.Sender

// WireClient routes a pi client's events into the UI program.
func WireClient(c *pirpc.Client) {
	c.SetOnEvent(func(e pirpc.Event) {
		if Post != nil {
			Post(piEventMsg{e})
		}
	})
}
