// Package app is the local server of the desktop app (vramless app, Phase
// 11F): one HTTP server on 127.0.0.1, one private opencode serve, and the
// window that shows the interface.
//
// Contracts: PLAN.md, "Desktop app (internal/app, from Phase 11F)".
package app

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The interface: plain HTML, CSS and JavaScript, no build step. It may be
// empty until Phase 11F's interface lands; the package compiles either way.
//
//go:embed all:ui
var uiAssets embed.FS

// GPU is the graphics card the app can start and stop; it is implemented in
// cmd/vramless.
type GPU interface {
	Status(ctx context.Context) GPUStatus // never fails: a problem is in the status
	Start(ctx context.Context) error      // returns once the start is under way
	Stop(ctx context.Context) error
}

// GPUStatus is what the GPU card of the interface shows.
type GPUStatus struct {
	State    string   `json:"state"`               // none, not_deployed, off, starting, ready, stopping, unknown
	Place    string   `json:"place"`               // "Budget in us-east-1"; empty with none
	Model    string   `json:"model"`               // the catalog's name
	Note     string   `json:"note,omitempty"`      // one line: "busy with 1 request"
	IdleLeft *int     `json:"idle_left,omitempty"` // seconds until it turns itself off
	IdleFull int      `json:"idle_full,omitempty"` // seconds of the whole idle timeout
	TodayUSD *float64 `json:"today_usd"`           // null when unknown, never 0
	Problem  string   `json:"problem,omitempty"`
	Fix      string   `json:"fix,omitempty"` // the command that fixes it
}

// Options are what cmd/vramless hands to Run.
type Options struct {
	Version         string                                      // for /api/app/info
	Opencode        string                                      // path of the opencode program
	OpencodeVersion string                                      //
	Environ         []string                                    // environment for opencode, KEY=VALUE; may hold a secret, never log it
	Reload          <-chan []string                             // a new environment: opencode restarts with it once no task is working
	GPU             GPU                                         //
	Stack           Stack                                       //
	PickFolder      func(ctx context.Context) (string, error)   // the folder dialog; nil when there is none
	OpenURL         func(url string) error                      // opens the browser; nil when there is none
	UseProfile      func(name string)                           // changes the AWS profile
	Dir             string                                      // ~/.vramless
	Open            func(ctx context.Context, url string) error // opens the window; returns when the person closes it, or with its error
	Logger          *slog.Logger
	Out             io.Writer // one line for the person
}

// Run starts opencode, listens on 127.0.0.1 with a free port, serves the
// interface and calls Open with the URL and the one-time key. It ends when
// Open returns, with Open's error if it has one, or when ctx is done, or
// opencode exits by itself (that is an error, with opencode's last stderr
// lines). The server and opencode stop in every case.
func Run(ctx context.Context, o Options) error {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Opencode == "" {
		return errors.New("app: no opencode program to start")
	}
	if o.Open == nil {
		return errors.New("app: no window opener")
	}
	if o.GPU == nil {
		o.GPU = noopGPU{}
	}
	if o.Dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("app: home directory: %w", err)
		}
		o.Dir = filepath.Join(home, ".vramless")
	}

	key, err := randomHex(32)
	if err != nil {
		return fmt.Errorf("app: key: %w", err)
	}
	session, err := randomHex(32)
	if err != nil {
		return fmt.Errorf("app: session: %w", err)
	}

	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("app: listen: %w", err)
	}
	hostPort := ln.Addr().String()

	proc, err := startOpencode(ctx, o.Opencode, o.Environ, o.Logger)
	if err != nil {
		_ = ln.Close()
		return err
	}

	uiFS, err := fs.Sub(uiAssets, "ui")
	if err != nil {
		_ = proc.stop()
		_ = ln.Close()
		return fmt.Errorf("app: interface: %w", err)
	}

	handler := newServer(serverConfig{
		HostPort:   hostPort,
		Key:        key,
		Session:    session,
		OcURL:      proc.url,
		OcPassword: proc.password,
		PrefsDir:   o.Dir,
		GPU:        o.GPU,
		Version:    o.Version,
		OcVersion:  o.OpencodeVersion,
		UI:         uiFS,
		Log:        o.Logger,
		Stack:      o.Stack,
		PickFolder: o.PickFolder,
		OpenURL:    o.OpenURL,
		UseProfile: o.UseProfile,
	})
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln) // errors end with Shutdown or Close
	}()

	appURL := fmt.Sprintf("http://%s/?key=%s", hostPort, key)
	opened := make(chan error, 1)
	go func() { opened <- o.Open(ctx, appURL) }()

	// The window decides when the app ends: when Open returns, the server
	// and opencode stop with it, also when Open failed.
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := make(chan []string) // the new environment, once no task is working
	for {
		select {
		case err := <-opened:
			if err != nil {
				_ = shutdown(srv, proc)
				return err
			}
			return shutdown(srv, proc) // the person closed the window
		case <-ctx.Done():
			return shutdown(srv, proc)
		case <-proc.exited:
			_ = shutdown(srv, proc) // opencode is already gone
			return fmt.Errorf("app: opencode exited by itself: %w", proc.exitError())
		case environ := <-o.Reload:
			// The first start of the GPU made the key and the model that
			// opencode needs. The interface connects again by itself.
			go func(p *opencodeProc) {
				if p.waitIdle(waiting) {
					select {
					case idle <- environ:
					case <-waiting.Done():
					}
				}
			}(proc)
		case environ := <-idle:
			next, err := startOpencode(ctx, o.Opencode, environ, o.Logger)
			if err != nil {
				o.Logger.Warn("opencode didn't restart with the GPU's model", slog.String("error", err.Error()))
				continue
			}
			handler.proxy.use(next.url, next.password)
			_ = proc.stop()
			proc = next
		}
	}
}

// waitIdle waits until no task is working, so that a restart cuts none off.
func (p *opencodeProc) waitIdle(ctx context.Context) bool {
	for {
		if p.idle(ctx) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-p.exited:
			return false
		case <-time.After(2 * time.Second):
		}
	}
}

func (p *opencodeProc) idle(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+"/api/session/active", nil)
	if err != nil {
		return false
	}
	req.SetBasicAuth("opencode", p.password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var v struct {
		Data map[string]any `json:"data"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&v) == nil && len(v.Data) == 0
}

// shutdown stops the HTTP server and then opencode. The event stream never
// ends by itself, so Shutdown may wait for a client: 2 s, then Close.
func shutdown(srv *http.Server, proc *opencodeProc) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
	}
	return proc.stop()
}

// noopGPU answers when the app was started without a GPU control.
type noopGPU struct{}

func (noopGPU) Status(context.Context) GPUStatus {
	return GPUStatus{State: "unknown", Problem: "the app runs without a GPU control"}
}
func (noopGPU) Start(context.Context) error { return errors.New("app: no GPU") }
func (noopGPU) Stop(context.Context) error  { return errors.New("app: no GPU") }

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}
