package tviewrt

import (
	"io"
	"testing"

	"github.com/gdamore/tcell/v2"

	"pitago/src/components/cells"
	"pitago/src/tui/ev"
	"pitago/src/tui/widgets"
)

// The composer caret must be the terminal's real cursor so IME composition
// text (Vietnamese Telex, CJK) appears where the user types.
func TestEditorCaretUsesRealCursor(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(40, 6)
	scr.HideCursor()

	p := &editorPane{Box: newRichPane(nil).Box, cache: cells.NewCache(16), styles: widgets.DefaultMenuBarStyles()}
	p.SetBorder(true).SetBorderPadding(0, 0, 1, 1)
	p.view = ev.EditorView{Rows: []ev.EditorRow{{Prompt: "> ", Text: "xin chào", Caret: 3}}}
	p.SetRect(0, 0, 40, 4)
	p.Draw(scr)
	scr.Show()

	x, y, visible := scr.GetCursor()
	// border(1) + padding(1) + prompt(2) + caret(3)
	if !visible || x != 7 || y != 1 {
		t.Fatalf("cursor = (%d,%d) visible=%v, want (7,1) visible", x, y, visible)
	}
}

func TestEditorShimmerTitleMovesWithTick(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(40, 6)

	p := &editorPane{Box: newRichPane(nil).Box, cache: cells.NewCache(16),
		styles: widgets.DefaultMenuBarStyles(), titleColor: tcell.ColorGray}
	p.SetBorder(true).SetBorderPadding(0, 0, 1, 1).SetTitle("")
	p.SetRect(0, 0, 40, 4)
	p.view = ev.EditorView{Title: "Thinking... 1s", Shimmer: true,
		Rows: []ev.EditorRow{{Prompt: "> ", Text: "go test"}}}
	p.view.ShimmerFrame = 0
	p.Draw(scr)
	scr.Show()
	r0, _, st0, _ := scr.GetContent(1, 0)
	p.view.ShimmerFrame = 4
	p.Draw(scr)
	scr.Show()
	r1, _, st1, _ := scr.GetContent(1, 0)
	if r0 != 'T' || r1 != 'T' || st0 == st1 {
		t.Fatalf("shimmer must recolor the title without changing it: %q/%v then %q/%v", r0, st0, r1, st1)
	}
}

func TestEditorDoubleBorderKeepsTitle(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(40, 6)

	p := &editorPane{Box: newRichPane(nil).Box, cache: cells.NewCache(16),
		styles: widgets.DefaultMenuBarStyles(), titleColor: tcell.ColorWhite}
	p.SetBorder(true).SetBorderPadding(0, 0, 1, 1).SetTitle("PLAN")
	p.view = ev.EditorView{DoubleBorder: true, Rows: []ev.EditorRow{{Prompt: "> ", Text: "go test"}}}
	p.SetRect(0, 0, 40, 4)
	p.Draw(scr)
	scr.Show()

	for _, tc := range []struct {
		x, y int
		want rune
	}{
		{0, 0, '╔'}, {10, 0, '═'}, {39, 0, '╗'},
		{0, 1, '║'}, {39, 1, '║'},
		{0, 3, '╚'}, {10, 3, '═'}, {39, 3, '╝'},
		{1, 0, 'P'},
	} {
		got, _, _, _ := scr.GetContent(tc.x, tc.y)
		if got != tc.want {
			t.Errorf("cell (%d,%d) = %q, want %q", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestWorkspaceSidebarPosition(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(100, 10)

	p := newWorkspace(io.Discard)
	v := ev.WorkspaceView{
		MainWidth: 70, SidebarWidth: 30, Header: "Header", Sidebar: []string{"Sidebar"},
		Chat:   ev.TranscriptView{Height: 6},
		Toasts: []ev.ToastView{{Text: "Toast", Remaining: 1}},
	}
	for _, left := range []bool{false, true} {
		v.SidebarLeft = left
		p.draw(scr, 0, 0, 100, 10, v, widgets.DefaultMenuBarStyles(), ev.NativePalette{})
		headerX, sideX := 0, 70
		if left {
			headerX, sideX = 30, 0
		}
		if x, _, _, _ := p.header.GetRect(); x != headerX {
			t.Fatalf("sidebarLeft=%t: header at %d, want %d", left, x, headerX)
		}
		if x, _, _, _ := p.sidebar.GetRect(); x != sideX {
			t.Fatalf("sidebarLeft=%t: sidebar at %d, want %d", left, x, sideX)
		}
		if x, _, w, _ := p.toasts.GetRect(); x+w != headerX+v.MainWidth {
			t.Fatalf("sidebarLeft=%t: toast is outside the main column", left)
		}
	}
}
