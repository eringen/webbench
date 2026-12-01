//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCSPTLCK = 0x40045431
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func openPTY(rows, cols uint16) (master *os.File, slave *os.File, ttyName string, err error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, "", err
	}
	fd := m.Fd()
	var unlock int32 = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = m.Close()
		return nil, nil, "", errno
	}
	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlTIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		_ = m.Close()
		return nil, nil, "", errno
	}
	ttyName = fmt.Sprintf("/dev/pts/%d", ptn)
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

func ptyForegroundPgid(_ *os.File, _ string, rootPID int) int {
	if rootPID <= 0 {
		return 0
	}
	// Field 8 of /proc/<pid>/stat (index 5 after ") ") is tpgid: the foreground
	// process group ID of the controlling terminal.
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", rootPID)); err == nil {
		s := string(b)
		if idx := strings.LastIndex(s, ") "); idx >= 0 {
			fields := strings.Fields(s[idx+2:])
			if len(fields) >= 6 {
				if tpgid, err := strconv.Atoi(fields[5]); err == nil && tpgid > 0 {
					return tpgid
				}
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
	if b, err := os.ReadFile("/proc/" + pidStr + "/comm"); err == nil {
		comm = strings.TrimSpace(string(b))
	} else if link, err := os.Readlink("/proc/" + pidStr + "/exe"); err == nil {
		comm = filepath.Base(link)
	}
	if dir, err := os.Readlink("/proc/" + pidStr + "/cwd"); err == nil {
		cwd = dir
	}
	return comm, cwd
}
