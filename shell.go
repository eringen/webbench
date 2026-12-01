package main

import (
	"encoding/json"
	"fmt"
	"io"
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

type termCell struct {
	ch     rune
	inv    bool
	accent bool
}

type TermScreen struct {
	rows       int
	cols       int
	grid       [][]termCell
	scrollback [][]termCell
	r, c       int
	curInv     bool
	curAccent  bool
	utfBuf     []byte
	escState   int // 0=normal, 1=ESC, 2=CSI, 3=OSC, 4=charset, 5=OSC-ESC
	escBuf     strings.Builder
	oscCwd     string
	oscShell   string
	oscCmd     string
	oscPID     int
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
		case '(', ')', '*', '+':
			t.escState = 4
		case 'c':
			t.scrollback = nil
			t.resetGrid()
			t.curInv, t.curAccent = false, false
			t.escState = 0
		case 'M': // Reverse index
			if t.r > 0 {
				t.r--
			}
			t.escState = 0
		default:
			t.escState = 0
		}
		return

	case 2: // Inside CSI: ESC [ ...
		if ch >= 0x40 && ch <= 0x7e {
			t.execCSI(t.escBuf.String(), ch)
			t.escState = 0
		} else if t.escBuf.Len() < 64 {
			t.escBuf.WriteRune(ch)
		} else {
			t.escState = 0
		}
		return

	case 3: // Inside OSC: ESC ] ... (terminated by BEL \x07 or ST ESC \)
		if ch == '\x07' {
			t.execOSC(t.escBuf.String())
			t.escState = 0
		} else if ch == '\x1b' {
			t.escState = 5
		} else if t.escBuf.Len() < 512 {
			t.escBuf.WriteRune(ch)
		}
		return

	case 4: // Charset designator single byte
		t.escState = 0
		return

	case 5: // Saw ESC inside OSC
		t.execOSC(t.escBuf.String())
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
	case '\n', '\v':
		t.lineFeed()
	case '\f':
		t.resetGrid()
	case '\b':
		if t.c > 0 {
			t.c--
		}
	case '\t':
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
		if t.c >= t.cols {
			t.c = 0
			t.lineFeed()
		}
		t.grid[t.r][t.c] = termCell{ch: ch, inv: t.curInv, accent: t.curAccent}
		t.c++
	}
}

func (t *TermScreen) lineFeed() {
	if t.r+1 < t.rows {
		t.r++
		return
	}
	top := make([]termCell, t.cols)
	copy(top, t.grid[0])
	t.scrollback = append(t.scrollback, top)
	if len(t.scrollback) > maxScrollback {
		t.scrollback = t.scrollback[len(t.scrollback)-maxScrollback:]
	}
	copy(t.grid[0:], t.grid[1:])
	t.grid[t.rows-1] = blankRow(t.cols)
}

func parseCSIParams(raw string) (priv byte, nums []int) {
	if len(raw) > 0 && (raw[0] == '?' || raw[0] == '>' || raw[0] == '=') {
		priv = raw[0]
		raw = raw[1:]
	}
	if raw == "" {
		return priv, nil
	}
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
		return
	}
	switch final {
	case 'A':
		t.r = max(0, t.r-paramOr(nums, 0, 1))
	case 'B':
		t.r = min(t.rows-1, t.r+paramOr(nums, 0, 1))
	case 'C':
		t.c = min(t.cols-1, t.c+paramOr(nums, 0, 1))
	case 'D':
		t.c = max(0, t.c-paramOr(nums, 0, 1))
	case 'G', '`':
		t.c = clamp(paramOr(nums, 0, 1)-1, 0, t.cols-1)
	case 'd':
		t.r = clamp(paramOr(nums, 0, 1)-1, 0, t.rows-1)
	case 'H', 'f':
		t.r = clamp(paramOr(nums, 0, 1)-1, 0, t.rows-1)
		t.c = clamp(paramOr(nums, 1, 1)-1, 0, t.cols-1)
	case 'J':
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
			t.resetGrid()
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
	case 'P': // Delete N chars left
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
	case '@': // Insert N blank chars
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
	case 'X': // Erase N chars
		n := paramOr(nums, 0, 1)
		for x := t.c; x < min(t.cols, t.c+n); x++ {
			t.grid[t.r][x] = termCell{ch: ' '}
		}
	case 'm':
		if len(nums) == 0 {
			t.curInv, t.curAccent = false, false
			return
		}
		for _, code := range nums {
			switch {
			case code == 0:
				t.curInv, t.curAccent = false, false
			case code == 1:
				t.curAccent = true
			case code == 22 || code == 39:
				t.curAccent = false
			case code == 7:
				t.curInv = true
			case code == 27:
				t.curInv = false
			case (code >= 31 && code <= 36) || (code >= 91 && code <= 96):
				t.curAccent = true
			}
		}
	}
}

func (t *TermScreen) execOSC(raw string) {
	// 1. OSC 7 current working directory notifications ("7;file://host/path")
	if strings.HasPrefix(raw, "7;file://") {
		rest := strings.TrimPrefix(raw, "7;file://")
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			if decoded, err := url.PathUnescape(rest[slash:]); err == nil && filepath.IsAbs(decoded) {
				t.oscCwd = decoded
			}
		}
		return
	}
	// 2. OSC 777 Webbench shell integration ("777;wb;<shell>;<active_cmd>;<pid>")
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
	lastActive := t.r
	for y := t.rows - 1; y > t.r; y-- {
		if !isRowBlank(t.grid[y]) {
			lastActive = y
			break
		}
	}

	var b strings.Builder
	for _, row := range t.scrollback {
		writeTermRow(&b, row, -1)
		b.WriteByte('\n')
	}
	curCol := min(t.c, t.cols-1)
	for y := 0; y <= lastActive; y++ {
		cursorAt := -1
		if alive && y == t.r {
			cursorAt = curCol
		}
		writeTermRow(&b, t.grid[y], cursorAt)
		if y < lastActive {
			b.WriteByte('\n')
		}
	}
	if !alive {
		b.WriteString("\n<span class=\"wb-sh-cmd\">[Shell process exited - click Restart to launch a new shell]</span>")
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
		} else if cell.accent {
			cls = "wb-sh-cmd"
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

/* ---------- Persistent Interactive PTY Shell Session Manager ---------- */

type ShellSession struct {
	ID         string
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
	rcDir      string
}

type shellFrame struct {
	HTML   string `json:"html"`
	Title  string `json:"title"`
	Subbar string `json:"subbar"`
	Cwd    string `json:"cwd"`
	Alive  bool   `json:"alive"`
}

var (
	ptySessionsMu sync.Mutex
	ptySessions   = map[string]*ShellSession{}
)

func getOrStartShellSession(id, initialDir, fsFile string) (*ShellSession, error) {
	ptySessionsMu.Lock()
	defer ptySessionsMu.Unlock()

	if s, ok := ptySessions[id]; ok {
		return s, nil
	}
	if initialDir == "" || !fileExists(initialDir) {
		initialDir = getShellCwd(id)
	}
	s := &ShellSession{
		ID:   id,
		cwd:  initialDir,
		subs: make(map[chan struct{}]struct{}),
		fsFile: fsFile,
	}
	if err := s.spawn(); err != nil {
		return nil, err
	}
	ptySessions[id] = s
	return s, nil
}

func closeShellSession(id string) {
	ptySessionsMu.Lock()
	s := ptySessions[id]
	delete(ptySessions, id)
	ptySessionsMu.Unlock()
	if s != nil {
		s.kill()
	}
}

func (s *ShellSession) spawn() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	master, slave, ttyName, err := openPTY(termDefaultRows, termDefaultCols)
	if err != nil {
		return err
	}

	shPath := userShellBinary()
	shBase := filepath.Base(shPath)

	args, extraEnv, rcDir := prepareInteractiveShellLaunch(shBase)
	cmd := exec.Command(shPath, args...)
	cmd.Dir = s.cwd
	env := make([]string, 0, len(os.Environ())+len(extraEnv)+4)
	hasLang := false
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TERM=") || strings.HasPrefix(kv, "PROMPT_EOL_MARK=") ||
			(rcDir != "" && strings.HasPrefix(kv, "ZDOTDIR=")) {
			continue
		}
		if strings.HasPrefix(kv, "LANG=") {
			hasLang = true
		}
		env = append(env, kv)
	}
	env = append(env, "TERM=xterm", "SHELL="+shPath, "PROMPT_EOL_MARK=")
	if !hasLang {
		env = append(env, "LANG=en_US.UTF-8")
	}
	env = append(env, extraEnv...)
	cmd.Env = env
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
	s.shellName = shBase
	s.fgComm = shBase
	s.fgPID = cmd.Process.Pid
	s.alive = true
	s.rcDir = rcDir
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
	rcDir := s.rcDir
	s.master = nil
	s.rcDir = ""
	s.alive = false
	s.mu.Unlock()

	if rcDir != "" {
		_ = os.RemoveAll(rcDir)
	}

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
		return fmt.Errorf("shell is not running")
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
			if s.screen.oscCwd != "" && s.screen.oscCwd != s.cwd {
				s.cwd = s.screen.oscCwd
				setShellCwd(s.ID, s.cwd)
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
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Wait()
	s.mu.Lock()
	if s.cmd == cmd {
		s.alive = false
		s.fgComm = s.shellName + " (exited)"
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
		setShellCwd(s.ID, cwd)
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
		procLabel = s.shellName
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

// prepareInteractiveShellLaunch injects lightweight OSC 7 (cwd) & OSC 777 (active shell/command)
// hooks into zsh or bash while sourcing the user's real dotfiles untouched.
func prepareInteractiveShellLaunch(shBase string) (args []string, extraEnv []string, tmpDir string) {
	home, _ := os.UserHomeDir()
	switch shBase {
	case "zsh":
		dir, err := os.MkdirTemp("", "wb-zsh-*")
		if err != nil {
			return []string{"-i"}, nil, ""
		}
		origZdot := os.Getenv("ZDOTDIR")
		if origZdot == "" {
			origZdot = home
		}
		zshenv := fmt.Sprintf(`[ -f %q/.zshenv ] && source %q/.zshenv`+"\n", origZdot, origZdot)
		zshrc := fmt.Sprintf(`export ZDOTDIR=%q
[ -f %q/.zshrc ] && source %q/.zshrc
autoload -Uz add-zsh-hook 2>/dev/null || true
__wb_precmd() { printf '\033]7;file://localhost%%s\007\033]777;wb;zsh;;%%d\007' "$PWD" "$$"; }
__wb_preexec() { printf '\033]777;wb;zsh;%%s;%%d\007' "$1" "$$"; }
if typeset -f add-zsh-hook >/dev/null 2>&1; then
  add-zsh-hook precmd __wb_precmd
  add-zsh-hook preexec __wb_preexec
fi
`, origZdot, origZdot, origZdot)
		_ = os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshenv), 0600)
		_ = os.WriteFile(filepath.Join(dir, ".zshrc"), []byte(zshrc), 0600)
		return []string{"-i"}, []string{"ZDOTDIR=" + dir}, dir

	case "bash":
		dir, err := os.MkdirTemp("", "wb-bash-*")
		if err != nil {
			return []string{"-i"}, nil, ""
		}
		rcPath := filepath.Join(dir, "bashrc")
		bashrc := fmt.Sprintf(`[ -f %q/.bashrc ] && source %q/.bashrc
PS0='\e]777;wb;bash;running;'$$'\a'
PROMPT_COMMAND='printf "\033]7;file://localhost%%s\007\033]777;wb;bash;;%%d\007" "$PWD" "$$"'${PROMPT_COMMAND:+;$PROMPT_COMMAND}
`, home, home)
		_ = os.WriteFile(rcPath, []byte(bashrc), 0600)
		return []string{"--rcfile", rcPath, "-i"}, nil, dir
	}
	return []string{"-i"}, nil, ""
}

/* ---------- HTTP Endpoints for Interactive PTY Shell ---------- */

func mountShellEndpoints(mux *http.ServeMux, fsFile string) {
	// Live SSE stream pushing coalesced terminal screen & active foreground shell updates
	mux.HandleFunc("/api/shell/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		dir := r.URL.Query().Get("dir")

		sess, err := getOrStartShellSession(id, dir, fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		sendFrame := func() error {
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

		for {
			select {
			case <-r.Context().Done():
				return
			case <-ch:
				// Coalesce bursts at ~40fps so fast output streams smoothly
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

	// Raw keystroke / paste input written directly to the running PTY master
	mux.HandleFunc("/api/shell/input", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := orDefault(r.URL.Query().Get("id"), "default")
		sess, err := getOrStartShellSession(id, "", fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if len(data) > 0 {
			_ = sess.WriteInput(data)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Control actions: Ctrl+C (SIGINT), Ctrl+D (EOF), Clear, Restart, Close
	mux.HandleFunc("/api/shell/action", func(w http.ResponseWriter, r *http.Request) {
		id := orDefault(r.URL.Query().Get("id"), "default")
		op := r.URL.Query().Get("op")
		if op == "close" {
			closeShellSession(id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		sess, err := getOrStartShellSession(id, "", fsFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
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
			if rows >= 10 && cols >= 40 {
				sess.mu.Lock()
				setPTYSize(sess.master, uint16(rows), uint16(cols))
				sess.mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("OK"))
	})
}
