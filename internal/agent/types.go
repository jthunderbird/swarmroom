package agent

import "time"

// LeakedEnv are variables a parent Claude Code session leaks into the programs it starts.
// They make a claude think it is that session's child (no transcript, not listed) or borrow
// its name, so swarmroom and the agent drop them. Settings such as CLAUDE_CODE_USE_BEDROCK stay.
var LeakedEnv = map[string]bool{
	"CLAUDECODE": true, "AI_AGENT": true, "CLAUDE_PID": true, "CLAUDE_EFFORT": true,
	"CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_EXECPATH": true, "CLAUDE_CODE_SSE_PORT": true,
	"CLAUDE_CODE_SESSION_ID": true, "CLAUDE_CODE_SESSION_ATTENDED": true, "CLAUDE_CODE_BRIDGE_SESSION_ID": true,
	"CLAUDE_CODE_CHILD_SESSION": true, "CLAUDE_CODE_CHILD_NOTES_DIR": true,
	"CLAUDE_CODE_MESSAGING_SOCKET": true, "CLAUDE_CODE_MESSAGING_TOKEN": true,
	"CLAUDE_JOB_DIR": true, "CLAUDE_CODE_HOST_SHORT_TEMP_DIRS": true,
}

// Req is the first line of every stream.
type Req struct {
	// Op: hello | ls | start | attach | resize | kill | snap | run | http | tools | history | harness | branches | reply | fsls | fsop | fsget | fsput | upgrade | shutdown
	Op      string            `json:"op"`
	ID      string            `json:"id,omitempty"`
	Cmd     []string          `json:"cmd,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Env     []string          `json:"env,omitempty"`
	Cols    int               `json:"cols,omitempty"`
	Rows    int               `json:"rows,omitempty"`
	Meta    map[string]string `json:"meta,omitempty"`
	Force   bool              `json:"force,omitempty"`   // kill: SIGKILL
	Timeout int               `json:"timeout,omitempty"` // run: seconds
	Stdin   string            `json:"stdin,omitempty"`   // run
	// File browser (fsls fsop fsget fsput): Dir is the path, To the new path of a rename.
	To        string   `json:"to,omitempty"`
	Size      int64    `json:"size,omitempty"`      // fsput: bytes that follow
	Overwrite bool     `json:"overwrite,omitempty"` // fsput
	Mtime     int64    `json:"mtime,omitempty"`     // fsput: modified time to give the file
	Dirs      []string `json:"dirs,omitempty"`      // branches: the folders to read
}

// Hello is the agent's answer to "hello".
type Hello struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Upgrade bool   `json:"upgrade"` // can upgrade in place
	// Release is the swarmroom release the agent was built from (v0.0.N). Version (a hash of the
	// binary) differs between the full swarmroom binary and the bundled agent of one release.
	Release string `json:"release,omitempty"`
}

// RunResult is the answer to "run".
type RunResult struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Code   int    `json:"code"`
	Error  string `json:"error,omitempty"`
}

// Info describes one held terminal.
type Info struct {
	ID      string            `json:"id"`
	Cmd     []string          `json:"cmd"`
	PID     int               `json:"pid"`
	Alive   bool              `json:"alive"`
	Orphan  bool              `json:"orphan,omitempty"` // still running, but its terminal died with a previous agent
	Exit    string            `json:"exit,omitempty"`
	Cols    int               `json:"cols"`
	Rows    int               `json:"rows"`
	Viewers int               `json:"viewers"`
	Started time.Time         `json:"started"`
	Meta    map[string]string `json:"meta,omitempty"`
}
