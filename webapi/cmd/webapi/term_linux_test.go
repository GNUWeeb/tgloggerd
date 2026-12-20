// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"unsafe"
)

// lflag is the local modes of the terminal on fd.
func lflag(t *testing.T, fd uintptr) uint32 {
	t.Helper()
	var tio syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS,
		uintptr(unsafe.Pointer(&tio))); e != 0 {
		t.Fatal(e)
	}
	return tio.Lflag
}

// echoOff turns the echo of a terminal off and back on, and leaves
// anything else alone.
func TestEchoOff(t *testing.T) {
	t.Parallel()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no pseudo-terminals here:", err)
	}
	defer ptmx.Close()
	var n uint32
	unlock := int32(0)
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCSPTLCK,
		uintptr(unsafe.Pointer(&unlock))); e != 0 {
		t.Fatal(e)
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCGPTN,
		uintptr(unsafe.Pointer(&n))); e != 0 {
		t.Fatal(e)
	}
	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("cannot open the pseudo-terminal:", err)
	}
	defer pts.Close()

	before := lflag(t, pts.Fd())
	if before&syscall.ECHO == 0 {
		t.Fatal("a new terminal does not echo")
	}
	restore, ok := echoOff(pts.Fd())
	if !ok {
		t.Fatal("echoOff: not a terminal")
	}
	if got := lflag(t, pts.Fd()); got != before&^syscall.ECHO {
		t.Errorf("echo off: lflag %#x, want %#x", got, before&^syscall.ECHO)
	}
	restore()
	if got := lflag(t, pts.Fd()); got != before {
		t.Errorf("restored: lflag %#x, want %#x", got, before)
	}

	f, err := os.CreateTemp(t.TempDir(), "notty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, ok := echoOff(f.Fd()); ok {
		t.Error("echoOff took a file for a terminal")
	}
}
