//go:build darwin

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func openPTY(rows, cols uint16) (master *os.File, slave *os.File, ttyName string, err error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, "", err
	}
	fd := m.Fd()
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCPTYGRANT, 0); errno != 0 {
		_ = m.Close()
		return nil, nil, "", errno
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCPTYUNLK, 0); errno != 0 {
		_ = m.Close()
		return nil, nil, "", errno
	}
	var nameBuf [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		_ = m.Close()
		return nil, nil, "", errno
	}
	n := bytes.IndexByte(nameBuf[:], 0)
	if n < 0 {
		n = len(nameBuf)
	}
	ttyName = string(nameBuf[:n])

	s, err := os.OpenFile(ttyName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = m.Close()
		return nil, nil, "", err
	}
	setPTYSize(m, rows, cols)
	return m, s, ttyName, nil
}

func setPTYSize(master *os.File, rows, cols uint16) {
	if master == nil {
		return
	}
	ws := winsize{Row: rows, Col: cols}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
}

func ptyForegroundPgid(_ *os.File, ttyName string, rootPID int) int {
	ttyShort := filepath.Base(ttyName)
	if ttyShort != "" && ttyShort != "." && ttyShort != "/" {
		// Processes in the TTY's foreground process group carry '+' in STAT on Darwin/BSD.
		if out, err := exec.Command("ps", "-o", "pid=,stat=", "-t", ttyShort).Output(); err == nil {
			best := 0
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && strings.Contains(fields[1], "+") {
					if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 {
						if pid != rootPID || best == 0 {
							best = pid
						}
					}
				}
			}
			if best > 0 {
				return best
			}
		}
	}
	return rootPID
}

func inspectProcessState(pid int) (comm string, cwd string) {
	if pid <= 0 {
		return "", ""
	}
	pidStr := strconv.Itoa(pid)
	if out, err := exec.Command("ps", "-o", "comm=", "-p", pidStr).Output(); err == nil {
		raw := strings.TrimSpace(string(out))
		raw = strings.TrimPrefix(raw, "-")
		if raw != "" {
			comm = filepath.Base(raw)
		}
	}
	if out, err := exec.Command("lsof", "-a", "-p", pidStr, "-d", "cwd", "-Fn").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "n/") {
				cwd = strings.TrimPrefix(line, "n")
				break
			}
		}
	}
	return comm, cwd
}
