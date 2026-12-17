package harness

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/jthunderbird/swarmroom/internal/agy"
	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Gather collects on this computer what Probe reads: Script's output, with the sections only Go
// can produce added before its end. Swarmroom's agent runs it for its host (op "harness"), and
// swarmroom itself for the computer it runs on.
func Gather(ctx context.Context, listOC bool) []byte {
	var out []byte
	if runtime.GOOS == "windows" {
		out = gatherWindows(ctx, listOC)
	} else {
		script := Script
		if listOC {
			script = "SR_OC=1\n" + script
		}
		c := exec.CommandContext(ctx, "sh", "-c", hosts.RemotePath+script)
		hosts.Background(c)
		out, _ = c.CombinedOutput()
	}
	extra := agySection(ctx)
	if i := bytes.LastIndex(out, []byte("@@END@@")); i >= 0 {
		return append(append(append([]byte{}, out[:i]...), extra...), out[i:]...)
	}
	return append(out, extra...)
}

// agySection lists agy's newest conversations, one line per workspace folder:
// modified (unix s) TAB id TAB folder TAB name TAB 1 if a turn is running.
func agySection(ctx context.Context) []byte {
	convs := agy.List(ctx, 40, true)
	if len(convs) == 0 {
		return nil
	}
	var b bytes.Buffer
	b.WriteString("@@AGY@@\n")
	clean := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	for _, c := range convs {
		turn := 0
		if c.Running() {
			turn = 1
		}
		for _, w := range c.Workspaces {
			fmt.Fprintf(&b, "%d\t%s\t%s\t%s\t%d\n", c.Modified.Unix(), clean.Replace(c.ID), clean.Replace(w), clean.Replace(c.Name()), turn)
		}
	}
	return b.Bytes()
}
