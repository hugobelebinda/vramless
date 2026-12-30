// Package window is what the app and its window's program tell each other on
// macOS and Linux (PLAN.md, "Desktop app"): one JSON message a line, over the
// program's standard input and output. The end of the stream is the end of the
// other side: the person closed the window, or the app ended.
package window

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Message has one field set.
type Message struct {
	// From the app to the window.
	Open  string `json:"open,omitempty"`  // show this page; it holds the one-time key, never log it
	Error string `json:"error,omitempty"` // show this text in a dialog, then end
	Pick  string `json:"pick,omitempty"`  // open a folder dialog with this title

	// From the window to the app.
	Folder *string `json:"folder,omitempty"` // the answer to Pick; empty when the person cancelled
}

// Conn sends and receives messages. Send may be called from any goroutine,
// Receive from one at a time.
type Conn struct {
	mu sync.Mutex
	w  io.Writer
	r  *bufio.Reader
}

// NewConn reads messages from r and writes them to w.
func NewConn(r io.Reader, w io.Writer) *Conn {
	return &Conn{w: w, r: bufio.NewReader(r)}
}

// Send writes one message.
func (c *Conn) Send(m Message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("window: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("window: %w", err)
	}
	return nil
}

// Receive waits for the next message. It returns io.EOF when the other side
// has ended.
func (c *Conn) Receive() (Message, error) {
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return Message{}, err // io.EOF as it is; half a line is no message
	}
	var m Message
	if err := json.Unmarshal(line, &m); err != nil {
		return Message{}, fmt.Errorf("window: a message is not JSON: %w", err)
	}
	return m, nil
}
