//go:build !windows

package keyboard

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"

	"golang.org/x/sys/unix"
)

// inputEvent is what one read from the terminal returned.
type inputEvent struct {
	err  error
	data []byte
}

var (
	out *os.File
	in  int

	// term specific keys
	keys []string

	// termbox inner state
	origTios unix.Termios

	sigio       = make(chan os.Signal, 1)
	quitEvProd  = make(chan bool)
	quitConsole = make(chan bool)
	inputBuf    = make(chan inputEvent)
)

func initConsole() (err error) {
	out, err = os.OpenFile("/dev/tty", unix.O_WRONLY, 0)
	if err != nil {
		return err
	}

	in, err = unix.Open("/dev/tty", unix.O_RDONLY, 0)
	if err != nil {
		return err
	}

	err = setupTerm()
	if err != nil {
		// The caller may try again with another terminfo entry.
		_ = out.Close()
		_ = unix.Close(in)

		return fmt.Errorf("failed to read terminfo data: %w", err)
	}

	signal.Notify(sigio, unix.SIGIO)

	if _, err = unix.FcntlInt(uintptr(in), unix.F_SETFL, unix.O_ASYNC|unix.O_NONBLOCK); err != nil {
		return err
	}

	_, err = unix.FcntlInt(uintptr(in), unix.F_SETOWN, unix.Getpid())
	if runtime.GOOS != "darwin" && err != nil {
		return err
	}

	if err := unix.IoctlSetTermios(int(out.Fd()), ioctlGetAttr, &origTios); err != nil {
		return err
	}

	tios := origTios
	tios.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK |
		unix.ISTRIP | unix.INLCR | unix.IGNCR |
		unix.ICRNL | unix.IXON
	tios.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON |
		unix.ISIG | unix.IEXTEN
	tios.Cflag &^= unix.CSIZE | unix.PARENB
	tios.Cflag |= unix.CS8
	tios.Cc[unix.VMIN] = 1
	tios.Cc[unix.VTIME] = 0

	if err := unix.IoctlSetTermios(int(out.Fd()), ioctlSetAttr, &tios); err != nil {
		return err
	}

	go func() {
		buf := make([]byte, 128)

		for {
			select {
			case <-quitConsole:
				return
			case <-sigio:
				for {
					bytesRead, err := unix.Read(in, buf)
					if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
						break
					}

					if err != nil {
						bytesRead = 0
					}

					data := make([]byte, bytesRead)
					copy(data, buf)

					select {
					case <-quitConsole:
						return
					case inputBuf <- inputEvent{data: data, err: err}:
						continue
					}
				}
			}
		}
	}()

	go produceEvents(newParser(keys), inputBuf, quitEvProd, inputComm)

	return nil
}

func releaseConsole() {
	quitConsole <- true

	quitEvProd <- true

	_ = unix.IoctlSetTermios(int(out.Fd()), ioctlSetAttr, &origTios)
	_ = out.Close()
	_ = unix.Close(in)
}
