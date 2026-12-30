package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// talk is an agent the test writes for: it reads the client's lines and answers.
func talk(t *testing.T, h Handler, agent func(in *bufio.Scanner, out io.Writer)) *Conn {
	t.Helper()
	fromClient, toAgent := io.Pipe()
	fromAgent, toClient := io.Pipe()
	go func() {
		agent(bufio.NewScanner(fromClient), toClient)
		_ = toClient.Close()
		_ = fromClient.Close()
	}()
	t.Cleanup(func() { _ = toAgent.Close() })
	return New(fromAgent, toAgent, h)
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestACallGetsItsAnswer(t *testing.T) {
	var said []string
	c := talk(t, Handler{Notify: func(m string, p json.RawMessage) { said = append(said, m+string(p)) }}, func(in *bufio.Scanner, out io.Writer) {
		in.Scan()
		var m message
		if err := json.Unmarshal(in.Bytes(), &m); err != nil || m.Method != "initialize" || m.Version != "2.0" {
			t.Errorf("sent %s", in.Bytes())
		}
		fmt.Fprintln(out, "Open the following link: https://example.com")
		fmt.Fprintln(out, `{"jsonrpc":"2.0","method":"session/update","params":{"n":1}}`)
		fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}`+"\n", m.ID)
		in.Scan()
	})
	var got struct{ ProtocolVersion int }
	if err := c.Call(ctx(t), "initialize", map[string]int{"protocolVersion": 1}, &got); err != nil || got.ProtocolVersion != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(said) != 1 || said[0] != `session/update{"n":1}` {
		t.Errorf("notifications: %q", said)
	}
}

func TestAnErrorKeepsItsCode(t *testing.T) {
	c := talk(t, Handler{}, func(in *bufio.Scanner, out io.Writer) {
		in.Scan()
		fmt.Fprintln(out, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"Authentication required"}}`)
		in.Scan()
	})
	err := c.Call(ctx(t), "session/new", struct{}{}, nil)
	if !IsCode(err, CodeSignIn) || IsCode(err, CodeNoSession) || err.Error() != "Authentication required" {
		t.Errorf("got %v", err)
	}
}

func TestTheAgentAsks(t *testing.T) {
	answers := make(chan string, 2)
	c := talk(t, Handler{Ask: func(m string, _ json.RawMessage, reply func(any)) bool {
		if m != "session/request_permission" {
			return false
		}
		go func() { reply(map[string]string{"outcome": "selected"}); reply("twice") }()
		return true
	}}, func(in *bufio.Scanner, out io.Writer) {
		fmt.Fprintln(out, `{"jsonrpc":"2.0","id":"a-1","method":"session/request_permission","params":{}}`)
		in.Scan()
		answers <- in.Text()
		fmt.Fprintln(out, `{"jsonrpc":"2.0","id":7,"method":"fs/write_text_file","params":{}}`)
		in.Scan()
		answers <- in.Text()
	})
	if got := <-answers; got != `{"jsonrpc":"2.0","id":"a-1","result":{"outcome":"selected"}}` {
		t.Errorf("answered %s", got)
	}
	if got := <-answers; !strings.Contains(got, `"id":7,"error":{"code":-32601`) {
		t.Errorf("answered %s", got)
	}
	<-c.Done()
}

func TestAnAgentThatEnds(t *testing.T) {
	c := talk(t, Handler{}, func(in *bufio.Scanner, _ io.Writer) { in.Scan() })
	if err := c.Call(ctx(t), "session/prompt", struct{}{}, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
	if err := c.Notify("session/cancel", struct{}{}); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
}

func TestACallThatIsGivenUp(t *testing.T) {
	c := talk(t, Handler{}, func(in *bufio.Scanner, _ io.Writer) {
		for in.Scan() { //nolint:revive // it never answers
		}
	})
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := c.Call(short, "session/prompt", struct{}{}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if len(c.waiting) != 0 {
		t.Error("the call still waits")
	}
}
