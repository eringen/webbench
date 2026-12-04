package main

import (
	"strings"
	"testing"
)

func TestTermScreenVimAltScreenAndScrollRegions(t *testing.T) {
	ts := newTermScreen(6, 20)
	// Populate main screen + scrollback before entering vim
	ts.Feed([]byte("main-prompt> vim\r\n"))
	for i := 0; i < 8; i++ {
		ts.Feed([]byte("old-line\r\n"))
	}
	if len(ts.scrollback) == 0 {
		t.Fatal("expected scrollback on main screen")
	}

	// Enter alt screen like vim/nvim (\x1b[?1049h), set scroll region 1..5 (\x1b[1;5r), draw lines + bottom status line
	ts.Feed([]byte("\x1b[?1049h\x1b[1;5r"))
	ts.Feed([]byte("\x1b[1;1Hline1\x1b[2;1Hline2\x1b[3;1Hline3\x1b[4;1Hline4\x1b[5;1Hline5"))
	ts.Feed([]byte("\x1b[6;1H-- INSERT --"))

	// Scroll up inside region [1..5] via LF at row 5 (1-based) — row 6 status line must remain untouched!
	ts.Feed([]byte("\x1b[5;1H\nline6"))
	html := ts.RenderHTML(true)
	if strings.Contains(html, "old-line") {
		t.Fatalf("alt screen leaked scrollback:\n%s", html)
	}
	lines := strings.Split(html, "\n")
	if len(lines) != 6 {
		t.Fatalf("expected 6 alt-screen lines, got %d:\n%s", len(lines), html)
	}
	if !strings.HasPrefix(lines[0], "line2") || !strings.HasPrefix(lines[4], "line6") || !strings.Contains(lines[5], "-- INSERT --") {
		t.Fatalf("unexpected scroll-up result:\n%s", html)
	}

	// Reverse Index (ESC M) at top of scroll region scrolls region down, leaving row 6 untouched
	ts.Feed([]byte("\x1b[1;1H\x1bMline1-back"))
	html2 := ts.RenderHTML(true)
	lines2 := strings.Split(html2, "\n")
	if !strings.HasPrefix(lines2[0], "line1-back") || !strings.HasPrefix(lines2[1], "line2") || !strings.Contains(lines2[5], "-- INSERT --") {
		t.Fatalf("unexpected reverse-index result:\n%s", html2)
	}

	// Insert Line (CSI L) and Delete Line (CSI M)
	ts.Feed([]byte("\x1b[2;1H\x1b[1Linserted"))
	lines3 := strings.Split(ts.RenderHTML(true), "\n")
	if !strings.HasPrefix(lines3[1], "inserted") || !strings.HasPrefix(lines3[2], "line2") {
		t.Fatalf("unexpected IL result:\n%v", lines3)
	}
	ts.Feed([]byte("\x1b[2;1H\x1b[1M"))
	lines4 := strings.Split(ts.RenderHTML(false), "\n")
	if !strings.HasPrefix(lines4[1], "line2") {
		t.Fatalf("unexpected DL result:\n%v", lines4)
	}

	// Exit alt screen (\x1b[?1049l) restores main screen + scrollback
	ts.Feed([]byte("\x1b[?1049l"))
	if ts.altScreen {
		t.Fatal("expected altScreen == false after ?1049l")
	}
	restored := ts.RenderHTML(true)
	if !strings.Contains(restored, "old-line") {
		t.Fatalf("expected main screen restored, got:\n%s", restored)
	}
}

func TestTermScreenDeferredWrapRepAndResize(t *testing.T) {
	ts := newTermScreen(4, 10)
	ts.Feed([]byte("\x1b[?1049h\x1b[1;1HTOP"))
	// Write into the very last cell (row 4, col 10) — deferred wrap must NOT scroll TOP off screen!
	ts.Feed([]byte("\x1b[4;1H1234567890"))
	lines := strings.Split(ts.RenderHTML(true), "\n")
	if !strings.HasPrefix(lines[0], "TOP") || !strings.Contains(lines[3], "123456789") {
		t.Fatalf("writing last cell scrolled unexpectedly:\n%v", lines)
	}

	// REP (CSI b) repeats preceding char
	ts.Feed([]byte("\x1b[2;1H~\x1b[4b"))
	lines2 := strings.Split(ts.RenderHTML(true), "\n")
	if !strings.HasPrefix(lines2[1], "~~~~~") {
		t.Fatalf("expected REP to produce '~~~~~', got %q", lines2[1])
	}

	// CSI 2 J clears without resetting cursor
	ts.Feed([]byte("\x1b[3;5H\x1b[2J"))
	if ts.r != 2 || ts.c != 4 {
		t.Fatalf("CSI 2 J moved cursor to (%d,%d), expected (2,4)", ts.r, ts.c)
	}

	// Resize adjusts screen dimensions cleanly
	ts.Resize(12, 40)
	if ts.rows != 12 || ts.cols != 40 || len(ts.grid) != 12 || len(ts.grid[0]) != 40 {
		t.Fatalf("unexpected resized dimensions: %dx%d", ts.rows, ts.cols)
	}
}

func TestTermScreenDistinctFolderAndFileColors(t *testing.T) {
	ts := newTermScreen(4, 60)
	// Simulate ls output: folder (blue), regular file (default), executable (green), symlink (cyan), archive (red)
	ts.Feed([]byte("\x1b[1;34mDocs\x1b[0m  readme.txt  \x1b[1;32mrun.sh\x1b[0m  \x1b[36mlink\x1b[0m  \x1b[31mapp.zip\x1b[0m"))
	html := ts.RenderHTML(false)
	for _, want := range []string{
		`<span class="wb-term-blue">Docs</span>`,
		`  readme.txt  `,
		`<span class="wb-term-green">run.sh</span>`,
		`<span class="wb-term-cyan">link</span>`,
		`<span class="wb-term-red">app.zip</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("expected %q in rendered shell HTML, got:\n%s", want, html)
		}
	}
}
