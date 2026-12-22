package controlplane

import (
	"net"

	"krystof.liskovec/jara/internal/tui"
)

// What the launcher does goes over a link that may be slow, between two of
// its screens: a waiting screen says what is going on meanwhile.

// working runs do, showing message when it takes a moment. tui.ErrLeft
// means the user left the screen while do goes on: what do writes must not
// be read then.
func working(message string, do func() error) error {
	if !interactive() {
		return do()
	}
	return tui.Working("launcher", message, do, tui.Options{})
}

// ask is Admin, with a waiting screen.
func (b LauncherBackend) ask(message string, r AdminRequest) (AdminAnswer, error) {
	var answer AdminAnswer
	err := working(message, func() (err error) {
		answer, err = b.Admin(r)
		return err
	})
	if err != nil {
		return AdminAnswer{}, err
	}
	return answer, nil
}

// open opens a window on workspace, starting it on on, with a waiting
// screen; a window that comes after the user left is closed.
func (b LauncherBackend) open(workspace, on string) (net.Conn, error) {
	opened := make(chan net.Conn, 1)
	err := working("Opening "+workspace, func() error {
		conn, err := b.Window(workspace, on, true)
		opened <- conn
		return err
	})
	if err == tui.ErrLeft || err == tui.ErrQuit {
		go func() {
			if conn := <-opened; conn != nil {
				conn.Close()
			}
		}()
		return nil, err
	}
	conn := <-opened
	if err != nil {
		return nil, err
	}
	return conn, nil
}
