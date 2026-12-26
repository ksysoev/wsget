//go:build !windows && !linux

package keyboard

import (
	"golang.org/x/sys/unix"
)

const (
	ioctlGetAttr = unix.TIOCGETA
	ioctlSetAttr = unix.TIOCSETA
)
