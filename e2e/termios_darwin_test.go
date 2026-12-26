//go:build e2e

package e2e

import "golang.org/x/sys/unix"

// getTermios is the ioctl request that reads the settings of a terminal.
const getTermios = unix.TIOCGETA
