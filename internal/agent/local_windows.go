//go:build windows

package agent

import "errors"

// DialLocal is not implemented on Windows yet (planned: phase 6 of the agent plan).
func DialLocal() (*Client, error) { return nil, errors.New("the agent does not run on Windows yet") }
