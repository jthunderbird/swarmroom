//go:build windows

package agent

import "errors"

// DialLocal is not implemented on Windows yet (the proof of concept is unix only).
func DialLocal() (*Client, error) { return nil, errors.New("the agent does not run on Windows yet") }
