package builtin

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"

	tea "pitago/src/tui/ev"

	"pitago/src/app"
	"pitago/src/components/palette"
	"pitago/src/components/pet"
	"pitago/src/pirpc"
)

// openLogin is the /login entry point. The pi re-import is blocking file
// I/O, so it runs off the event loop and comes back as LoginSyncedMsg;
// buildLoginDialog then builds the picker on the event loop (it needs the
// real Model, and the union-import must already have landed).
func openLogin(m *app.Model, arg string) tea.Cmd {
	// Import pi → pitago first so logins added via stock `pi` (API keys
	// and OAuth) appear here (union, never overwrite). Opening /login is
	// the re-sync point; pitago also mirrors pi logins to pi_auth.json.
	keyPath := m.KeyPath
	authPath := m.AuthPath
	if authPath == "" {
		authPath = pirpc.AuthStatePath()
	}
	return func() tea.Msg {
		pirpc.SyncFromPi(keyPath)
		pirpc.SyncAuthStateFromPi(authPath)
		return app.LoginSyncedMsg{Arg: arg}
	}
}

// buildLoginDialog is the hidden continuation of /login (BuiltinLoginDialog):
// it runs on the event loop once the re-import has landed and does no I/O of
// its own. Two-pane picker: left = providers (API-key + OAuth-only +
// anything pi knows), right = saved keys + auth actions.
func buildLoginDialog(m *app.Model, arg string) tea.Cmd {
	seen := map[string]bool{}
	var provs []string
	for _, p := range pirpc.AllLoginProviders() {
		if !seen[p] {
			seen[p] = true
			provs = append(provs, p)
		}
	}
	for _, e := range pirpc.ListPiAuth() {
		if !seen[e.Provider] {
			seen[e.Provider] = true
			provs = append(provs, e.Provider)
		}
	}
	store := pirpc.LoadStore(m.KeyPath)
	oauth := map[string]bool{}
	for _, e := range pirpc.ListPiAuth() {
		if e.Type == "oauth" {
			oauth[e.Provider] = true
		}
	}
	conn := map[string]bool{}
	counts := map[string]int{}
	for _, prov := range provs {
		if e, ok := store[pirpc.LookupEnv(prov)]; ok && e != nil && len(e.Keys) > 0 {
			conn[prov] = true
			counts[prov] = len(e.Keys)
		}
		if oauth[prov] {
			conn[prov] = true
		}
	}
	// Connected providers float above the rest (model-picker rule).
	sorted := append([]string(nil), provs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return conn[sorted[i]] && !conn[sorted[j]]
	})
	d := &app.Dialog{
		Kind: "login", Title: "Provider login",
		Message: "Left: providers · right: keys + auth. Enter uses/adds, ⌫ deletes, s shows/hides, r renames, ^P models. Stays open; pi syncs behind.",
		Provs:   sorted, ProvConn: conn, LoginCounts: counts, OAuthConn: oauth,
		ProvFocus: true,
	}
	d.Reindex()
	// Exact /login <provider> focuses that provider; otherwise filter.
	want := strings.TrimSpace(arg)
	if want != "" {
		for i, idx := range d.PIdx {
			if strings.EqualFold(sorted[idx], want) {
				d.ProvCursor = i
				break
			}
			// label/env match (e.g. /login openrouter, /login codex)
			if lbl := pirpc.ProviderLabel(sorted[idx]); strings.EqualFold(lbl, want) || strings.EqualFold(pirpc.LookupEnv(sorted[idx]), want) {
				d.ProvCursor = i
				break
			}
		}
		// no exact hit → filter text
		if d.SelLoginProv() == "" || !strings.EqualFold(d.SelLoginProv(), want) {
			matched := false
			for _, idx := range d.PIdx {
				if strings.EqualFold(sorted[idx], want) {
					matched = true
					break
				}
			}
			if !matched {
				d.Filter = want
				d.Reindex()
			}
		}
	}
	m.RefreshLoginKeys(d)
	d.KeyCursor = 0
	m.Dialogs = append(m.Dialogs, d)
	m.Refresh()
	return nil
}

// openLoginMethod opens the method picker once a provider is chosen.

func openLoginMethod(m *app.Model, provider, env string) {
	d := &app.Dialog{
		Kind: "loginMethod", Title: "Login " + provider,
		Message:       "API key goes to pitago's private keystore (" + env + "), pi reconnects automatically. OAuth signs in here with pi's own login.",
		Options:       []string{"Enter API key", "OAuth / subscription", "Logged in — reload"},
		Descs:         []string{"save key + reconnect pi", "sign in (browser / device code)", "refresh model list"},
		LoginProvider: provider, LoginEnv: env,
	}
	d.Reindex()
	m.Dialogs = append(m.Dialogs, d)
	m.Refresh()
}

// openLogout opens the provider picker to delete the ACTIVE saved key or
// disconnect an OAuth subscription. Providers with several keys keep the
// rest (use /login to switch).

func openLogout(m *app.Model, arg string) tea.Cmd {
	keyPath := m.KeyPath
	authPath := m.AuthPath
	if authPath == "" {
		authPath = pirpc.AuthStatePath()
	}
	// Building the picker reads the keystore and pi's auth.json once per
	// provider, so the reads run off the event loop; the dialog is built
	// from app.LogoutListMsg. An exact /logout <provider> still tears down
	// directly, in the same Cmd.
	return func() tea.Msg {
		opts, descs := logoutProviders(keyPath)
		if len(opts) == 0 {
			return app.LogoutListMsg{Arg: arg}
		}
		for _, o := range opts {
			if strings.EqualFold(o, arg) {
				return logoutCmd(keyPath, authPath, o, pirpc.LookupEnv(o))()
			}
		}
		return app.LogoutListMsg{Arg: arg, Opts: opts, Descs: descs}
	}
}

// logoutProviders lists the logout-able providers with their key/OAuth
// summary. Pure file I/O: callers must run it off the event loop.
func logoutProviders(keyPath string) (opts, descs []string) {
	keys := pirpc.LoadKeys(keyPath)
	oauth := map[string]bool{}
	for _, e := range pirpc.ListPiAuth() {
		if e.Type == "oauth" {
			oauth[e.Provider] = true
		}
	}
	for _, p := range pirpc.AllLoginProviders() {
		env := pirpc.LookupEnv(p)
		_, hasKey := keys[env]
		if env == "" {
			hasKey = false
		}
		if !hasKey && !oauth[p] {
			continue
		}
		opts = append(opts, p)
		desc := pirpc.ProviderLabel(p)
		if env != "" {
			desc += " · " + env
		}
		if ks, active := pirpc.ListKeys(keyPath, env); env != "" && len(ks) > 0 {
			desc += fmt.Sprintf(" · %d key", len(ks))
			if len(ks) > 1 {
				desc += "s"
			}
			if active >= 0 && active < len(ks) {
				desc += " · active " + pirpc.MaskKey(ks[active])
			}
		}
		if oauth[p] {
			desc += " · OAuth"
		}
		descs = append(descs, desc)
	}
	// providers pi knows but pitago doesn't (custom oauth) still logout-able
	for _, e := range pirpc.ListPiAuth() {
		found := false
		for _, o := range opts {
			if o == e.Provider {
				found = true
				break
			}
		}
		if found {
			continue
		}
		opts = append(opts, e.Provider)
		descs = append(descs, e.Provider+" · "+e.Type+" (pi only)")
	}
	return opts, descs
}

// doLogout deletes the ACTIVE key then reconnects pi. With several keys
// left it switches to the next one and stays logged in. Providers with no
// saved keys but a pi OAuth entry get disconnected instead.

// doLogout resolves the paths on the event loop and hands the real work to
// logoutCmd, which runs off it.
func doLogout(m *app.Model, provider, desc string) tea.Cmd {
	authPath := m.AuthPath
	if authPath == "" {
		authPath = pirpc.AuthStatePath()
	}
	return logoutCmd(m.KeyPath, authPath, provider, pirpc.LookupEnv(provider))
}

// logoutCmd is the /logout teardown for one provider, with its paths already
// resolved. Every branch is blocking file I/O, and the OAuth fallback shares
// the same teardown, so the whole decision runs off the event loop and
// reports which branch it took. The notice and the respawn follow in app's
// LogoutDoneMsg / OAuthGoneMsg handlers.
func logoutCmd(keyPath, authPath, provider, env string) tea.Cmd {
	if env == "" {
		return func() tea.Msg { return teardownOAuth(provider, keyPath, authPath) }
	}
	return func() tea.Msg {
		keysBefore, active := pirpc.ListKeys(keyPath, env)
		if active < 0 {
			// No saved keys: maybe an OAuth login in pi — disconnect it.
			if _, _, ok := pirpc.PiOAuth(provider); ok {
				return teardownOAuth(provider, keyPath, authPath)
			}
			return app.LogoutDoneMsg{Provider: provider, Kind: "no-keys"}
		}
		masked := ""
		if active >= 0 && active < len(keysBefore) {
			masked = pirpc.MaskKey(keysBefore[active])
		}
		if err := pirpc.DeleteKeyAt(keyPath, env, active); err != nil {
			return app.LogoutDoneMsg{Provider: provider, Kind: "failed", Err: err}
		}
		// Keep pi in sync (auth.json wins over env): last key removes pi's
		// entry, otherwise pi follows the new active key. The re-read shares
		// this Cmd so the notice can never describe a pending write.
		pirpc.PushActiveFor(keyPath, provider, env)
		keys, _ := pirpc.ListKeys(keyPath, env)
		return app.LogoutDoneMsg{Provider: provider, Kind: "deleted", Masked: masked, Left: keys}
	}
}

// teardownOAuth drops pi's OAuth entry and pitago's mirror, reporting which
// way it went. DeletePiAuth's failure skips the mirror, as before. Shared by
// the /logout OAuth fallback and the disconnect actions.
func teardownOAuth(provider, keyPath, authPath string) app.OAuthGoneMsg {
	if err := pirpc.DropActiveOAuth(keyPath, provider); err != nil {
		return app.OAuthGoneMsg{Prov: provider, Err: err}
	}
	pirpc.ForgetAuthState(authPath, provider)
	pirpc.SyncAuthStateFromPi(authPath)
	return app.OAuthGoneMsg{Prov: provider}
}

// doOAuthLogout disconnects a pi subscription login: drops pi's OAuth
// entry + pitago's mirror, then reconnects. The teardown is blocking file
// I/O, so it runs off the event loop and lands as app.OAuthGoneMsg — which
// keeps DeletePiAuth's early-out (a failure skips the mirror) intact.
func doOAuthLogout(m *app.Model, provider, authPath string) tea.Cmd {
	keyPath := m.KeyPath
	return func() tea.Msg { return teardownOAuth(provider, keyPath, authPath) }
}

// respawnPi kills the old pi and respawns keeping the same session (to pick up added/removed keys).

// loadSettings fetches live state + pi settings file + pitago prefs to
// build the settings dialog (pi parity: the first rows are live agent
// state, the rest mirror stock pi's settings menu, grouped for scanning).
// arg seeds the filter (e.g. /settings network).
func loadSettings(m *app.Model, arg string) tea.Cmd {
	return func() tea.Msg {
		sst, err := loadSettingsState(m)
		if err != nil {
			return app.SettingsMsg{Err: err}
		}
		opts, descs, cats := settingsOptions(sst)
		return app.SettingsMsg{St: sst, Opts: opts, Descs: descs, Cats: cats, Filter: arg}
	}
}

// loadSettingsState reads RPC state, settings.json and local prefs.
func loadSettingsState(m *app.Model) (app.SettingsState, error) {
	var sst app.SettingsState
	st, err := m.Pi.GetState()
	if err != nil {
		return sst, err
	}
	if st.ThinkingLevel == "" {
		st.ThinkingLevel = "off"
	}
	cfg := pirpc.ReadPiSettings()
	sst = app.SettingsState{
		Steering: app.OrDefault(st.SteeringMode, pirpc.PiString(cfg, "steeringMode", "one-at-a-time")),
		FollowUp: app.OrDefault(st.FollowUpMode, pirpc.PiString(cfg, "followUpMode", "one-at-a-time")),
		// retry is settings.json-only (get_state does not carry it), so pi's
		// file is the truth: default enabled, same as pi reads it.
		AutoRetry:       pirpc.PiBool(cfg, "retry.enabled", true),
		AutoCompact:     st.AutoCompaction,
		Thinking:        st.ThinkingLevel,
		Model:           m.ModelLbl,
		Theme:           app.OrDefault(m.ThemeName, "default"),
		Vals:            fileSettingVals(cfg),
		HideThinking:    m.HideThinking,
		Tidy:            m.Tidy,
		AutocompleteMax: palette.Win,
		ShellBinary:     m.ShellBinaryPref(),
	}
	return sst, nil
}

func onoff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// fileSetting is one settings.json-backed (or pitago-local) /settings row.
// vals are the display values to cycle; toVal converts back to the file
// value; local rows apply instantly without reconnecting pi; group is the
// section header shown above the row (filter matches it too).
type fileSetting struct {
	label string
	group string
	path  string // dotted settings.json path ("" = pitago-local)
	vals  []string
	toVal func(disp string) any
	local bool
	note  string // bracket tag shown beside the label: "[pi TUI]" / "[pitago]"
	desc  string // pi's own description, shown in the row footer and matched by the filter
}

const (
	noteTUI    = "[pi TUI only]" // pi writes it, only pi's own TUI reads it
	notePitago = "[pitago only]" // pitago feature with no stock-pi equivalent
)

func boolVal(d string) any { return d == "on" }

func intVal(def int) func(string) any {
	return func(d string) any { return atoiOr(d, def) }
}

func strVal(d string) any { return d }

// enumRow builds a string-enum row.
func enumRow(label, group, path, note, desc string, vals ...string) fileSetting {
	return fileSetting{label: label, group: group, path: path, vals: vals, toVal: strVal, note: note, desc: desc}
}

// boolRow builds an on/off row.
func boolRow(label, group, path, note, desc string) fileSetting {
	return fileSetting{label: label, group: group, path: path, vals: []string{"on", "off"}, toVal: boolVal, note: note, desc: desc}
}

// intRow builds a numeric-choice row.
func intRow(label, group, path, note, desc string, def int, vals ...string) fileSetting {
	return fileSetting{label: label, group: group, path: path, vals: vals, toVal: intVal(def), note: note, desc: desc}
}

// strSettingDefs are pi's defaults for the string/number rows that read
// through the generic path (everything not special-cased in fileSettingVals).
var strSettingDefs = map[string]string{
	"sessionShareDestination":    "auto",
	"markdown.mermaid":           "streaming",
	"doubleEscapeAction":         "tree",
	"tuiMode":                    "fullscreen",
	"fullscreenExitOutput":       "transcript",
	"fullscreenScrollbar":        "auto",
	"fullscreenWheelScrollLines": "auto",
}

var intSettingDefs = map[string]int{
	"editorPaddingX":         0,
	"outputPad":              1,
	"autocompleteMaxVisible": 5,
}

var httpTimeoutVals = []string{"30 sec", "1 min", "2 min", "5 min", "disabled"}
var httpTimeoutMs = []int{30000, 60000, 120000, 300000, 0}

var trustVals = []string{"Ask", "Always trust", "Never trust"}
var trustKeys = []string{"ask", "always", "never"}

// fileSettings mirrors the applicable rows of stock pi's settings menu,
// grouped into sections for scanning (image block first, like pi's
// screenshot). Skipped as pi-TUI-only or submenu: hardware cursor,
// editor/output padding, clear-on-shrink, terminal progress, tui-mode,
// fullscreen×3, double-escape, mermaid, changelog, warnings + per-model
// thinking (submenus), telemetry UI (pitago has its own updater — the key
// is still writable via the file).
var fileSettings = []fileSetting{
	{label: "Skill commands", group: "Agent", path: "enableSkillCommands", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Show images", group: "Images", path: "terminal.showImages", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Image width", group: "Images", path: "terminal.imageWidthCells", vals: []string{"60", "80", "120"},
		toVal: func(d string) any { return atoiOr(d, 60) }},
	{label: "Auto-resize images", group: "Images", path: "images.autoResize", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Block images", group: "Images", path: "images.blockImages", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Transport", group: "Network", path: "transport", vals: []string{"auto", "sse", "websocket", "websocket-cached"},
		toVal: func(d string) any { return d }},
	{label: "HTTP idle timeout", group: "Network", path: "httpIdleTimeoutMs", vals: httpTimeoutVals,
		toVal: func(d string) any {
			for i, l := range httpTimeoutVals {
				if l == d {
					return httpTimeoutMs[i]
				}
			}
			return 300000
		}},
	{label: "Cache warming", group: "Network", path: "cacheWarming", vals: []string{"off", "streaming", "idle"},
		toVal: func(d string) any { return d }},
	{label: "Cache-miss notices", group: "Network", path: "showCacheMissNotices", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Hide thinking", group: "Display", path: "hideThinkingBlock", vals: []string{"on", "off"}, local: true,
		toVal: func(d string) any { return d == "on" }},
	{label: "Quiet startup", group: "Display", path: "quietStartup", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	{label: "Default project trust", group: "Privacy", path: "defaultProjectTrust", vals: trustVals,
		toVal: func(d string) any {
			for i, l := range trustVals {
				if l == d {
					return trustKeys[i]
				}
			}
			return "ask"
		}},
	{label: "Install telemetry", group: "Privacy", path: "enableInstallTelemetry", vals: []string{"on", "off"},
		toVal: func(d string) any { return d == "on" }},
	// Remaining stock-pi rows.
	enumRow("Session share destination", "Network", "sessionShareDestination", "",
		"Where /share uploads sessions (auto prefers Radius when authenticated, else GitHub Gist)", "auto", "gist", "radius"),
	enumRow("Mermaid diagrams", "Display", "markdown.mermaid", "",
		"Render Mermaid code blocks as Unicode diagrams", "off", "final", "streaming"),
	boolRow("Collapse changelog", "Display", "collapseChangelog", "", "Show condensed changelog after updates"),
	boolRow("Warn: Anthropic extra usage", "Privacy", "warnings.anthropicExtraUsage", "",
		"Warn when Anthropic subscription auth may use paid extra usage"),
	enumRow("Double-escape action", "Agent", "doubleEscapeAction", "",
		"Action when pressing Escape twice with an empty editor", "tree", "fork", "none"),
	{label: "Tree filter mode", group: "Agent", path: "treeFilterMode", vals: []string{"default", "no-tools", "user-only", "labeled-only", "all"}, local: true,
		toVal: strVal, desc: "Default filter when opening /tree"},
	// Stock-pi rows that only pi's own TUI reads (pitago renders itself);
	// they still round-trip settings.json so pi's TUI stays configurable.
	enumRow("TUI mode", "pi TUI", "tuiMode", noteTUI,
		"Interface layout; regular mode uses the terminal's normal scrollback", "regular", "fullscreen"),
	enumRow("Fullscreen exit output", "pi TUI", "fullscreenExitOutput", noteTUI,
		"Print the transcript or only a session resume hint when exiting fullscreen mode", "transcript", "resume-hint"),
	enumRow("Fullscreen scrollbar", "pi TUI", "fullscreenScrollbar", noteTUI,
		"Scrollbar behavior in fullscreen mode", "auto", "always", "hidden"),
	boolRow("Fullscreen copy on select", "pi TUI", "fullscreenCopyOnSelect", noteTUI,
		"Automatically copy selected text in fullscreen mode"),
	{label: "Fullscreen wheel scrolling", group: "pi TUI", path: "fullscreenWheelScrollLines",
		vals: []string{"auto", "1", "2", "3", "5", "10"}, note: noteTUI,
		desc: "Lines per mouse-wheel event in fullscreen mode",
		toVal: func(d string) any {
			if d == "auto" {
				return d
			}
			return atoiOr(d, 3)
		}},
	boolRow("Show hardware cursor", "pi TUI", "showHardwareCursor", noteTUI,
		"Use the terminal cursor instead of pi's drawn cursor"),
	intRow("Editor padding", "pi TUI", "editorPaddingX", noteTUI,
		"Horizontal padding for the input editor (0-3)", 0, "0", "1", "2", "3"),
	intRow("Output padding", "pi TUI", "outputPad", noteTUI,
		"Horizontal padding for messages, tool output and command output", 1, "0", "1"),
	intRow("Autocomplete max items", "pi TUI", "autocompleteMaxVisible", noteTUI,
		"Max visible items in pi's autocomplete dropdown (3-20)", 5, "3", "5", "7", "10", "15", "20"),
	boolRow("Clear on shrink", "pi TUI", "terminal.clearOnShrink", noteTUI,
		"Clear empty rows when content shrinks (may cause flicker)"),
	boolRow("Terminal progress", "pi TUI", "terminal.showTerminalProgress", noteTUI,
		"Show OSC 9;4 progress indicators in the terminal tab bar"),
	// Pitago's own knobs: no stock-pi equivalent.
	{label: "Tidy mode", group: "Pitago", path: "", vals: []string{"on", "off"}, local: true,
		toVal: boolVal, note: notePitago, desc: "Tool blocks render header-only"},
	{label: "Autocomplete max", group: "Pitago", path: "", vals: []string{"3", "5", "7", "10", "15", "20"}, local: true,
		toVal: intVal(10), note: notePitago, desc: "Max visible items in pitago's autocomplete palette"},
	{label: "Shell binary", group: "Pitago", path: "", vals: []string{"$SHELL", "/bin/sh", "/bin/bash"}, local: true,
		toVal: strVal, note: notePitago, desc: "Program used by shell mode"},
}

// fileSettingVals stringifies every file row's current value for display.
func fileSettingVals(cfg map[string]any) map[string]string {
	out := map[string]string{}
	for _, fr := range fileSettings {
		switch fr.path {
		case "terminal.imageWidthCells":
			out[fr.path] = itoa(pirpc.PiInt(cfg, fr.path, 60))
		case "httpIdleTimeoutMs":
			ms := pirpc.PiInt(cfg, fr.path, 300000)
			disp := fmt.Sprintf("%d ms", ms)
			for i, m := range httpTimeoutMs {
				if m == ms {
					disp = httpTimeoutVals[i]
				}
			}
			out[fr.path] = disp
		case "defaultProjectTrust":
			key := pirpc.PiString(cfg, fr.path, "ask")
			disp := key
			for i, k := range trustKeys {
				if k == key {
					disp = trustVals[i]
				}
			}
			out[fr.path] = disp
		case "transport":
			out[fr.path] = pirpc.PiString(cfg, fr.path, "auto")
		case "cacheWarming":
			out[fr.path] = pirpc.PiString(cfg, fr.path, "streaming")
		case "treeFilterMode":
			out[fr.path] = pirpc.PiString(cfg, fr.path, "default")
		default:
			if def, ok := strSettingDefs[fr.path]; ok {
				out[fr.path] = pirpc.PiDisplay(cfg, fr.path, def)
			} else if def, ok := intSettingDefs[fr.path]; ok {
				out[fr.path] = itoa(pirpc.PiInt(cfg, fr.path, def))
			} else {
				out[fr.path] = onoff(pirpc.PiBool(cfg, fr.path, fileSettingDef(fr.path)))
			}
		}
	}
	return out
}

// fileSettingDef is pi's default for each bool row (from pi's bundle).
func fileSettingDef(path string) bool {
	switch path {
	case "enableSkillCommands", "terminal.showImages", "images.autoResize",
		"enableInstallTelemetry", "fullscreenCopyOnSelect", "warnings.anthropicExtraUsage":
		return true
	}
	return false
}

func atoiOr(s string, def int) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return def
	}
	return n
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }

// nextVal cycles to the value after cur (wraps; unknown cur restarts at 0).
func nextVal(vals []string, cur string) string {
	for i, v := range vals {
		if v == cur {
			return vals[(i+1)%len(vals)]
		}
	}
	return vals[0]
}

// liveSettingGroups parallels the 7 live rows: agent state first, theme last.
var liveSettingGroups = []string{"Agent", "Agent", "Agent", "Agent", "Agent", "Agent", "Display"}

// localSettingVal is the current display value of a pitago-local settings
// row (one with no pi settings.json path). A single switch, so adding a
// third local row cannot silently fall through to the wrong one.
func localSettingVal(label string, st app.SettingsState) string {
	switch label {
	case "Hide thinking":
		return onoff(st.HideThinking)
	case "Tidy mode":
		return onoff(st.Tidy)
	case "Autocomplete max":
		return itoa(st.AutocompleteMax)
	case "Shell binary":
		// "" and "$SHELL" both mean "follow the login shell"; the row
		// shows the stored spelling so the cycle keeps its position.
		if st.ShellBinary == "" {
			return shellEnvSetting
		}
		return st.ShellBinary
	}
	return "—"
}

func settingsOptions(st app.SettingsState) ([]string, []string, []string) {
	opts := []string{
		"Model: " + st.Model,
		"Thinking: " + st.Thinking,
		"Steering: " + st.Steering,
		"Follow-up: " + st.FollowUp,
		"Auto-compact: " + onoff(st.AutoCompact),
		"Auto-retry: " + onoff(st.AutoRetry),
		"Theme: " + st.Theme,
	}
	descs := []string{
		"Enter: open model picker",
		"Enter: open thinking picker",
		"Enter: switch all/one-at-a-time",
		"Enter: switch all/one-at-a-time",
		"Enter: toggle",
		"Enter: toggle",
		"Enter: open theme picker",
	}
	cats := append([]string(nil), liveSettingGroups...)
	for _, fr := range fileSettings {
		disp := st.Vals[fr.path]
		if fr.path == "" { // pitago-local rows
			disp = localSettingVal(fr.label, st)
		}
		foot := "Enter: toggle"
		if len(fr.vals) > 2 {
			foot = "Enter: next"
		}
		if !fr.local {
			foot += " · reconnects pi"
		}
		label := fr.label
		if fr.note != "" {
			label += " " + fr.note
		}
		if fr.desc != "" {
			foot = fr.desc + " · " + foot
		}
		opts = append(opts, label+": "+disp)
		descs = append(descs, foot)
		cats = append(cats, fr.group)
	}
	return opts, descs, cats
}

// settingsAction handles Enter on each settings row.
func settingsAction(m *app.Model, ri int) (tea.Model, tea.Cmd) {
	if len(m.Dialogs) == 0 {
		return m, nil
	}
	d := m.Dialogs[0]
	st := d.Settings
	refresh := func() tea.Msg {
		sst, err := loadSettingsState(m)
		if err != nil {
			return app.SettingsMsg{Err: err}
		}
		opts, descs, cats := settingsOptions(sst)
		return app.SettingsMsg{St: sst, Opts: opts, Descs: descs, Cats: cats}
	}
	// file-backed rows (index 7+): cycle the value. Local rows apply
	// instantly; the rest write settings.json and reconnect pi (the
	// /login stay-open pattern: rows update optimistically, respawnMsg
	// lands behind the open dialog).
	if ri >= 7 {
		return settingsFileAction(m, d, st, ri-7)
	}
	switch ri {
	case 0: // model picker
		m.Dialogs = m.Dialogs[1:]
		m.Refresh()
		return m, m.RunBuiltin("model", "")
	case 1: // thinking picker
		m.Dialogs = m.Dialogs[1:]
		m.Refresh()
		return m, m.RunBuiltin("thinking", "")
	case 2:
		next := "all"
		if st.Steering == "all" {
			next = "one-at-a-time"
		}
		m.Status = "switching steering…"
		m.Refresh()
		return m, func() tea.Msg {
			if err := m.Pi.SetSteering(next); err != nil {
				return app.SettingsMsg{Err: err}
			}
			// No second writer: pi's set_steering_mode persists steeringMode
			// through its own SettingsManager, so the RPC is the only channel.
			return refresh()
		}
	case 3:
		next := "all"
		if st.FollowUp == "all" {
			next = "one-at-a-time"
		}
		m.Status = "switching follow-up…"
		m.Refresh()
		return m, func() tea.Msg {
			if err := m.Pi.SetFollowUp(next); err != nil {
				return app.SettingsMsg{Err: err}
			}
			// pi's set_follow_up_mode persists followUpMode itself.
			return refresh()
		}
	case 4:
		m.Status = "switching auto-compact…"
		m.Refresh()
		return m, func() tea.Msg {
			if err := m.Pi.SetAutoCompact(!st.AutoCompact); err != nil {
				return app.SettingsMsg{Err: err}
			}
			// pi's set_auto_compaction persists compaction.enabled itself.
			return refresh()
		}
	case 5:
		// pi has no retry getter (get_state omits it), so the row reads
		// settings.json — pi's own default is enabled. The toggle goes
		// through the RPC, which is also what persists retry.enabled; no local
		// mirror to keep in sync.
		auto := !st.AutoRetry
		m.Status = "switching auto-retry…"
		m.Refresh()
		return m, func() tea.Msg {
			if err := m.Pi.SetAutoRetry(auto); err != nil {
				return app.SettingsMsg{Err: err}
			}
			// pi's set_auto_retry persists retry.enabled itself.
			return refresh()
		}
	case 6: // theme → the hub's Theme section
		m.Dialogs = m.Dialogs[1:]
		m.Refresh()
		m.OpenThemeSettings()
	}
	return m, nil
}

// settingsFileAction cycles one fileSettings row: local rows apply instantly
// (+ prefs.json), the rest persist to settings.json and respawn pi.
func settingsFileAction(m *app.Model, d *app.Dialog, st app.SettingsState, fi int) (tea.Model, tea.Cmd) {
	if fi < 0 || fi >= len(fileSettings) {
		return m, nil
	}
	fr := fileSettings[fi]
	cur := st.Vals[fr.path]
	if fr.path == "" {
		cur = localSettingVal(fr.label, st)
	}
	next := nextVal(fr.vals, cur)
	if fr.local {
		save := applyLocalSetting(m, fr, next)
		st.HideThinking = m.HideThinking
		st.Tidy = m.Tidy
		if fr.path != "" {
			st.Vals = maps.Clone(st.Vals)
			if st.Vals == nil {
				st.Vals = make(map[string]string)
			}
			st.Vals[fr.path] = next
		}
		st.AutocompleteMax = palette.Win
		st.ShellBinary = m.ShellBinaryPref()
		opts, descs, cats := settingsOptions(st)
		d.Options, d.Descs, d.Providers, d.Settings = opts, descs, cats, st
		d.Reindex()
		m.Refresh()
		return m, save // in-memory state already applied; persistence deferred
	}
	m.Status = "saving " + strings.ToLower(fr.label) + "…"
	m.Refresh()
	// Blocking settings.json write, so it runs off the event loop. The row is
	// applied and pi respawned from the SettingWrittenMsg handler — after
	// the write lands, so the respawn still reads the new value.
	return m, func() tea.Msg {
		if err := pirpc.SetPiSetting(fr.path, fr.toVal(next)); err != nil {
			return app.SettingWrittenMsg{D: d, Path: fr.path, Err: err}
		}
		if st.Vals == nil {
			st.Vals = map[string]string{}
		}
		st.Vals[fr.path] = next
		// settingsOptions lives here, so the rebuilt rows ship in the
		// message: the handler must not recompute them off the loop.
		opts, descs, cats := settingsOptions(st)
		return app.SettingWrittenMsg{D: d, Path: fr.path, St: st,
			Opts: opts, Descs: descs, Cats: cats}
	}
}

// applyLocalSetting applies a pitago-local row instantly in memory and
// returns a Cmd that persists it off the event loop (errors were already
// ignored here, so the Cmd reports nothing back). Every value the Cmd needs
// is captured now: reading palette.Win or m inside the closure would pick up
// whatever the user did while the write was in flight.
func applyLocalSetting(m *app.Model, fr fileSetting, next string) tea.Cmd {
	prefsPath := m.PrefsPath()
	path, val := fr.path, fr.toVal(next)
	switch fr.label {
	case "Hide thinking":
		m.HideThinking = next == "on"
		hide := m.HideThinking
		return func() tea.Msg {
			// A refusal (unreadable settings.json, or a non-object on the
			// path) is silent in pitago's favour: the row would look toggled
			// while pi never changed. Report it through the shared notice
			// path — its error branch never touches the dialog, so no
			// respawn is triggered for these local rows.
			if err := pirpc.SetPiSetting(path, val); err != nil { // cross-compat with stock pi
				return app.SettingWrittenMsg{Err: err}
			}
			prefs := app.LoadPrefs(prefsPath)
			prefs.HideThinking = hide
			_ = app.SavePrefs(prefsPath, prefs)
			return nil
		}
	case "Autocomplete max":
		palette.Win = atoiOr(next, 10)
		win := palette.Win
		return func() tea.Msg {
			prefs := app.LoadPrefs(prefsPath)
			prefs.AutocompleteMax = win
			_ = app.SavePrefs(prefsPath, prefs)
			return nil
		}
	case "Tidy mode":
		// SetTidy flips the live render and persists the global pref; the
		// work is in-process only, so no Cmd and no settings.json write.
		m.SetTidy(next == "on")
		return nil
	case "Shell binary":
		// The resolved program is re-read by shell mode's next start; a
		// shell already running is left alone (see app.SetShellBinary).
		m.SetShellBinary(next)
		return nil
	case "Tree filter mode":
		return func() tea.Msg {
			if err := pirpc.SetPiSetting(path, val); err != nil { // /tree reads it live
				return app.SettingWrittenMsg{Err: err}
			}
			return nil
		}
	}
	return nil
}

// renderTree renders the session tree pi-style: branch connectors, a "• "
// prefix on the active leaf path, "[label] " bookmarks, and one pi-formatted
// row per entry (see treeRow). Usage entries are skipped like pi (their
// children still render). Read-only: pi's RPC has no navigate_tree, so
// branch switching stays in pi's own TUI.
func renderTree(nodes []pirpc.TreeNode, leaf, filter string) string {
	if len(nodes) == 0 {
		return "No entries in session"
	}
	tcm := buildToolCallMap(nodes)
	active := activePathIDs(nodes, leaf)
	var b strings.Builder
	count := 0
	var walk func(ns []pirpc.TreeNode, prefix string)
	walk = func(ns []pirpc.TreeNode, prefix string) {
		for i, n := range ns {
			if count >= 100 {
				return
			}
			if n.Entry.Type == "usage" {
				walk(n.Children, prefix)
				continue
			}
			if !treePassesFilter(n, filter) {
				walk(n.Children, prefix)
				continue
			}
			count++
			last := i == len(ns)-1
			branch, cont := "├── ", "│   "
			if last {
				branch, cont = "└── ", "    "
			}
			b.WriteString(prefix + branch + treeRow(n, tcm, active) + "\n")
			walk(n.Children, prefix+cont)
		}
	}
	walk(nodes, "")
	if count == 0 {
		return "No entries in session"
	}
	if count >= 100 {
		b.WriteString("…(truncated)\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// treePassesFilter mirrors stock pi's tree list filter: settings entries
// (label/model_change/...) show only in "all"; toolResults drop out in
// "no-tools"; "user-only" keeps user messages; "labeled-only" keeps
// bookmarked rows. Default hides the settings noise like pi.
func treePassesFilter(n pirpc.TreeNode, filter string) bool {
	e := n.Entry
	isSettings := e.Type == "label" || e.Type == "context_edit" || e.Type == "custom" ||
		e.Type == "model_change" || e.Type == "thinking_level_change" || e.Type == "session_info"
	switch filter {
	case "user-only":
		return e.Type == "message" && e.Message.Role == "user"
	case "no-tools":
		return !isSettings && !(e.Type == "message" && e.Message.Role == "toolResult")
	case "labeled-only":
		return n.Label != ""
	case "all":
		return true
	default:
		return !isSettings
	}
}

// buildToolCallMap indexes assistant toolCall blocks by id so toolResult
// rows can show what ran (pi keeps the same map for its tree list).
func buildToolCallMap(nodes []pirpc.TreeNode) map[string]pirpc.ContentBlock {
	m := map[string]pirpc.ContentBlock{}
	var walk func(ns []pirpc.TreeNode)
	walk = func(ns []pirpc.TreeNode) {
		for _, n := range ns {
			if n.Entry.Type == "message" {
				for _, bl := range pirpc.BlocksOf(n.Entry.Message.Content) {
					if bl.Type == "toolCall" && bl.ID != "" {
						m[bl.ID] = bl
					}
				}
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	return m
}

// activePathIDs marks the leaf and every ancestor up to the root (pi's
// buildActivePath: the "• " trail of the current branch).
func activePathIDs(nodes []pirpc.TreeNode, leaf string) map[string]bool {
	if leaf == "" {
		return nil
	}
	parent := map[string]string{}
	var walk func(ns []pirpc.TreeNode)
	walk = func(ns []pirpc.TreeNode) {
		for _, n := range ns {
			if n.Entry.ParentID != nil {
				parent[n.Entry.ID] = *n.Entry.ParentID
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	out := map[string]bool{leaf: true}
	for id := leaf; ; {
		p, ok := parent[id]
		if !ok || p == "" {
			break
		}
		out[p] = true
		id = p
	}
	return out
}

// activePathOrder is activePathIDs in order: the leaf's branch as an id
// slice root → leaf. The tree rows need it because "jump to message"
// numbers the transcript blocks, and that numbering follows the branch's
// chronological order, not the DFS order of the flat list.
func activePathOrder(nodes []pirpc.TreeNode, leaf string) []string {
	if leaf == "" {
		return nil
	}
	parent := map[string]string{}
	var walk func([]pirpc.TreeNode)
	walk = func(ns []pirpc.TreeNode) {
		for _, n := range ns {
			if n.Entry.ParentID != nil {
				parent[n.Entry.ID] = *n.Entry.ParentID
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	var rev []string
	for id := leaf; ; {
		rev = append(rev, id)
		p, ok := parent[id]
		if !ok || p == "" {
			break
		}
		id = p
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// treeRow is one pi tree-list row: "• " when on the active path,
// "[label] " bookmarks, then the entry text (pi's getEntryDisplayText,
// plain — colors stay in pi's TUI).
func treeRow(n pirpc.TreeNode, tcm map[string]pirpc.ContentBlock, active map[string]bool) string {
	e := n.Entry
	var content string
	switch e.Type {
	case "message":
		content = treeMessage(e, tcm)
	case "custom_message":
		content = "[" + e.CustomType + "]: " + treeNorm(pirpc.TextOf(e.Content))
	case "compaction":
		content = fmt.Sprintf("[compaction: %dk tokens]", (e.TokensBefore+500)/1000)
	case "branch_summary":
		content = "[branch summary]: " + treeNorm(e.Summary)
	case "model_change":
		content = "[model: " + app.OrDefault(e.ModelID, "?") + "]"
	case "thinking_level_change":
		content = "[thinking: " + app.OrDefault(e.ThinkingLevel, "?") + "]"
	case "custom":
		content = "[custom: " + e.CustomType + "]"
	case "label":
		lbl := e.Label
		if lbl == "" {
			lbl = "(cleared)"
		}
		content = "[label: " + lbl + "]"
	case "session_info":
		if e.Name != "" {
			content = "[title: " + e.Name + "]"
		} else {
			content = "[title: empty]"
		}
	default:
		content = e.Type + " " + app.ShortID(e.ID)
	}
	pre := ""
	if active[e.ID] {
		pre += "• "
	}
	if n.Label != "" {
		pre += "[" + n.Label + "] "
	}
	return pre + content
}

// treeMessage formats message entries like pi: "user: …", "assistant: …"
// (with (aborted)/error/(no content) fallbacks), toolResult as the tool
// call ("[read: path]", "[bash: cmd]", …) via the toolCall map, and
// bashExecution as "[bash]: command".
func treeMessage(e pirpc.TreeEntry, tcm map[string]pirpc.ContentBlock) string {
	msg := e.Message
	switch msg.Role {
	case "user":
		return "user: " + treeNorm(pirpc.TextOf(msg.Content))
	case "assistant":
		if t := treeNorm(pirpc.TextOf(msg.Content)); t != "" {
			return "assistant: " + t
		}
		if msg.StopReason == "aborted" {
			return "assistant: (aborted)"
		}
		if strings.TrimSpace(msg.ErrorMessage) != "" {
			err := treeNorm(msg.ErrorMessage)
			if r := []rune(err); len(r) > 80 {
				err = string(r[:80])
			}
			return "assistant: " + err
		}
		return "assistant: (no content)"
	case "toolResult":
		if msg.ToolCallID != "" {
			if tc, ok := tcm[msg.ToolCallID]; ok {
				return treeTool(tc.Name, tc.Arguments)
			}
		}
		return "[" + app.OrDefault(msg.ToolName, "tool") + "]"
	case "bashExecution":
		cmd := msg.Command
		if cmd == "" {
			cmd = pirpc.TextOf(msg.Content)
		}
		if target, isEdit := bashFileOp(cmd); target != "" {
			if isEdit {
				return "[edit]: " + target
			}
			return "[write]: " + target
		}
		return "[bash]: " + treeNorm(cmd)
	default:
		if msg.Role == "" {
			return "[message]"
		}
		return "[" + msg.Role + "]"
	}
}

// treeTool formats one tool call like pi's tree list ("[read: path:1-3]",
// "[bash: cmd]", "[grep: /pat/ in path]", …).
func treeTool(name string, args json.RawMessage) string {
	shortPath := func(keys ...string) string { return pirpc.Shorten(treeArg(args, keys...)) }
	switch strings.ToLower(name) {
	case "read":
		p := shortPath("path", "file_path")
		off, hasOff := treeArgNum(args, "offset")
		lim, hasLim := treeArgNum(args, "limit")
		if !hasOff && !hasLim {
			return "[read: " + p + "]"
		}
		start := 1
		if hasOff && off >= 1 {
			start = int(off)
		}
		if hasLim && lim >= 1 {
			return fmt.Sprintf("[read: %s:%d-%d]", p, start, start+int(lim)-1)
		}
		return fmt.Sprintf("[read: %s:%d]", p, start)
	case "write":
		return "[write: " + shortPath("path", "file_path") + "]"
	case "edit":
		return "[edit: " + shortPath("path", "file_path") + "]"
	case "bash":
		cmd := treeNorm(treeArg(args, "command"))
		if target, isEdit := bashFileOp(cmd); target != "" {
			if isEdit {
				return "[edit: " + target + "]"
			}
			return "[write: " + target + "]"
		}
		if r := []rune(cmd); len(r) > 50 {
			cmd = string(r[:50]) + "..."
		}
		return "[bash: " + cmd + "]"
	case "grep":
		pat := treeNorm(treeArg(args, "pattern"))
		if pat == "" {
			pat = "..."
		}
		return "[grep: /" + pat + "/ in " + app.OrDefault(shortPath("path"), ".") + "]"
	case "find":
		pat := treeNorm(treeArg(args, "pattern"))
		if pat == "" {
			pat = "..."
		}
		return "[find: " + pat + " in " + app.OrDefault(shortPath("path"), ".") + "]"
	case "ls":
		return "[ls: " + app.OrDefault(shortPath("path"), ".") + "]"
	default:
		s := strings.Join(strings.Fields(string(args)), " ")
		if s == "" || s == "null" {
			return "[" + name + "]"
		}
		if r := []rune(s); len(r) > 40 {
			return "[" + name + ": " + string(r[:40]) + "...]"
		}
		return "[" + name + ": " + s + "]"
	}
}

// bashFileOp detects file-modifying bash commands and names the target
// file: sed -i and >> append/patch in place (edit=true), > and tee overwrite
// (edit=false). "" for read-only or unrecognized commands — the label stays
// [bash: cmd]. Best-effort on compound commands (cd …; cmd): each ;/&&/||
// segment is checked, so a cd prefix never hides the mutation.
func bashFileOp(cmd string) (target string, edit bool) {
	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
			s = s[1 : len(s)-1]
		}
		return s
	}
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '|' || r == '&'
	}) {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "sed":
			inPlace := false
			for _, f := range fields[1:] {
				if strings.HasPrefix(f, "-i") {
					inPlace = true
				}
			}
			last := fields[len(fields)-1]
			if inPlace && len(fields) > 1 && !strings.HasPrefix(last, "-") && last != "-i" && !strings.HasPrefix(last, "-i.") {
				return unquote(last), true
			}
		case "tee":
			append_ := false
			var file string
			for _, f := range fields[1:] {
				if strings.HasPrefix(f, "-") {
					if strings.Contains(f, "a") { // -a / --append
						append_ = true
					}
					continue
				}
				file = f
			}
			if file != "" {
				return unquote(file), append_
			}
		}
	}
	// Shell redirection: > file overwrites (write), >> appends (edit).
	// The char before > must not be a digit or & so 2>/dev/null, &> and
	// numeric fd redirects never match.
	redir := regexp.MustCompile(`(^|[^\d&])(>>?)\s*([^\s;|&]+)`)
	for _, m := range redir.FindAllStringSubmatch(cmd, -1) {
		if m[2] == ">>" {
			return unquote(m[3]), true
		}
		return unquote(m[3]), false
	}
	return "", false
}

// treeArg reads one string field from tool-call JSON args ("": absent).
func treeArg(raw json.RawMessage, keys ...string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok || string(v) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			continue
		}
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// treeArgNum reads one numeric field from tool-call JSON args.
func treeArgNum(raw json.RawMessage, key string) (float64, bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || string(v) == "null" {
		return 0, false
	}
	var n float64
	if err := json.Unmarshal(v, &n); err != nil {
		return 0, false
	}
	return n, true
}

// treeNorm matches pi's row text: newline/tab → space, trimmed, 200 chars.
func treeNorm(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}

// Origin marks where a builtin feature comes from.
const (
	// shellEnvSetting is the "Shell binary" row's "follow the login shell"
	// value. app owns the resolution (it reads $SHELL); the row only needs
	// the spelling to cycle on and to write into prefs.json.
	shellEnvSetting = "$SHELL"
	// OriginPi re-implements one of pi's TUI-level builtins over RPC.
	// pi's own builtins never arrive via get_commands, so pitago intercepts
	// them locally instead of leaking "/..." text into the chat.
	OriginPi = "pi"
	// OriginPitago is pitago's own addition on top of pi.
	OriginPitago = "pitago"
)

// Builtin is one locally-executed slash command (implementation lives here,
// wire-up in src/app via UseBuiltins).
type Builtin = app.Builtin

// All lists every intercepted command: pi's BUILTIN_SLASH_COMMANDS plus
// pitago's own /recent. Anything else (extension/prompt/skill commands,
// chat text) falls through to pi via Prompt.
func All() []app.Builtin {
	pi := func(name, desc, usage string, run func(m *app.Model, arg string) tea.Cmd) app.Builtin {
		return app.Builtin{Name: name, Desc: desc, Usage: usage, Origin: OriginPi, Run: run}
	}
	all := []app.Builtin{
		pi("settings", "Open agent settings (model · thinking · steering · compact · retry)", "/settings [filter]", func(m *app.Model, arg string) tea.Cmd {
			m.Status = "loading settings…"
			m.Refresh()
			return loadSettings(m, arg)
		}),
		{
			Name: "pitago-setting", Desc: "Open Pitago settings hub (agent · skills · plugins · MCP · tools · tasks · sidebar)", Usage: "/pitago-setting",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.OpenPconfig()
				return nil
			},
		},
		pi("model", "<provider/model> — Select model (opens selector UI)", "/model", func(m *app.Model, arg string) tea.Cmd {
			m.Status = "loading models…"
			m.Refresh()
			return func() tea.Msg {
				models, err := m.Pi.GetModels()
				if err != nil {
					return app.PickerMsg{Kind: "model", Err: err}
				}
				opts := make([]string, 0, len(models))
				descs := make([]string, 0, len(models))
				provs := make([]string, 0, len(models))
				for _, mi := range models {
					opts = append(opts, mi.ID)
					descs = append(descs, mi.Name)
					provs = append(provs, mi.Provider)
				}
				return app.PickerMsg{Kind: "model", Options: opts, Descs: descs, Providers: provs, Models: models, Current: m.ModelLbl}
			}
		}),
		pi("mcp", "MCP server manager: add, sign in, tools, reconnect, exposure, enable/disable", "/mcp [login|logout|reconnect|add|remove]", func(m *app.Model, arg string) tea.Cmd {
			return openMcp(m, arg)
		}),
		{
			// Hidden continuation of /mcp: the `pi mcp list --json` run
			// plus the row builder. app re-enters this after every action
			// that changes a server, because the rows are pi-parity
			// wording that lives in src/builtin, not src/app.
			Name: app.BuiltinMcpList, Hidden: true,
			Run: func(m *app.Model, _ string) tea.Cmd { return loadMcp(m) },
		},
		pi("tree", "Navigate session tree (switch branches)", "/tree [default|no-tools|user-only|labeled-only|all]", func(m *app.Model, arg string) tea.Cmd {
			return m.OpenTree(arg)
		}),
		pi("thinking", "<level> — Set thinking level", "/thinking", func(m *app.Model, arg string) tea.Cmd {
			return m.OpenThinking()
		}),
		pi("compact", "[instructions] — Compact the session context now", "/compact [instructions]", func(m *app.Model, arg string) tea.Cmd {
			return compactSession(m, arg)
		}),
		pi("fork", "Fork the session from a previous user message", "/fork", func(m *app.Model, arg string) tea.Cmd {
			return forkPick(m)
		}),
		pi("clone", "Duplicate this session at the current position", "/clone", func(m *app.Model, arg string) tea.Cmd {
			return cloneSession(m)
		}),
		pi("name", "[name] — Show or set the session name", "/name [name]", func(m *app.Model, arg string) tea.Cmd {
			return nameSession(m, arg)
		}),
		pi("export", "[path] — Export the session as HTML", "/export [path.html]", func(m *app.Model, arg string) tea.Cmd {
			return exportSession(m, arg)
		}),
		{
			Name: "focus", Desc: "Pick a file, select lines, ask the AI about only that code (saves tokens)", Usage: "/focus [path[:start-end]]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.OpenFocus(arg)
			},
		},
		{
			Name: "trajectory", Desc: "Harness-style run trace (numbered steps · Enter views full step)", Usage: "/trajectory [all|tools|messages]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.Status = "loading trajectory…"
				m.Refresh()
				return loadTrajectory(m, arg)
			},
		},
		{
			// Hidden live refresh of an open /trajectory window: app
			// re-enters this (arg = the window's scope) on new steps.
			Name: app.BuiltinTrajectoryLive, Hidden: true,
			Run: func(m *app.Model, scope string) tea.Cmd { return loadTrajectoryLive(m, scope) },
		},
		{
			Name: "notification", Desc: "Browse notification history from this RAM run", Usage: "/notification [filter]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.OpenNotifications(arg)
				return nil
			},
		},
		pi("reload", "Reload keybindings, extensions, skills, prompts, themes, and context files", "/reload", func(m *app.Model, arg string) tea.Cmd {
			// No "reload" RPC exists (pi returns "Unknown command"), and a
			// plain GetCommands re-reads the already-loaded list — a `pi
			// install` done outside (or in the hub) never appears until the
			// process restarts. Respawn keeps the session and reloads
			// everything, like the /login stay-open pattern.
			m.AddBlock(app.Block{Kind: "notice", Text: "reloading extensions — reconnecting pi…"})
			return m.RespawnPi()
		}),
		pi("login", "<provider> — Configure provider authentication", "/login [provider]", func(m *app.Model, arg string) tea.Cmd {
			return openLogin(m, arg)
		}),
		{
			// Hidden continuation of /login: app re-enters this with the
			// original arg once openLogin's off-loop re-import reports back
			// (app.LoginSyncedMsg). Not a user command, so it stays out of
			// the palette and out of slash-command interception.
			Name: app.BuiltinLoginDialog, Hidden: true,
			Run: func(m *app.Model, arg string) tea.Cmd { return buildLoginDialog(m, arg) },
		},
		pi("logout", "Remove provider authentication", "/logout [provider]", func(m *app.Model, arg string) tea.Cmd {
			return openLogout(m, arg)
		}),
		pi("new", "Start a new session", "/new", func(m *app.Model, arg string) tea.Cmd {
			m.Status = "opening new session…"
			m.Refresh()
			return func() tea.Msg {
				return app.SessionResetMsg{Err: m.Pi.NewSession()}
			}
		}),
		pi("quit", "Quit pi", "/quit", func(m *app.Model, arg string) tea.Cmd {
			return tea.Quit
		}),
		pi("session", "Show session info and stats", "/session", func(m *app.Model, arg string) tea.Cmd {
			m.Status = "loading session info…"
			m.Refresh()
			return loadSession(m)
		}),
		pi("resume", "Resume a session (like pi)", "/resume [path]", func(m *app.Model, arg string) tea.Cmd {
			return m.OpenResume(arg)
		}),
		{
			Name: "subagent-herd", Desc: "Watch and manage running subagents (list · inspect · steer · stop)", Usage: "/subagent-herd",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.OpenSubagentHerd()
				return nil
			},
		},
		{
			Name: "recent", Desc: "Switch recent model (pitago)", Usage: "/recent",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.OpenRecents()
			},
		},
		{
			Name: "shells", Desc: "Inspect and stop active shells", Usage: "/shells",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.OpenShells()
			},
		},
		{
			Name: "yank", Desc: "Copy last assistant answer to clipboard (chat-only)", Usage: "/yank",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.YankLast()
			},
		},
		{
			Name: "copy", Desc: "Copy last assistant answer to clipboard (chat-only)", Usage: "/copy",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.YankLast()
			},
		},
		{
			Name: "copy-md", Desc: "Copy last assistant message as raw markdown", Usage: "/copy-md",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.CopyLastAs("md")
			},
		},
		{
			Name: "copy-tables", Desc: "Copy tables from last assistant message", Usage: "/copy-tables",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.CopyLastAs("tables")
			},
		},
		{
			Name: "copy-code", Desc: "Copy code blocks from last assistant message", Usage: "/copy-code",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.CopyLastAs("code")
			},
		},
		{
			Name: "sidebar", Desc: "Hide/show sidebar (hide for clean drag-select of chat)", Usage: "/sidebar",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.ToggleSide()
				return nil
			},
		},
		{
			Name: "plugins", Desc: "Collapse/expand installed pi plugins in the sidebar", Usage: "/plugins",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.TogglePlugins()
				return nil
			},
		},
		{
			Name: "lsp", Desc: "Collapse/expand language-server diagnostics in the sidebar", Usage: "/lsp",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.ToggleLspSection()
				return nil
			},
		},
		{
			// No /mcp fold command: that name is pi's MCP server manager.
			// The MCP sidebar section folds by clicking its header.
			Name: "todos", Desc: "Collapse/expand the todo list in the sidebar", Usage: "/todos",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.ToggleSideFold(app.SideTodos)
				return nil
			},
		},
		{
			Name: "workspace", Desc: "Collapse/expand the workspace file list in the sidebar", Usage: "/workspace",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.ToggleSideFold(app.SideWorkspace)
				return nil
			},
		},
		{
			Name: "mouse", Desc: "Toggle mouse — Alt+M · off for native text selection", Usage: "/mouse [on|off]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.ToggleMouse(arg)
			},
		},
		{
			Name: "theme", Desc: "Switch TUI theme (One Dark, Gruvbox, Catppuccin… — /theme lists all)", Usage: "/theme [name]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				if arg == "" {
					m.OpenThemeSettings()
					return nil
				}
				m.SetTheme(arg)
				return nil
			},
		},
		{
			Name: "pet", Desc: fmt.Sprintf("Pick the sidebar pet (%d animals + the ascii/classic looks — /pet lists all)", len(pet.Names())), Usage: "/pet [name|ascii|classic]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				if arg == "" {
					return m.OpenPet()
				}
				if m.SetPet(arg) {
					return nil
				}
				m.AddBlock(app.Block{Kind: "notice",
					Text: "unknown pet: " + arg + " — /pet lists all " + strconv.Itoa(len(pet.Entries())), Err: true})
				m.Refresh()
				return nil
			},
		},
		{
			// Provider quota is not a pi concept: no RPC carries usage, so
			// pitago reads each provider's own console endpoint (see
			// src/pirpc/quota.go). Opening the dialog IS the refetch trigger —
			// the user asking "what now?" is exactly when the 90s cache must
			// be bypassed — and QuotaMsg rebuilds the open dialog in place.
			Name: "quota", Desc: "Provider usage/quota — OpenCode Go windows, Zen budgets (read-only)", Usage: "/quota",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				d := app.QuotaDialog(m.Quota(), m.QuotaAt())
				m.Dialogs = append(m.Dialogs, d)
				m.Refresh()
				return m.RefreshQuota(false)
			},
		},
		{
			Name: "update", Desc: "Check + install pitago update (pitago)", Usage: "/update",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.Status = "checking for updates…"
				m.Refresh()
				return m.CheckUpdatesCmd(false)
			},
		},
		{
			Name: "tidy", Desc: "Tidy mode: tool calls collapse to one header line (/tidy on|off)", Usage: "/tidy [on|off]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				switch strings.ToLower(strings.TrimSpace(arg)) {
				case "on", "off":
					on := m.SetTidy(arg == "on")
					m.AddBlock(app.Block{Kind: "notice", Text: "tidy mode " + onoff(on) +
						" — tool calls show just their header"})
				default:
					m.ToggleTidy()
				}
				return nil
			},
		},
		{
			Name: "shortcuts", Desc: "Show keyboard shortcuts (/? or Ctrl+Shift+/)", Usage: "/shortcuts",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				// The standalone shortcuts window is gone: the settings
				// hub's Shortcuts section is the same list, plus the
				// hub-assigned Alt rows, and it can edit them.
				m.OpenKeysSettings()
				return nil
			},
		},
		{
			// Native replacement: pi-subagents renders via ui.custom,
			// which returns undefined in RPC mode (no menu appears).
			Name: "subagents", Desc: "Select subagent (shows ● current)", Usage: "/subagents [name|off]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				return m.OpenSubagents(arg)
			},
		},
		{
			Name: "live", Desc: "Follow a running pi session, read-only: live stream or its session file (/live again detaches)", Usage: "/live",
			Origin: OriginPitago,
			Run: func(m *app.Model, _ string) tea.Cmd {
				// No argument: /live lists the pi sessions in this
				// directory — streamable bridges first, then the session
				// files of pis that are running without the bridge — and
				// attaches to the picked one, or detaches when already
				// following. pitago never publishes its own session.
				return m.ToggleLiveSession()
			},
		},
		{
			Name: "team", Desc: "Open the live agent-team dashboard", Usage: "/team [worker-id]",
			Origin: OriginPitago,
			Run: func(m *app.Model, arg string) tea.Cmd {
				arg = strings.TrimSpace(arg)
				if arg != "" && len(strings.Fields(arg)) != 1 {
					m.AddBlock(app.Block{Kind: "notice", Text: "usage: /team [worker-id]"})
					m.Refresh()
					return nil
				}
				// The extension command is synchronous and does not start a
				// model turn. In RPC mode it answers with a custom message,
				// which the app turns into the full dashboard overlay — so a
				// bare forward is silent by construction: the RPC ack has no
				// body, and mid-turn pi buffers the custom message until the
				// turn ends. ForwardTeamCommand owns the observable window
				// (status while in flight, a delivered flag set from
				// openTeamDashboard, a bounded watchdog, and a queued notice
				// while a turn is streaming) instead of the plain forward.
				return m.ForwardTeamCommand("/team " + arg)
			},
		},
	}
	// Pi builtins with no RPC equivalent stay intercepted so they report
	// instead of leaking into the chat (old runBuiltin default branch).
	// Everything pi declares in dist/modes/rpc/rpc-types.d.ts is NOT here:
	// compact, fork, clone, name and export are driven over RPC above.
	for _, name := range []string{
		"scoped-models", "import", "share", "changelog", "hotkeys", "trust",
	} {
		name := name
		all = append(all, app.Builtin{
			Name: name, Desc: "pi TUI-only (no RPC equivalent)", Usage: "/" + name,
			Origin: OriginPi,
			Run: func(m *app.Model, arg string) tea.Cmd {
				m.AddBlock(app.Block{Kind: "notice", Text: fmt.Sprintf("/%s needs pi's own TUI — run it in pi directly", name)})
				m.Refresh()
				return nil
			},
		})
	}
	return all
}
