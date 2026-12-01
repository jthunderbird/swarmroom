//go:build unix

package agent

import (
	"fmt"
	"os"
	"strings"
)

func fmtSscan(s string, v *int) (int, error) { return fmt.Sscan(s, v) }

func isZombie(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err == nil && strings.Contains(string(b), ") Z ")
}
