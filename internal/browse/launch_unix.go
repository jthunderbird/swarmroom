//go:build linux || darwin

package browse

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"sync"
)

// launch starts the browser with its DevTools connection on a pipe (fd 3 in, fd 4 out), so no
// other program on this computer can reach it the way it could a debugging port.
func launch(bin string, args []string) (*exec.Cmd, func([]byte) error, func() ([]byte, error), error) {
	inR, inW, err := os.Pipe() // we write commands to inW; the browser reads fd 3
	if err != nil {
		return nil, nil, nil, err
	}
	outR, outW, err := os.Pipe() // the browser writes fd 4; we read outR
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, nil, nil, err
	}
	cmd := exec.Command(bin, append(args, "--remote-debugging-pipe")...)
	cmd.ExtraFiles = []*os.File{inR, outW}
	cmd.SysProcAttr = procAttr()
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, nil, nil, err
	}
	inR.Close()
	outW.Close()
	var wmu sync.Mutex
	write := func(b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_, err := inW.Write(append(b, 0))
		return err
	}
	br := bufio.NewReaderSize(outR, 1<<20)
	read := func() ([]byte, error) {
		b, err := br.ReadBytes(0)
		if err != nil {
			inW.Close()
			outR.Close()
			return nil, err
		}
		return bytes.TrimSuffix(b, []byte{0}), nil
	}
	return cmd, write, read, nil
}

// kill ends the browser and every process it started.
func kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killGroup(cmd.Process.Pid)
	_ = cmd.Process.Kill()
}
