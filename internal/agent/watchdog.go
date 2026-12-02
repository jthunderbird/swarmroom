package agent

import (
	"log"
	"runtime"
	"time"
)

// watchdog writes every goroutine's stack to the log when the agent's main lock has been held
// for half a minute: a stuck agent (every list, start and attach waiting) then says where it
// is stuck instead of just hanging.
func (a *agent) watchdog() {
	held, dumped := 0, false
	for range time.Tick(10 * time.Second) {
		if a.mu.TryLock() {
			a.mu.Unlock()
			if dumped {
				log.Printf("agent lock free again")
			}
			held, dumped = 0, false
			continue
		}
		held++
		if held >= 3 && !dumped {
			dumped = true
			log.Printf("agent lock held for over %ds; every goroutine:\n%s", held*10, stacks())
		}
	}
}

func stacks() []byte {
	buf := make([]byte, 4<<20)
	return buf[:runtime.Stack(buf, true)]
}
