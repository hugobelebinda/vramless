package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// ocStartupTimeout is how long opencode may take to say where it
	// listens; ocStopTimeout how long it may take to end after its stdin
	// closes.
	ocStartupTimeout = 30 * time.Second
	ocStopTimeout    = 5 * time.Second

	// ocStderrKeep is how many of the last stderr lines the error when
	// opencode exits by itself holds.
	ocStderrKeep = 20
)

// opencodeProc is one private "opencode serve --stdio". opencode's own auth
// is HTTP Basic, user "opencode", with password; neither is ever logged.
type opencodeProc struct {
	cmd      *exec.Cmd
	url      string // http://127.0.0.1:<port>, from opencode's first stdout line
	password string // OPENCODE_SERVER_PASSWORD, never logged

	stdin      io.WriteCloser
	exited     chan struct{} // closed when the process is gone and the stderr tail is final
	stderrDone chan struct{} // closed when the last stderr line is in the tail

	stopOnce sync.Once
	mu       sync.Mutex
	tail     []string // the last ocStderrKeep stderr lines
	waitErr  error    // cmd.Wait's result; read only after exited is closed
}

// startOpencode starts <path> serve --stdio --port 0 with environ (minus any
// OPENCODE_SERVER_PASSWORD of the shell's, replaced by a random one) and
// waits up to 30 s for the first stdout line, JSON {"url":"http://127.0.0.1:<port>"}.
// A URL whose host isn't 127.0.0.1 is refused. environ may hold a secret:
// never log it.
func startOpencode(ctx context.Context, path string, environ []string, log *slog.Logger) (*opencodeProc, error) {
	password, err := randomHex(32)
	if err != nil {
		return nil, err
	}

	// The environment vramless up would give opencode, with this process's
	// own password: a password of the shell's would let another process in.
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "OPENCODE_SERVER_PASSWORD=") || strings.HasPrefix(kv, "OPENCODE_SERVER_USERNAME=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "OPENCODE_SERVER_PASSWORD="+password)

	cmd := exec.Command(path, "serve", "--stdio", "--port", "0") //nolint:noctx // stop ends it, not ctx, so that it can finish writing
	cmd.Env = env
	ownConsole(cmd)
	log.Debug("starting opencode", slog.String("path", path))

	// Own pipes, not StdinPipe and the like: cmd.Wait closes those when the
	// process exits, which could race the readers below. With own pipes the
	// readers own the ends, and a child that exits closes its end, so the
	// readers see EOF.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("app: opencode stdin: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("app: opencode stdout: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("app: opencode stderr: %w", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stderrW

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return nil, fmt.Errorf("app: start opencode: %w", err)
	}
	// The parent holds no end of a pipe the child does not: closing them
	// here means the child's exit is what ends each reader.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	p := &opencodeProc{
		cmd:        cmd,
		password:   password,
		stdin:      stdinW,
		exited:     make(chan struct{}),
		stderrDone: make(chan struct{}),
	}

	// Drain stderr, keeping the last lines for the error when opencode
	// exits by itself.
	go func() {
		defer close(p.stderrDone)
		sc := bufio.NewScanner(stderrR)
		for sc.Scan() {
			p.mu.Lock()
			p.tail = append(p.tail, sc.Text())
			if len(p.tail) > ocStderrKeep {
				p.tail = p.tail[len(p.tail)-ocStderrKeep:]
			}
			p.mu.Unlock()
		}
		_, _ = io.Copy(io.Discard, stderrR) // after a line too long for the scanner, opencode must not block
		_ = stderrR.Close()
	}()

	// The first stdout line is JSON {"url":"http://127.0.0.1:4596"}; the
	// rest is drained and dropped, so opencode never blocks on a full pipe.
	urlLine := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stdoutR)
		line, err := r.ReadBytes('\n')
		if err != nil {
			urlLine <- ""
			return
		}
		urlLine <- string(line)
		_, _ = io.Copy(io.Discard, r)
		_ = stdoutR.Close()
	}()

	go func() {
		p.waitErr = cmd.Wait()
		// The last stderr lines, but no longer than a moment: a program that the
		// agent left running can hold the pipe open.
		select {
		case <-p.stderrDone:
		case <-time.After(time.Second):
		}
		close(p.exited)
	}()

	fail := func(err error) error {
		_ = p.stdin.Close()
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		<-p.exited
		return err
	}

	select {
	case line := <-urlLine:
		if strings.TrimSpace(line) == "" {
			// stdout ended before a URL: opencode exited by itself.
			<-p.exited
			return nil, fmt.Errorf("app: opencode exited before it said where it listens: %w", p.exitError())
		}
		u, err := parseOcURL(line)
		if err != nil {
			return nil, fail(err)
		}
		p.url = u
	case <-p.exited:
		return nil, fail(fmt.Errorf("app: opencode exited before it said where it listens: %w", p.exitError()))
	case <-time.After(ocStartupTimeout):
		return nil, fail(fmt.Errorf("app: opencode did not say where it listens within %s", ocStartupTimeout))
	case <-ctx.Done():
		_ = p.stop() // it may be writing its database already
		return nil, fmt.Errorf("app: start opencode: %w", ctx.Err())
	}
	return p, nil
}

// stop ends opencode: it exits when its stdin closes. If it does not within
// 5 s, kill it.
func (p *opencodeProc) stop() error {
	p.stopOnce.Do(func() {
		_ = p.stdin.Close()
		select {
		case <-p.exited:
		case <-time.After(ocStopTimeout):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-p.exited
		}
	})
	if p.waitErr != nil {
		return fmt.Errorf("app: opencode: %w", p.waitErr)
	}
	return nil
}

// exitError is the error when opencode exits by itself: its last stderr
// lines, or its exit status when it said nothing.
func (p *opencodeProc) exitError() error {
	p.mu.Lock()
	tail := strings.Join(p.tail, "\n")
	p.mu.Unlock()
	if tail != "" {
		return errors.New(tail)
	}
	if p.waitErr != nil {
		return fmt.Errorf("exit status: %w", p.waitErr)
	}
	return errors.New("no message on stderr")
}

// parseOcURL checks opencode's first stdout line: JSON {"url":...}, and the
// URL must be on 127.0.0.1, with a port: the proxy dials it, and a URL
// elsewhere would send the password off this computer.
func parseOcURL(line string) (string, error) {
	line = strings.TrimSpace(line)
	var msg struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return "", fmt.Errorf("app: opencode's first stdout line is not JSON: %q: %w", line, err)
	}
	u, err := url.Parse(msg.URL)
	if err != nil {
		return "", fmt.Errorf("app: opencode's URL %q: %w", msg.URL, err)
	}
	if u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return "", fmt.Errorf("app: opencode listens on %q, not on 127.0.0.1 with a port", msg.URL)
	}
	return msg.URL, nil
}
