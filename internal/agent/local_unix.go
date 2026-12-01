//go:build unix

package agent

import "net"

// DialLocal connects to this computer's agent, starting it if it is not running.
func DialLocal() (*Client, error) {
	c, err := net.Dial("unix", SockPath())
	if err != nil {
		if err := SpawnDaemon(); err != nil {
			return nil, err
		}
		if c, err = net.Dial("unix", SockPath()); err != nil {
			return nil, err
		}
	}
	return Dial(c)
}
