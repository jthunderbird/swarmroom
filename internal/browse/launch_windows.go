package browse

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

var devtoolsURL = regexp.MustCompile(`DevTools listening on (ws://\S+)`)

// launch starts the browser with a debugging port on 127.0.0.1 (Go cannot hand a child the
// extra pipe handles --remote-debugging-pipe needs on Windows) and connects to it.
func launch(bin string, args []string) (*exec.Cmd, func([]byte) error, func() ([]byte, error), error) {
	cmd := exec.Command(bin, append(args, "--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, err
	}
	found := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if m := devtoolsURL.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case found <- m[1]:
				default:
				}
			}
		}
	}()
	var u string
	select {
	case u = <-found:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		return nil, nil, nil, errors.New("the browser did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, nil, nil, err
	}
	c.SetReadLimit(256 << 20)
	write := func(b []byte) error { return c.Write(context.Background(), websocket.MessageText, b) }
	read := func() ([]byte, error) {
		_, b, err := c.Read(context.Background())
		return b, err
	}
	return cmd, write, read, nil
}

func kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	k := exec.Command("taskkill", "/T", "/F", "/PID", itoa(cmd.Process.Pid))
	k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	_ = k.Run()
	_ = cmd.Process.Kill()
}
