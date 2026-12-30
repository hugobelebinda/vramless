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
	Keep(ctx context.Context) error // on for another whole idle timeout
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
	SignIn   bool     `json:"sign_in,omitempty"` // signing in to AWS fixes it
	Team     string   `json:"team,omitempty"`    // a team's GPU: connected, or away: Start connects, and Stop disconnects
	Boot     *GPUBoot `json:"boot,omitempty"`    // while it starts
}

// GPUBoot is how far a start has got.
type GPUBoot struct {
	Step    string `json:"step"`              // aws, copy, gpu, boot, files, load: in this order
	First   bool   `json:"first,omitempty"`   // this start copies the model into the person's account: it has the copy step
	Copied  int64  `json:"copied,omitempty"`  // bytes, in copy and files
	Total   int64  `json:"total,omitempty"`   // 0 when the size isn't known
	Seconds int    `json:"seconds,omitempty"` // how long boot, files or load has lasted
	Refused string `json:"refused,omitempty"` // in gpu, why AWS gives none yet: capacity, quota, or last: the one before is still turning off
	Crashes int    `json:"crashes,omitempty"` // how often the model's engine has failed; it is started again each time
}

// Options are what cmd/vramless hands to Run.
type Options struct {
	Version string // for /api/app/info
	Release string // the release's tag; empty for another build, which never looks for a newer one

	// FindOpencode finds an opencode the app can use, or says why there is
	// none: the window then offers to install one.
	FindOpencode func(ctx context.Context) (Opencode, error)
	// Install installs opencode or gh; nil when it can't.
	Install func(ctx context.Context, name string, progress func(done, total int64)) error
	// Environ is opencode's environment, KEY=VALUE. It may hold a secret:
	// never log it. It may ask AWS, so it is called in the background.
	Environ func(ctx context.Context) []string
	// Reload says that Environ may have changed: opencode restarts with it
	// once no task is working.
	Reload <-chan struct{}

	GPU        GPU
	Stack      Stack
	SignIn     SignIn                                              // to AWS; nil when it can't
	Upgrade    Upgrade                                             // to a newer release; nil when this copy isn't the app's to replace
	Command    Command                                             // `vramless` in a terminal; nil when it isn't the app's to install
	PickFolder func(ctx context.Context) (string, error)           // the folder dialog; nil when there is none
	OpenURL    func(url string) error                              // opens the browser; nil when there is none
	Notify     func(ctx context.Context, title, body string) error // a desktop notification; nil when there is none
	UseProfile func(name string)                                   // changes the AWS profile
	Dir        string                                              // ~/.vramless
	Open       func(ctx context.Context, url string) error         // opens the window; returns when the person closes it, or with its error
	Logger     *slog.Logger
	Out        io.Writer // one line for the person
}

// Upgrade installs a newer release in the place of this one.
type Upgrade interface {
	// Install puts the release tag there; this version goes on running.
	Install(ctx context.Context, tag string, progress func(done, total int64)) error
	// Reopen opens the installed version once this one has ended.
	Reopen() error
}

// Command is the `vramless` command for people who use opencode in their own
// editor.
type Command interface {
	Installed() bool
	Install(ctx context.Context) error
}

// Run listens on 127.0.0.1 with a free port, serves the interface and calls
// Open with the URL and the one-time key. opencode is found and started behind
// the open window, which offers to install it when there is none. Run ends when
// Open returns, with Open's error if it has one, or when ctx is done. The
// server and opencode stop in every case.
func Run(ctx context.Context, o Options) error {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.FindOpencode == nil {
		return errors.New("app: no way to find opencode")
	}
	if o.Environ == nil {
		o.Environ = func(context.Context) []string { return os.Environ() }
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
	uiFS, err := fs.Sub(uiAssets, "ui")
	if err != nil {
		return fmt.Errorf("app: interface: %w", err)
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("app: listen: %w", err)
	}
	hostPort := ln.Addr().String()

	life, end := context.WithCancel(ctx) // as long as the window
	defer end()
	openCtx, closeWindow := context.WithCancel(ctx)
	defer closeWindow()
	prefs := newPrefsStore(filepath.Join(o.Dir, "app.json"))
	environ := func(ctx context.Context) []string {
		p, err := prefs.load()
		if err != nil {
			return o.Environ(ctx) // the interface says what is wrong with the file
		}
		return withModels(o.Environ(ctx), p)
	}
	opencode := &keeper{find: o.FindOpencode, install: o.Install, environ: environ, log: o.Logger}
	handler := newServer(serverConfig{
		HostPort:   hostPort,
		Key:        key,
		Session:    session,
		PrefsDir:   o.Dir,
		GPU:        o.GPU,
		Version:    o.Version,
		Release:    o.Release,
		UI:         uiFS,
		Log:        o.Logger,
		Stack:      o.Stack,
		Opencode:   opencode,
		Install:    o.Install,
		SignIn:     o.SignIn,
		Command:    o.Command,
		Upgrade:    o.Upgrade,
		Quit:       closeWindow,
		PickFolder: o.PickFolder,
		OpenURL:    o.OpenURL,
		UseProfile: o.UseProfile,
		Notify:     o.Notify,
		Life:       life,
	})
	opencode.use = handler.proxy.use
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln) // errors end with Shutdown or Close
	}()
	if err := opencode.Start(life); err != nil {
		return err // it can't be busy yet
	}
	go func() {
		for {
			select {
			case <-o.Reload:
				opencode.Refresh(life)
			case <-life.Done():
				return
			}
		}
	}()

	appURL := fmt.Sprintf("http://%s/?key=%s", hostPort, key)
	opened := make(chan error, 1)
	go func() { opened <- o.Open(openCtx, appURL) }()

	// The window decides when the app ends: when Open returns, the server
	// and opencode stop with it, also when Open failed.
	select {
	case err = <-opened:
		if openCtx.Err() != nil && ctx.Err() == nil {
			err = nil // the app closed it itself, for a new version
		}
	case <-ctx.Done():
	}
	end()
	shutdown(srv)
	if cerr := opencode.Close(); err == nil {
		err = cerr
	}
	return err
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

// shutdown stops the HTTP server. The event stream never ends by itself, so
// Shutdown may wait for a client: 2 s, then Close.
func shutdown(srv *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
	}
}

// noopGPU answers when the app was started without a GPU control.
type noopGPU struct{}

func (noopGPU) Status(context.Context) GPUStatus {
	return GPUStatus{State: "unknown", Problem: "the app runs without a GPU control"}
}
func (noopGPU) Start(context.Context) error { return errors.New("app: no GPU") }
func (noopGPU) Stop(context.Context) error  { return errors.New("app: no GPU") }
func (noopGPU) Keep(context.Context) error  { return errors.New("app: no GPU") }

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}
