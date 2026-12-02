// genwinres writes the Windows resource objects that give swarmroom.exe its icon:
//
//	go run ./scripts/genwinres
//
// It reads assets/swarmroom-icon.png and writes rsrc_windows_amd64.syso and rsrc_windows_arm64.syso
// in the repository root; go build links them into the exe by their file names. Run it again
// when the icon changes.
package main

import (
	"fmt"
	"os"

	"github.com/jthunderbird/swarmroom/internal/winres"
)

func main() {
	png, err := os.ReadFile("assets/swarmroom-icon.png")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, machine := range map[string]uint16{"rsrc_windows_amd64.syso": winres.MachineAMD64, "rsrc_windows_arm64.syso": winres.MachineARM64} {
		obj, err := winres.Object(png, machine)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(name, obj, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("wrote", name, len(obj), "bytes")
	}
}
