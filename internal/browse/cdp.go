package browse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// cdp is one connection to the browser over the Chrome DevTools Protocol. Pages are reached
// through it with flattened sessions (every message for a page carries its sessionId).
type cdp struct {
	write func([]byte) error

	next atomic.Int64
	mu   sync.Mutex
	wait map[int64]chan reply
	// onEvent gets every event; it must not block (it runs on the reading goroutine).
	onEvent func(method, session string, params json.RawMessage)
	done    chan struct{}
	err     error
}

type reply struct {
	Result json.RawMessage
	Err    *cdpError
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

func newCDP(write func([]byte) error) *cdp {
	return &cdp{write: write, wait: map[int64]chan reply{}, done: make(chan struct{})}
}

// run reads messages until read fails, then fails every call still waiting.
func (c *cdp) run(read func() ([]byte, error)) {
	for {
		b, err := read()
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.wait {
				ch <- reply{Err: &cdpError{Message: "browser connection closed"}}
				delete(c.wait, id)
			}
			c.mu.Unlock()
			close(c.done)
			return
		}
		var m struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     *cdpError       `json:"error"`
			SessionID string          `json:"sessionId"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.Method != "" {
			if c.onEvent != nil {
				c.onEvent(m.Method, m.SessionID, m.Params)
			}
			continue
		}
		c.mu.Lock()
		ch := c.wait[m.ID]
		delete(c.wait, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- reply{m.Result, m.Error}
		}
	}
}

// call sends a command (to the browser when session is "", else to that page) and waits for
// its result.
func (c *cdp) call(ctx context.Context, session, method string, params any, out any) error {
	id := c.next.Add(1)
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return errors.New("browser connection closed")
	}
	c.wait[id] = ch
	c.mu.Unlock()
	if err := c.write(b); err != nil {
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
		return err
	}
	select {
	case r := <-ch:
		if r.Err != nil {
			return fmt.Errorf("%s: %w", method, r.Err)
		}
		if out != nil && len(r.Result) > 0 {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}
