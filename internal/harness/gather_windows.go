package harness

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// gatherWindows is Script for Windows, which has neither sh nor /proc: the harness processes
// come from a process snapshot (folder and command line read from each one's process block),
// their sessions from the same files Script reads.
func gatherWindows(ctx context.Context, listOC bool) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "@@NOW@@\n%d\n@@PROCS@@\n", time.Now().Unix())
	seen := map[string]bool{}
	ocBin := ""
	for _, p := range windowsProcs() {
		b.WriteString(procLine(p))
		seen[p.harness] = true
		if p.harness == "opencode" && p.exe != "" {
			ocBin = p.exe
		}
	}
	home, _ := os.UserHomeDir()
	if seen["codex"] {
		b.Write(codexSection(home))
	}
	if seen["omp"] {
		b.Write(ompSection(home))
	}
	if seen["opencode"] {
		if ocBin == "" {
			ocBin = "opencode"
		}
		b.Write(openCodeSection(ctx, home, ocBin, listOC))
	}
	b.WriteString("@@END@@\n")
	return b.Bytes()
}

// windowsProcs lists the running harness processes a person started: not this program's own
// children (a probe's opencode), and not a harness's background service.
func windowsProcs() []proc {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	self := uint32(os.Getpid())
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []proc
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := strings.ToLower(windows.UTF16ToString(e.ExeFile[:]))
		h := strings.TrimSuffix(name, ".exe")
		if !isHarness(h) || e.ParentProcessID == self {
			continue
		}
		p, ok := readProc(e.ProcessID, e.ParentProcessID, h)
		if !ok || background(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func isHarness(name string) bool {
	for _, h := range All {
		if h.Bin == name {
			return true
		}
	}
	return false
}

// background is a harness process no person works in: a service or a one-off command.
func background(p proc) bool {
	if len(p.args) < 2 {
		return false
	}
	sub := map[string][]string{
		"codex":    {"app-server", "mcp", "mcp-server", "exec", "login", "logout", "apply", "completion", "proto"},
		"opencode": {"serve", "api", "session", "run", "web", "acp", "auth", "models", "upgrade"},
		"agy":      {"server", "acp", "usage", "conversations", "login", "logout", "update", "models", "mcp", "plugin", "plugins", "remote-control", "mic-serve", "install", "agents", "agent", "changelog"},
	}[p.harness]
	for _, s := range sub {
		if p.args[1] == s {
			return true
		}
	}
	if p.harness == "agy" {
		for _, a := range p.args[1:] {
			if a == "-p" || a == "--print" || a == "--prompt" {
				return true // headless: runs one prompt and exits
			}
		}
	}
	return false
}

// readProc reads a process's start, program, folder and command line.
func readProc(pid, ppid uint32, harness string) (proc, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return proc{}, false
	}
	defer windows.CloseHandle(h)
	p := proc{pid: int(pid), ppid: int(ppid), harness: harness}
	var c, x, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &x, &k, &u) == nil {
		p.start = c.Nanoseconds() / 1e9
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
		p.exe = windows.UTF16ToString(buf[:n])
	}
	var bi windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&bi), uint32(unsafe.Sizeof(bi)), nil) != nil || bi.PebBaseAddress == nil {
		return proc{}, false
	}
	var peb windows.PEB
	if !readMem(h, uintptr(unsafe.Pointer(bi.PebBaseAddress)), unsafe.Pointer(&peb), unsafe.Sizeof(peb)) || peb.ProcessParameters == nil {
		return proc{}, false
	}
	var pp windows.RTL_USER_PROCESS_PARAMETERS
	if !readMem(h, uintptr(unsafe.Pointer(peb.ProcessParameters)), unsafe.Pointer(&pp), unsafe.Sizeof(pp)) {
		return proc{}, false
	}
	p.cwd = readString(h, pp.CurrentDirectory.DosPath)
	if len(p.cwd) > 3 {
		p.cwd = strings.TrimRight(p.cwd, `\`)
	}
	cl := readString(h, pp.CommandLine)
	if args, err := windows.DecomposeCommandLine(cl); err == nil && len(args) > 0 {
		args[0] = strings.TrimSuffix(filepath.Base(args[0]), ".exe")
		p.args = args
	} else {
		p.args = []string{harness}
	}
	if p.cwd == "" {
		return proc{}, false
	}
	return p, true
}

func readMem(h windows.Handle, addr uintptr, dst unsafe.Pointer, size uintptr) bool {
	var n uintptr
	return windows.ReadProcessMemory(h, addr, (*byte)(dst), size, &n) == nil && n == size
}

func readString(h windows.Handle, s windows.NTUnicodeString) string {
	if s.Length == 0 || s.Buffer == nil {
		return ""
	}
	buf := make([]uint16, s.Length/2)
	if !readMem(h, uintptr(unsafe.Pointer(s.Buffer)), unsafe.Pointer(&buf[0]), uintptr(s.Length)) {
		return ""
	}
	return windows.UTF16ToString(buf)
}
