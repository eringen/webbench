package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	termDefaultRows = 24
	termDefaultCols = 92
	maxScrollback   = 250
)

const (
	termFGDefault uint8 = iota
	termFGRed
	termFGGreen
	termFGYellow
	termFGBlue
	termFGMagenta
	termFGCyan
	termFGWhite
	termFGDim
)

type termCell struct {
	ch  rune
	inv bool
	fg  uint8
}

type TermScreen struct {
	rows           int
	cols           int
	grid           [][]termCell
	scrollback     [][]termCell
	r, c           int
	savedR, savedC int
	scrollTop      int
	scrollBot      int
	pendingWrap    bool
	cursorHidden   bool
	lastRune       rune
	altScreen      bool
	mainGrid       [][]termCell
	mainR, mainC   int
	mainSavedR     int
	mainSavedC     int
	mainScrollTop  int
	mainScrollBot  int
	curInv         bool
	curFG          uint8
	utfBuf         []byte
	escState       int // 0=normal, 1=ESC, 2=CSI, 3=OSC, 4=charset, 5=OSC-ESC, 6=DCS/APC, 7=DCS-ESC
	escBuf         strings.Builder
	replies        bytes.Buffer
	oscCwd         string
	oscShell       string
	oscCmd         string
	oscPID         int
}

func newTermScreen(rows, cols int) *TermScreen {
	t := &TermScreen{rows: rows, cols: cols}
	t.resetGrid()
	return t
}

func blankRow(cols int) []termCell {
	row := make([]termCell, cols)
	for i := range row {
		row[i].ch = ' '
	}
	return row
}

func (t *TermScreen) resetGrid() {
	t.grid = make([][]termCell, t.rows)
	for i := 0; i < t.rows; i++ {
		t.grid[i] = blankRow(t.cols)
	}
	t.r, t.c = 0, 0
	t.scrollTop = 0
	t.scrollBot = t.rows - 1
	t.pendingWrap = false
}

func (t *TermScreen) clearGrid() {
	for i := 0; i < t.rows; i++ {
		t.grid[i] = blankRow(t.cols)
	}
	t.pendingWrap = false
}

func resizeGrid(old [][]termCell, rows, cols int) [][]termCell {
	ng := make([][]termCell, rows)
	for y := 0; y < rows; y++ {
		ng[y] = blankRow(cols)
		if y < len(old) {
			copy(ng[y], old[y][:min(len(old[y]), cols)])
		}
	}
	return ng
}

func (t *TermScreen) Resize(rows, cols int) {
	if rows < 4 || cols < 20 || (rows == t.rows && cols == t.cols) {
		return
	}
	t.grid = resizeGrid(t.grid, rows, cols)
	if t.mainGrid != nil {
		t.mainGrid = resizeGrid(t.mainGrid, rows, cols)
		t.mainR = clamp(t.mainR, 0, rows-1)
		t.mainC = clamp(t.mainC, 0, cols-1)
		t.mainScrollTop = 0
		t.mainScrollBot = rows - 1
	}
	t.rows = rows
	t.cols = cols
	t.r = clamp(t.r, 0, rows-1)
	t.c = clamp(t.c, 0, cols-1)
	t.savedR = clamp(t.savedR, 0, rows-1)
	t.savedC = clamp(t.savedC, 0, cols-1)
	t.scrollTop = 0
	t.scrollBot = rows - 1
	t.pendingWrap = false
}

func (t *TermScreen) enterAltScreen(saveCursor bool) {
	if t.altScreen {
		return
	}
	t.mainGrid = t.grid
	t.mainR, t.mainC = t.r, t.c
	t.mainSavedR, t.mainSavedC = t.savedR, t.savedC
	t.mainScrollTop, t.mainScrollBot = t.scrollTop, t.scrollBot
	if saveCursor {
		t.savedR, t.savedC = t.r, t.c
	}
	t.altScreen = true
	t.resetGrid()
}

func (t *TermScreen) exitAltScreen(restoreCursor bool) {
	if !t.altScreen {
		return
	}
	t.altScreen = false
	if t.mainGrid != nil {
		t.grid = resizeGrid(t.mainGrid, t.rows, t.cols)
		t.mainGrid = nil
	} else {
		t.resetGrid()
	}
	if restoreCursor {
		t.r = clamp(t.mainR, 0, t.rows-1)
		t.c = clamp(t.mainC, 0, t.cols-1)
		t.savedR = clamp(t.mainSavedR, 0, t.rows-1)
		t.savedC = clamp(t.mainSavedC, 0, t.cols-1)
	}
	t.scrollTop = clamp(t.mainScrollTop, 0, t.rows-1)
	t.scrollBot = clamp(t.mainScrollBot, t.scrollTop, t.rows-1)
	t.pendingWrap = false
}

func (t *TermScreen) DrainReplies() []byte {
	if t.replies.Len() == 0 {
		return nil
	}
	out := append([]byte(nil), t.replies.Bytes()...)
	t.replies.Reset()
	return out
}

func (t *TermScreen) Feed(chunk []byte) {
	t.utfBuf = append(t.utfBuf, chunk...)
	for len(t.utfBuf) > 0 {
		if t.utfBuf[0] < 0x80 {
			ch := rune(t.utfBuf[0])
			t.utfBuf = t.utfBuf[1:]
			t.step(ch)
			continue
		}
		if !utf8.FullRune(t.utfBuf) {
			if len(t.utfBuf) >= 4 {
				t.utfBuf = t.utfBuf[1:]
				continue
			}
			break
		}
		ch, sz := utf8.DecodeRune(t.utfBuf)
		t.utfBuf = t.utfBuf[sz:]
		if ch != utf8.RuneError {
			t.step(ch)
		}
	}
}

func (t *TermScreen) step(ch rune) {
	switch t.escState {
	case 1: // Saw ESC
		switch ch {
		case '[':
			t.escState = 2
			t.escBuf.Reset()
		case ']':
			t.escState = 3
			t.escBuf.Reset()
		case 'P', '_', '^', 'X': // DCS / APC / PM / SOS strings (terminated by ST)
			t.escState = 6
		case '(', ')', '*', '+':
			t.escState = 4
		case '7':
			t.savedR, t.savedC = t.r, t.c
			t.escState = 0
		case '8':
			t.r, t.c = clamp(t.savedR, 0, t.rows-1), clamp(t.savedC, 0, t.cols-1)
			t.pendingWrap = false
			t.escState = 0
		case 'c':
			t.altScreen = false
			t.mainGrid = nil
			t.scrollback = nil
			t.cursorHidden = false
			t.resetGrid()
			t.curInv, t.curFG = false, termFGDefault
			t.escState = 0
		case 'D': // Index (IND)
			t.lineFeed()
			t.escState = 0
		case 'E': // Next Line (NEL)
			t.c = 0
			t.lineFeed()
			t.escState = 0
		case 'M': // Reverse Index (RI)
			t.reverseIndex()
			t.escState = 0
		default:
			t.escState = 0
		}
		return

	case 2: // Inside CSI: ESC [ ...
		if ch >= 0x40 && ch <= 0x7e {
			t.execCSI(t.escBuf.String(), ch)
			t.escState = 0
		} else if t.escBuf.Len() < 96 {
			t.escBuf.WriteRune(ch)
		} else {
			t.escState = 0
		}
		return

	case 3: // Inside OSC: ESC ] ...
		if ch == '\x07' {
			t.execOSC(t.escBuf.String())
			t.escState = 0
		} else if ch == '\x1b' {
			t.escState = 5
		} else if t.escBuf.Len() < 512 {
			t.escBuf.WriteRune(ch)
		}
		return

	case 4: // Charset single byte
		t.escState = 0
		return

	case 5: // ESC inside OSC
		t.execOSC(t.escBuf.String())
		t.escState = 0
		if ch != '\\' {
			t.step(ch)
		}
		return

	case 6: // Inside DCS / APC string until BEL or ESC \
		if ch == '\x07' {
			t.escState = 0
		} else if ch == '\x1b' {
			t.escState = 7
		}
		return

	case 7: // ESC inside DCS / APC
		t.escState = 0
		if ch != '\\' {
			t.step(ch)
		}
		return
	}

	switch ch {
	case '\x1b':
		t.escState = 1
	case '\r':
		t.c = 0
		t.pendingWrap = false
	case '\n', '\v':
		t.lineFeed()
	case '\f':
		t.clearGrid()
		t.r, t.c = 0, 0
	case '\b':
		t.pendingWrap = false
		if t.c > 0 {
			t.c--
		}
	case '\t':
		t.pendingWrap = false
		next := ((t.c / 8) + 1) * 8
		if next >= t.cols {
			next = t.cols - 1
		}
		t.c = next
	case '\x07', '\x00':
		// ignore BEL/NUL
	default:
		if ch < 0x20 || ch == 0x7f {
			return
		}
		t.putRune(ch)
	}
}

func (t *TermScreen) putRune(ch rune) {
	if t.pendingWrap {
		t.c = 0
		t.lineFeed()
	}
	if t.c >= t.cols {
		t.c = t.cols - 1
	}
	t.grid[t.r][t.c] = termCell{ch: ch, inv: t.curInv, fg: t.curFG}
	t.lastRune = ch
	if t.c == t.cols-1 {
		t.pendingWrap = true
	} else {
		t.c++
	}
}

func (t *TermScreen) scrollUpRegion(top, bot, n int) {
	if top < 0 {
		top = 0
	}
	if bot >= t.rows {
		bot = t.rows - 1
	}
	if top > bot || n <= 0 {
		return
	}
	height := bot - top + 1
	if n > height {
		n = height
	}
	if !t.altScreen && top == 0 && bot == t.rows-1 {
		for i := 0; i < n; i++ {
			rowCopy := make([]termCell, t.cols)
			copy(rowCopy, t.grid[i])
			t.scrollback = append(t.scrollback, rowCopy)
		}
		if len(t.scrollback) > maxScrollback {
			t.scrollback = t.scrollback[len(t.scrollback)-maxScrollback:]
		}
	}
	for y := top; y <= bot-n; y++ {
		t.grid[y] = t.grid[y+n]
	}
	for y := bot - n + 1; y <= bot; y++ {
		t.grid[y] = blankRow(t.cols)
	}
}

func (t *TermScreen) scrollDownRegion(top, bot, n int) {
	if top < 0 {
		top = 0
	}
	if bot >= t.rows {
		bot = t.rows - 1
	}
	if top > bot || n <= 0 {
		return
	}
	height := bot - top + 1
	if n > height {
		n = height
	}
	for y := bot; y >= top+n; y-- {
		t.grid[y] = t.grid[y-n]
	}
	for y := top; y < top+n; y++ {
		t.grid[y] = blankRow(t.cols)
	}
}

func (t *TermScreen) lineFeed() {
	t.pendingWrap = false
	if t.r == t.scrollBot {
		t.scrollUpRegion(t.scrollTop, t.scrollBot, 1)
		return
	}
	if t.r+1 < t.rows {
		t.r++
	}
}

func (t *TermScreen) reverseIndex() {
	t.pendingWrap = false
	if t.r == t.scrollTop {
		t.scrollDownRegion(t.scrollTop, t.scrollBot, 1)
		return
	}
	if t.r > 0 {
		t.r--
	}
}

func parseCSIParams(raw string) (priv byte, nums []int) {
	if len(raw) > 0 && (raw[0] == '?' || raw[0] == '>' || raw[0] == '=' || raw[0] == '<') {
		priv = raw[0]
		raw = raw[1:]
	}
	if raw == "" {
		return priv, nil
	}
	// Fish 4.x may also emit colon-separated subparams like "38:2::r:g:b" or "4:3"
	raw = strings.ReplaceAll(raw, ":", ";")
	for _, p := range strings.Split(raw, ";") {
		v, _ := strconv.Atoi(p)
		nums = append(nums, v)
	}
	return priv, nums
}

func paramOr(nums []int, idx, def int) int {
	if idx < len(nums) && nums[idx] > 0 {
		return nums[idx]
	}
	return def
}

func (t *TermScreen) execCSI(raw string, final rune) {
	priv, nums := parseCSIParams(raw)
	if priv != 0 {
		if final == 'c' {
			// Primary / Secondary Device Attributes response for Fish / Vim / Neovim
			t.replies.WriteString("\x1b[?1;2c")
			return
		}
		if priv == '?' && (final == 'h' || final == 'l') {
			set := final == 'h'
			for _, mode := range nums {
				switch mode {
				case 25:
					t.cursorHidden = !set
				case 47, 1047:
					if set {
						t.enterAltScreen(false)
					} else {
						t.exitAltScreen(false)
					}
				case 1049:
					if set {
						t.enterAltScreen(true)
					} else {
						t.exitAltScreen(true)
					}
				}
			}
		}
		return
	}
	switch final {
	case 'c':
		t.replies.WriteString("\x1b[?1;2c")
	case 'n':
		// Cursor Position Report (CPR) requested by Fish/Vim on startup (\x1b[6n)
		if len(nums) > 0 && nums[0] == 6 {
			fmt.Fprintf(&t.replies, "\x1b[%d;%dR", t.r+1, min(t.c, t.cols-1)+1)
		} else if len(nums) > 0 && nums[0] == 5 {
			t.replies.WriteString("\x1b[0n")
		}
	case 's':
		t.savedR, t.savedC = t.r, t.c
	case 'u':
		t.r, t.c = clamp(t.savedR, 0, t.rows-1), clamp(t.savedC, 0, t.cols-1)
		t.pendingWrap = false
	case 'A':
		t.pendingWrap = false
		t.r = max(t.scrollTop, t.r-paramOr(nums, 0, 1))
	case 'B':
		t.pendingWrap = false
		t.r = min(t.scrollBot, t.r+paramOr(nums, 0, 1))
	case 'C':
		t.pendingWrap = false
		t.c = min(t.cols-1, t.c+paramOr(nums, 0, 1))
	case 'D':
		t.pendingWrap = false
		t.c = max(0, t.c-paramOr(nums, 0, 1))
	case 'E':
		t.pendingWrap = false
		t.r = min(t.rows-1, t.r+paramOr(nums, 0, 1))
		t.c = 0
	case 'F':
		t.pendingWrap = false
		t.r = max(0, t.r-paramOr(nums, 0, 1))
		t.c = 0
	case 'G', '`':
		t.pendingWrap = false
		t.c = clamp(paramOr(nums, 0, 1)-1, 0, t.cols-1)
	case 'd':
		t.pendingWrap = false
		t.r = clamp(paramOr(nums, 0, 1)-1, 0, t.rows-1)
	case 'H', 'f':
		t.pendingWrap = false
		t.r = clamp(paramOr(nums, 0, 1)-1, 0, t.rows-1)
		t.c = clamp(paramOr(nums, 1, 1)-1, 0, t.cols-1)
	case 'r': // DECSTBM — Set Top and Bottom Scroll Margins (used heavily by vim/nvim)
		top := paramOr(nums, 0, 1) - 1
		bot := paramOr(nums, 1, t.rows) - 1
		top = clamp(top, 0, t.rows-1)
		bot = clamp(bot, 0, t.rows-1)
		if top < bot {
			t.scrollTop = top
			t.scrollBot = bot
		} else {
			t.scrollTop = 0
			t.scrollBot = t.rows - 1
		}
		t.r, t.c = 0, 0
		t.pendingWrap = false
	case 'L': // Insert Lines (IL)
		if t.r >= t.scrollTop && t.r <= t.scrollBot {
			t.scrollDownRegion(t.r, t.scrollBot, paramOr(nums, 0, 1))
			t.c = 0
			t.pendingWrap = false
		}
	case 'M': // Delete Lines (DL)
		if t.r >= t.scrollTop && t.r <= t.scrollBot {
			t.scrollUpRegion(t.r, t.scrollBot, paramOr(nums, 0, 1))
			t.c = 0
			t.pendingWrap = false
		}
	case 'S': // Scroll Up (SU)
		t.scrollUpRegion(t.scrollTop, t.scrollBot, paramOr(nums, 0, 1))
	case 'T': // Scroll Down (SD)
		t.scrollDownRegion(t.scrollTop, t.scrollBot, paramOr(nums, 0, 1))
	case 'b': // Repeat preceding graphic character (REP — used by nvim)
		if t.lastRune != 0 {
			n := min(paramOr(nums, 0, 1), t.cols*t.rows)
			for i := 0; i < n; i++ {
				t.putRune(t.lastRune)
			}
		}
	case 'J':
		t.pendingWrap = false
		mode := 0
		if len(nums) > 0 {
			mode = nums[0]
		}
		switch mode {
		case 0:
			for x := t.c; x < t.cols; x++ {
				t.grid[t.r][x] = termCell{ch: ' '}
			}
			for y := t.r + 1; y < t.rows; y++ {
				t.grid[y] = blankRow(t.cols)
			}
		case 1:
			for y := 0; y < t.r; y++ {
				t.grid[y] = blankRow(t.cols)
			}
			for x := 0; x <= min(t.c, t.cols-1); x++ {
				t.grid[t.r][x] = termCell{ch: ' '}
			}
		case 2, 3:
			if mode == 3 {
				t.scrollback = nil
			}
			t.clearGrid()
		}
	case 'K':
		mode := 0
		if len(nums) > 0 {
			mode = nums[0]
		}
		switch mode {
		case 0:
			for x := min(t.c, t.cols); x < t.cols; x++ {
				t.grid[t.r][x] = termCell{ch: ' '}
			}
		case 1:
			for x := 0; x <= min(t.c, t.cols-1); x++ {
				t.grid[t.r][x] = termCell{ch: ' '}
			}
		case 2:
			t.grid[t.r] = blankRow(t.cols)
		}
	case 'P':
		n := paramOr(nums, 0, 1)
		curCol := min(t.c, t.cols-1)
		row := t.grid[t.r]
		for x := curCol; x < t.cols; x++ {
			if x+n < t.cols {
				row[x] = row[x+n]
			} else {
				row[x] = termCell{ch: ' '}
			}
		}
	case '@':
		n := paramOr(nums, 0, 1)
		curCol := min(t.c, t.cols-1)
		row := t.grid[t.r]
		for x := t.cols - 1; x >= curCol; x-- {
			if x-curCol >= n {
				row[x] = row[x-n]
			} else {
				row[x] = termCell{ch: ' '}
			}
		}
	case 'X':
		n := paramOr(nums, 0, 1)
		for x := t.c; x < min(t.cols, t.c+n); x++ {
			t.grid[t.r][x] = termCell{ch: ' '}
		}
	case 'm':
		t.applySGR(nums)
	}
}

func classifyRGBFG(r, g, b int) uint8 {
	if r == g && g == b {
		if r >= 60 && r <= 170 {
			return termFGDim
		}
		if r > 200 {
			return termFGWhite
		}
		return termFGDefault
	}
	switch {
	case b >= r+30 && b >= g+20:
		return termFGBlue
	case g >= r+30 && g >= b+20:
		return termFGGreen
	case r >= g+30 && r >= b+30:
		return termFGRed
	case g >= r+20 && b >= r+20:
		return termFGCyan
	case r >= g+20 && b >= g+20:
		return termFGMagenta
	case r >= b+30 && g >= b+30:
		return termFGYellow
	default:
		return termFGBlue
	}
}

func classify256FG(pal int) uint8 {
	switch pal {
	case 0:
		return termFGDefault
	case 1, 9:
		return termFGRed
	case 2, 10:
		return termFGGreen
	case 3, 11:
		return termFGYellow
	case 4, 12:
		return termFGBlue
	case 5, 13:
		return termFGMagenta
	case 6, 14:
		return termFGCyan
	case 7, 15:
		return termFGWhite
	case 8:
		return termFGDim
	}
	if pal >= 232 {
		if pal <= 248 {
			return termFGDim
		}
		return termFGWhite
	}
	if pal >= 16 && pal <= 231 {
		idx := pal - 16
		r := (idx / 36) * 51
		g := ((idx / 6) % 6) * 51
		b := (idx % 6) * 51
		return classifyRGBFG(r, g, b)
	}
	return termFGDefault
}

func (t *TermScreen) applySGR(nums []int) {
	if len(nums) == 0 {
		t.curInv, t.curFG = false, termFGDefault
		return
	}
	for i := 0; i < len(nums); i++ {
		code := nums[i]
		switch {
		case code == 0:
			t.curInv, t.curFG = false, termFGDefault
		case code == 1:
			if t.curFG == termFGDim {
				t.curFG = termFGDefault
			}
		case code == 2 || code == 90:
			// Dim / bright-black used by Fish for ghost autosuggestions
			t.curFG = termFGDim
		case code == 22:
			if t.curFG == termFGDim {
				t.curFG = termFGDefault
			}
		case code == 7:
			t.curInv = true
		case code == 27:
			t.curInv = false
		case code == 39 || code == 30:
			t.curFG = termFGDefault
		case code == 31 || code == 91:
			t.curFG = termFGRed
		case code == 32 || code == 92:
			t.curFG = termFGGreen
		case code == 33 || code == 93:
			t.curFG = termFGYellow
		case code == 34 || code == 94:
			t.curFG = termFGBlue
		case code == 35 || code == 95:
			t.curFG = termFGMagenta
		case code == 36 || code == 96:
			t.curFG = termFGCyan
		case code == 37 || code == 97:
			t.curFG = termFGWhite
		case code == 38 || code == 48:
			// Extended 256-color (38;5;n) or TrueColor (38;2;r;g;b)
			if i+1 < len(nums) {
				switch nums[i+1] {
				case 5:
					if i+2 < len(nums) && code == 38 {
						t.curFG = classify256FG(nums[i+2])
					}
					i += 2
				case 2:
					if i+4 < len(nums) && code == 38 {
						t.curFG = classifyRGBFG(nums[i+2], nums[i+3], nums[i+4])
					}
					i += 4
				}
			}
		}
	}
}

func (t *TermScreen) execOSC(raw string) {
	if strings.HasPrefix(raw, "7;file://") {
		rest := strings.TrimPrefix(raw, "7;file://")
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			if decoded, err := url.PathUnescape(rest[slash:]); err == nil && filepath.IsAbs(decoded) {
				t.oscCwd = decoded
			}
		}
		return
	}
	if strings.HasPrefix(raw, "777;wb;") {
		parts := strings.Split(strings.TrimPrefix(raw, "777;wb;"), ";")
		if len(parts) >= 1 && parts[0] != "" {
			t.oscShell = parts[0]
		}
		if len(parts) >= 2 {
			fields := strings.Fields(parts[1])
			if len(fields) > 0 {
				t.oscCmd = filepath.Base(fields[0])
			} else {
				t.oscCmd = ""
			}
		}
		if len(parts) >= 3 {
			if p, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil && p > 0 {
				t.oscPID = p
			}
		}
	}
}

func (t *TermScreen) RenderHTML(alive bool) string {
	var b strings.Builder
	curCol := min(t.c, t.cols-1)
	showCursor := alive && !t.cursorHidden

	if t.altScreen {
		for y := 0; y < t.rows; y++ {
			cursorAt := -1
			if showCursor && y == t.r {
				cursorAt = curCol
			}
			writeTermRow(&b, t.grid[y], cursorAt)
			if y < t.rows-1 {
				b.WriteByte('\n')
			}
		}
		return b.String()
	}

	lastActive := t.r
	for y := t.rows - 1; y > t.r; y-- {
		if !isRowBlank(t.grid[y]) {
			lastActive = y
			break
		}
	}

	for _, row := range t.scrollback {
		writeTermRow(&b, row, -1)
		b.WriteByte('\n')
	}
	for y := 0; y <= lastActive; y++ {
		cursorAt := -1
		if showCursor && y == t.r {
			cursorAt = curCol
		}
		writeTermRow(&b, t.grid[y], cursorAt)
		if y < lastActive {
			b.WriteByte('\n')
		}
	}
	if !alive {
		b.WriteString("\n<span class=\"wb-sh-cmd\">[Fish shell process exited - click Restart to launch a new fish session]</span>")
	}
	return b.String()
}

func isRowBlank(row []termCell) bool {
	for _, c := range row {
		if (c.ch != 0 && c.ch != ' ') || c.inv {
			return false
		}
	}
	return true
}

func writeTermRow(b *strings.Builder, row []termCell, cursorCol int) {
	end := len(row)
	for end > 0 && end-1 != cursorCol && (row[end-1].ch == 0 || row[end-1].ch == ' ') && !row[end-1].inv {
		end--
	}
	if cursorCol >= end && cursorCol < len(row) {
		end = cursorCol + 1
	}

	inSpan := ""
	closeSpan := func() {
		if inSpan != "" {
			b.WriteString("</span>")
			inSpan = ""
		}
	}

	for x := 0; x < end; x++ {
		cell := row[x]
		ch := cell.ch
		if ch == 0 {
			ch = ' '
		}
		cls := ""
		if x == cursorCol {
			cls = "wb-term-cursor"
		} else if cell.inv {
			cls = "wb-term-inv"
		} else {
			switch cell.fg {
			case termFGDim:
				cls = "wb-term-dim"
			case termFGRed:
				cls = "wb-term-red"
			case termFGGreen:
				cls = "wb-term-green"
			case termFGYellow:
				cls = "wb-term-yellow"
			case termFGBlue:
				cls = "wb-term-blue"
			case termFGMagenta:
				cls = "wb-term-magenta"
			case termFGCyan:
				cls = "wb-term-cyan"
			case termFGWhite:
				cls = "wb-term-white"
			}
		}
		if cls != inSpan {
			closeSpan()
			if cls != "" {
				b.WriteString(`<span class="` + cls + `">`)
				inSpan = cls
			}
		}
		switch ch {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(ch)
		}
	}
	closeSpan()
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

/* ---------- Persistent Interactive Fish PTY Session Manager ---------- */

type ShellSession struct {
	ID         string
	OwnerToken string
	OwnerUID   string
	OwnerUser  string
	OwnerHome  string
	mu         sync.Mutex
	cmd        *exec.Cmd
	master     *os.File
	ttyName    string
	screen     *TermScreen
	shellName  string
	fgComm     string
	fgPID      int
	cwd        string
	alive      bool
	subs       map[chan struct{}]struct{}
	fsFile     string
	stopMonCh  chan struct{}
}

type shellFrame struct {
	HTML   string `json:"html"`
	Title  string `json:"title"`
	Subbar string `json:"subbar"`
	Cwd    string `json:"cwd"`
	Alive  bool   `json:"alive"`
	Alt    bool   `json:"alt"`
}

var (
	ptySessionsMu sync.Mutex
	ptySessions   = map[string]*ShellSession{}
)

func ptySessionKey(ownerToken, winID string) string {
	return ownerToken + ":" + winID
}

func getOrStartShellSession(auth *AuthSession, id, initialDir, fsFile string) (*ShellSession, error) {
	if auth == nil || auth.Token == "" {
		return nil, fmt.Errorf("unauthenticated shell request")
	}
	if auth.UID != strconv.Itoa(os.Geteuid()) {
		return nil, fmt.Errorf("session UID mismatch")
	}

	if len(id) > 128 {
		return nil, fmt.Errorf("terminal id too long")
	}
	select {
	case <-auth.Done():
		return nil, fmt.Errorf("session expired")
	default:
	}

	key := ptySessionKey(auth.Token, id)
	ptySessionsMu.Lock()
	defer ptySessionsMu.Unlock()

	if s, ok := ptySessions[key]; ok {
		if s.OwnerToken != auth.Token || s.OwnerUID != auth.UID {
			return nil, fmt.Errorf("forbidden terminal ownership mismatch")
		}
		return s, nil
	}
	owned := 0
	for _, session := range ptySessions {
		if session.OwnerToken == auth.Token {
			owned++
		}
	}
	if owned >= 8 || len(ptySessions) >= 64 {
		return nil, fmt.Errorf("terminal limit reached; close an existing terminal")
	}

	if initialDir == "" || !fileExists(initialDir) {
		if auth.HomeDir != "" && fileExists(auth.HomeDir) {
			initialDir = auth.HomeDir
		} else {
			initialDir = getShellCwd(key)
		}
	}
	s := &ShellSession{
		ID:         id,
		OwnerToken: auth.Token,
		OwnerUID:   auth.UID,
		OwnerUser:  auth.Username,
		OwnerHome:  auth.HomeDir,
		cwd:        initialDir,
		subs:       make(map[chan struct{}]struct{}),
		fsFile:     fsFile,
	}
	if err := s.spawn(); err != nil {
		return nil, err
	}
	select {
	case <-auth.Done():
		s.kill()
		return nil, fmt.Errorf("session expired")
	default:
	}
	ptySessions[key] = s
	return s, nil
}

func closeShellSession(ownerToken, id string) {
	if ownerToken == "" {
		return
	}
	key := ptySessionKey(ownerToken, id)
	ptySessionsMu.Lock()
	s := ptySessions[key]
	if s != nil && s.OwnerToken == ownerToken {
		delete(ptySessions, key)
	} else {
		s = nil
	}
	ptySessionsMu.Unlock()
	if s != nil {
		s.kill()
	}
}

func closeShellSessionsForOwner(ownerToken string) {
	if ownerToken == "" {
		return
	}
	var owned []*ShellSession
	ptySessionsMu.Lock()
	for k, s := range ptySessions {
		if s.OwnerToken == ownerToken {
			owned = append(owned, s)
			delete(ptySessions, k)
		}
	}
	ptySessionsMu.Unlock()
	for _, s := range owned {
		s.kill()
	}
}

// buildIsolatedFishEnv builds a clean, minimal environment for the child fish shell
// without inheriting arbitrary secrets from the Webbench server's os.Environ() (Finding 1).
func buildIsolatedFishEnv(fe *FishEnv, userName, homeDir string) []string {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if userName == "" {
		userName = "user"
	}

	var pathParts []string
	if strings.HasPrefix(fe.BinaryPath, fe.BinDir) {
		pathParts = append(pathParts, fe.BinDir)
	}
	pathParts = append(pathParts,
		"/run/wrappers/bin",
		"/etc/profiles/per-user/"+userName+"/bin",
		filepath.Join(homeDir, ".nix-profile", "bin"),
		"/run/current-system/sw/bin",
		"/nix/var/nix/profiles/default/bin",
		"/opt/homebrew/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	)

	lang := "en_US.UTF-8"
	if l := os.Getenv("LANG"); l != "" && len(l) < 64 && !strings.ContainsAny(l, "\r\n=") {
		lang = l
	}

	return []string{
		"HOME=" + homeDir,
		"USER=" + userName,
		"LOGNAME=" + userName,
		"TERM=xterm-256color",
		"CLICOLOR=1",
		"LSCOLORS=ExGxFxdaCxDaDahbadacec",
		"LS_COLORS=di=1;34:ln=36:so=35:pi=33:ex=1;32:bd=33;01:cd=33;01:*.tar=31:*.tgz=31:*.zip=31:*.gz=31",
		"LANG=" + lang,
		"SHELL=" + fe.BinaryPath,
		"PATH=" + strings.Join(pathParts, string(os.PathListSeparator)),
		"XDG_CONFIG_HOME=" + fe.ConfigHome,
		"XDG_DATA_HOME=" + fe.DataHome,
		"XDG_CACHE_HOME=" + fe.CacheHome,
	}
}

func (s *ShellSession) spawn() error {
	fe, err := ensureLocalFish(projectRoot)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	master, slave, ttyName, err := openPTY(termDefaultRows, termDefaultCols)
	if err != nil {
		return err
	}

	cmd := exec.Command(fe.BinaryPath, "-i")
	cmd.Dir = s.cwd
	cmd.Env = buildIsolatedFishEnv(fe, s.OwnerUser, s.OwnerHome)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return err
	}
	_ = slave.Close()

	s.cmd = cmd
	s.master = master
	s.ttyName = ttyName
	s.screen = newTermScreen(termDefaultRows, termDefaultCols)
	s.shellName = "fish"
	s.fgComm = "fish"
	s.fgPID = cmd.Process.Pid
	s.alive = true
	s.stopMonCh = make(chan struct{})

	go s.readLoop(master, cmd, s.stopMonCh)
	go s.monitorProcessLoop(master, ttyName, cmd.Process.Pid, s.stopMonCh)
	return nil
}

func (s *ShellSession) kill() {
	s.mu.Lock()
	master := s.master
	cmd := s.cmd
	stopCh := s.stopMonCh
	s.master = nil
	s.alive = false
	s.mu.Unlock()

	if stopCh != nil {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	if master != nil {
		_ = master.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
		_ = cmd.Process.Kill()
	}
}

func (s *ShellSession) Restart() error {
	s.kill()
	return s.spawn()
}

func (s *ShellSession) WriteInput(data []byte) error {
	s.mu.Lock()
	m := s.master
	alive := s.alive
	s.mu.Unlock()
	if !alive || m == nil {
		return fmt.Errorf("fish shell is not running")
	}
	_, err := m.Write(data)
	go func() {
		time.Sleep(60 * time.Millisecond)
		s.refreshForegroundProcess()
	}()
	return err
}

func (s *ShellSession) readLoop(master *os.File, cmd *exec.Cmd, stopCh chan struct{}) {
	buf := make([]byte, 4096)
	for {
		n, err := master.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.screen.Feed(buf[:n])
			replies := s.screen.DrainReplies()
			if s.screen.oscCwd != "" && s.screen.oscCwd != s.cwd {
				s.cwd = s.screen.oscCwd
				setShellCwd(ptySessionKey(s.OwnerToken, s.ID), s.cwd)
				watchDir(s.cwd)
			}
			if s.screen.oscPID > 0 {
				s.fgPID = s.screen.oscPID
			}
			if s.screen.oscShell != "" {
				s.shellName = s.screen.oscShell
				if s.screen.oscCmd != "" {
					s.fgComm = s.screen.oscCmd
				} else {
					s.fgComm = s.screen.oscShell
				}
			}
			s.notifyLocked()
			s.mu.Unlock()

			// Respond immediately to terminal queries like CSI 6n / DA so Fish never blocks
			if len(replies) > 0 {
				_, _ = master.Write(replies)
			}
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Wait()
	s.mu.Lock()
	if s.cmd == cmd {
		s.alive = false
		s.fgComm = "fish (exited)"
		s.notifyLocked()
	}
	s.mu.Unlock()
	select {
	case <-stopCh:
	default:
		close(stopCh)
	}
}

func (s *ShellSession) monitorProcessLoop(master *os.File, ttyName string, rootPID int, stopCh chan struct{}) {
	ticker := time.NewTicker(450 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			s.refreshForegroundWith(master, ttyName, rootPID)
		}
	}
}

func (s *ShellSession) refreshForegroundProcess() {
	s.mu.Lock()
	m, tty, alive := s.master, s.ttyName, s.alive
	pid := 0
	if s.cmd != nil && s.cmd.Process != nil {
		pid = s.cmd.Process.Pid
	}
	s.mu.Unlock()
	if alive && m != nil {
		s.refreshForegroundWith(m, tty, pid)
	}
}

func (s *ShellSession) refreshForegroundWith(master *os.File, ttyName string, rootPID int) {
	fg := ptyForegroundPgid(master, ttyName, rootPID)
	if fg <= 0 {
		fg = rootPID
	}
	comm, cwd := inspectProcessState(fg)

	s.mu.Lock()
	changed := false
	if fg > 0 && fg != s.fgPID {
		s.fgPID = fg
		changed = true
	}
	if comm != "" && comm != s.fgComm && (s.screen.oscCmd == "" || comm != s.shellName) {
		s.fgComm = comm
		changed = true
	}
	if cwd != "" && cwd != s.cwd {
		s.cwd = cwd
		setShellCwd(ptySessionKey(s.OwnerToken, s.ID), cwd)
		watchDir(cwd)
		changed = true
	}
	if changed {
		s.notifyLocked()
	}
	s.mu.Unlock()
}

func (s *ShellSession) snapshot() shellFrame {
	s.mu.Lock()
	defer s.mu.Unlock()

	procLabel := s.fgComm
	if procLabel == "" {
		procLabel = "fish"
	}
	if s.alive && s.fgComm != "" && s.fgComm != s.shellName {
		procLabel = fmt.Sprintf("%s -> %s", s.shellName, s.fgComm)
	}
	ttyShort := filepath.Base(s.ttyName)
	title := fmt.Sprintf("Webbench Shell: %s", procLabel)
	subbar := fmt.Sprintf("[%s | pid %d | %s]  %s", procLabel, s.fgPID, ttyShort, shortenHome(s.cwd))

	return shellFrame{
		HTML:   s.screen.RenderHTML(s.alive),
		Title:  title,
		Subbar: subbar,
		Cwd:    s.cwd,
		Alive:  s.alive,
		Alt:    s.screen.altScreen,
	}
}

func (s *ShellSession) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *ShellSession) unsubscribe(ch chan struct{}) {
	s.mu.Lock()
	delete(s.subs, ch)
	s.mu.Unlock()
}

func (s *ShellSession) notifyLocked() {
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func shortenHome(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(os.PathSeparator)) {
			return "~/" + filepath.ToSlash(strings.TrimPrefix(p, home+string(os.PathSeparator)))
		}
	}
	return p
}

/* ---------- HTTP Endpoints for Interactive Fish PTY Shell ---------- */

func mountShellEndpoints(mux *http.ServeMux, fsFile string) {
	mux.HandleFunc("/api/shell/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		dir := r.URL.Query().Get("dir")

		sess, err := getOrStartShellSession(auth, id, dir, fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		sendFrame := func() error {
			if !isSessionValid(auth.Token) {
				return fmt.Errorf("session expired")
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			data, _ := json.Marshal(sess.snapshot())
			_, err := fmt.Fprintf(w, "data: %s\n\n", data)
			if err == nil {
				flusher.Flush()
			}
			return err
		}

		if err := sendFrame(); err != nil {
			return
		}

		ch := sess.subscribe()
		defer sess.unsubscribe(ch)

		expiryTick := time.NewTicker(2 * time.Second)
		defer expiryTick.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-auth.Done():
				// Session was logged out or reaped due to idle/max expiry (Finding 6)
				return
			case <-expiryTick.C:
				if !isSessionValid(auth.Token) {
					return
				}
			case <-ch:
				time.Sleep(22 * time.Millisecond)
				select {
				case <-ch:
				default:
				}
				if err := sendFrame(); err != nil {
					return
				}
			}
		}
	})

	mux.HandleFunc("/api/shell/input", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		data, ok := readRequestBody(w, r, 64*1024)
		if !ok {
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		sess, err := getOrStartShellSession(auth, id, "", fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if len(data) > 0 {
			_ = sess.WriteInput(data)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/api/shell/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := sessionFromRequest(r)
		if auth == nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		op := r.URL.Query().Get("op")
		if op == "close" {
			closeShellSession(auth.Token, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		sess, err := getOrStartShellSession(auth, id, "", fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		switch op {
		case "int":
			_ = sess.WriteInput([]byte{0x03})
		case "eof":
			_ = sess.WriteInput([]byte{0x04})
		case "clear":
			_ = sess.WriteInput([]byte{0x0c})
		case "restart":
			_ = sess.Restart()
		case "resize":
			rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
			cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
			if rows >= 4 && rows <= 200 && cols >= 20 && cols <= 300 {
				sess.mu.Lock()
				sess.screen.Resize(rows, cols)
				setPTYSize(sess.master, uint16(rows), uint16(cols))
				sess.notifyLocked()
				sess.mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("OK"))
	})
}
