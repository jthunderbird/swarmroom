package usage

// Where each tool keeps its files, on each platform. The tools put them in the same place on all
// three systems (under the home folder), and each has an environment variable that moves them:
//
//	Claude Code  ~/.claude                   CLAUDE_CONFIG_DIR   (login: .credentials.json, or the macOS keychain)
//	Codex        ~/.codex                    CODEX_HOME          (sessions/YYYY/MM/DD/rollout-*.jsonl, auth.json)
//	OpenCode     ~/.local/share/opencode     XDG_DATA_HOME       (also on Windows and macOS: it uses XDG paths everywhere)
//	omp          ~/.omp/agent                PI_CODING_AGENT_DIR (sessions/<folder>/*.jsonl)

import (
	"os"
	"path/filepath"
	"runtime"
)

func opencodeDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "opencode")
	}
	return filepath.Join(home(), ".local", "share", "opencode")
}

func ompAgentDir() string {
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return d
	}
	return filepath.Join(home(), ".omp", "agent")
}

// binDirs are where these tools' programs are usually installed when they are not on the PATH
// the process has (a launcher or a macOS app starts with a short PATH).
func binDirs() []string {
	h := home()
	dirs := []string{
		filepath.Join(h, ".local", "bin"), filepath.Join(h, ".opencode", "bin"), filepath.Join(h, ".bun", "bin"),
		filepath.Join(h, "bin"), filepath.Join(h, ".npm-global", "bin"), filepath.Join(h, ".claude", "local"),
		filepath.Join(h, ".cargo", "bin"), filepath.Join(h, ".volta", "bin"),
	}
	switch runtime.GOOS {
	case "windows":
		for _, e := range []string{"APPDATA", "LOCALAPPDATA"} {
			if v := os.Getenv(e); v != "" {
				dirs = append(dirs, filepath.Join(v, "npm"), filepath.Join(v, "Programs", "claude"), filepath.Join(v, "Programs", "codex"), filepath.Join(v, "agy", "bin"))
			}
		}
		dirs = append(dirs, filepath.Join(h, "AppData", "Roaming", "npm"), filepath.Join(h, "AppData", "Local", "Programs", "claude"))
	case "darwin":
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	default:
		dirs = append(dirs, "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", "/snap/bin")
	}
	return dirs
}
