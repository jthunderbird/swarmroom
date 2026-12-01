package agent

import "time"

// Req is the first line of every stream.
type Req struct {
	Op   string            `json:"op"` // ls | start | attach | resize | kill | snap | http | ping
	ID   string            `json:"id,omitempty"`
	Cmd  []string          `json:"cmd,omitempty"`
	Dir  string            `json:"dir,omitempty"`
	Env  []string          `json:"env,omitempty"`
	Cols int               `json:"cols,omitempty"`
	Rows int               `json:"rows,omitempty"`
	Meta map[string]string `json:"meta,omitempty"`
	Raw  bool              `json:"raw,omitempty"` // attach: replay raw bytes instead of the emulator snapshot
}

// Info describes one held terminal.
type Info struct {
	ID      string            `json:"id"`
	Cmd     []string          `json:"cmd"`
	PID     int               `json:"pid"`
	Alive   bool              `json:"alive"`
	Exit    string            `json:"exit,omitempty"`
	Cols    int               `json:"cols"`
	Rows    int               `json:"rows"`
	Viewers int               `json:"viewers"`
	Started time.Time         `json:"started"`
	Meta    map[string]string `json:"meta,omitempty"`
}
