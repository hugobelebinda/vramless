package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/antigravity"
	"github.com/momoElbn/vramless/internal/tools"
)

// Opencode is the opencode program the app runs.
type Opencode struct {
	Path    string
	Version string
	Own     bool // the app installed it (internal/tools), not the person
}

// Program is one of the programs the app works with, as the interface shows it.
type Program struct {
	Name    string `json:"name"`  // opencode, gh, git
	State   string `json:"state"` // missing, installing, starting (opencode), ready, failed
	Version string `json:"version,omitempty"`
	Done    int64  `json:"done,omitempty"` // bytes, while it is installing
	Total   int64  `json:"total,omitempty"`
	Error   string `json:"error,omitempty"` // why it is missing or failed
}

// keeper finds, installs, starts and restarts the app's opencode. The window
// is open all the while: it shows the keeper's Program.
type keeper struct {
	find    func(context.Context) (Opencode, error)
	install func(ctx context.Context, name string, progress func(done, total int64)) error
	environ func(context.Context) []string
	use     func(url, password string) // the proxy's
	log     *slog.Logger

	work sync.WaitGroup // what is under way, so that no opencode is left behind

	mu      sync.Mutex
	busy    bool
	closed  bool
	status  Program
	program Opencode
	proc    *opencodeProc
	with    []string // the environment proc has; may hold a secret
}

func (k *keeper) get() Program {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status
}

func (k *keeper) set(p Program) {
	p.Name = "opencode"
	k.mu.Lock()
	k.status = p
	k.mu.Unlock()
}

// run does one thing at a time in the background, until the app ends.
func (k *keeper) run(ctx context.Context, first Program, do func(ctx context.Context) error) error {
	first.Name = "opencode"
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed || k.busy {
		return errors.New("opencode is being installed or started already")
	}
	k.busy, k.status = true, first
	k.work.Go(func() {
		err := do(ctx)
		k.mu.Lock()
		defer k.mu.Unlock()
		k.busy = false
		if err != nil {
			k.status = Program{Name: "opencode", State: "failed", Error: err.Error()}
			k.log.Warn("opencode", slog.String("error", err.Error()))
		}
	})
	return nil
}

// Start finds opencode and starts it.
func (k *keeper) Start(ctx context.Context) error {
	return k.run(ctx, Program{State: "starting"}, k.start)
}

// Install installs the app's own opencode, then starts it.
func (k *keeper) Install(ctx context.Context) error {
	if k.install == nil {
		return errors.New("this app can't install opencode")
	}
	return k.run(ctx, Program{State: "installing"}, func(ctx context.Context) error {
		if err := k.install(ctx, "opencode", func(done, total int64) { k.set(Program{State: "installing", Done: done, Total: total}) }); err != nil {
			return err
		}
		k.set(Program{State: "starting"})
		return k.start(ctx)
	})
}

func (k *keeper) start(ctx context.Context) error {
	program, err := k.find(ctx)
	if err != nil {
		k.set(Program{State: "missing", Error: err.Error()})
		return nil
	}
	environ := k.environ(ctx)
	proc, err := startOpencode(ctx, program.Path, environ, k.log)
	if err != nil {
		return err
	}
	k.mu.Lock()
	old := k.proc
	if k.closed {
		k.mu.Unlock()
		return proc.stop()
	}
	k.program, k.proc, k.with = program, proc, environ
	k.status = Program{Name: "opencode", State: "ready", Version: program.Version}
	k.mu.Unlock()
	k.use(proc.url, proc.password)
	go k.watch(proc)
	if old != nil {
		_ = old.stop() // it was asked to end: how it did says nothing
	}
	return nil
}

// watch says so when opencode ends by itself.
func (k *keeper) watch(proc *opencodeProc) {
	<-proc.exited
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.proc == proc && !k.closed {
		k.proc = nil
		k.status = Program{Name: "opencode", State: "failed", Error: "opencode ended by itself: " + proc.exitError().Error()}
		k.log.Warn("opencode ended by itself")
	}
}

// Refresh starts opencode again when its environment has changed (the first
// start of the GPU makes the key and the model it needs), once no task works.
// The interface connects again by itself.
func (k *keeper) Refresh(ctx context.Context) {
	k.mu.Lock()
	proc, with := k.proc, k.with
	k.mu.Unlock()
	if proc == nil || slices.Equal(k.environ(ctx), with) || !proc.waitIdle(ctx) {
		return
	}
	k.mu.Lock()
	same, now := k.proc == proc, k.status
	k.mu.Unlock()
	if !same {
		return
	}
	_ = k.run(ctx, now, func(ctx context.Context) error { // busy: it is starting already, with the new environment
		if err := k.start(ctx); err != nil {
			k.log.Warn("opencode didn't restart with the GPU's model", slog.String("error", err.Error())) // the old one goes on
		}
		return nil
	})
}

// Idle reports whether no task is working.
func (k *keeper) Idle(ctx context.Context) bool {
	k.mu.Lock()
	proc := k.proc
	k.mu.Unlock()
	return proc == nil || proc.idle(ctx)
}

// Close ends opencode, and waits for what was under way. ctx, which that was
// given, is done by now.
func (k *keeper) Close() error {
	k.mu.Lock()
	k.closed = true
	proc := k.proc
	k.mu.Unlock()
	var err error
	if proc != nil {
		err = proc.stop()
	}
	k.work.Wait()
	return err
}

// ---- gh and git

// installing is the state of an install that the interface watches.
type installing struct {
	mu   sync.Mutex
	now  Program
	busy bool
}

func (i *installing) begin(name string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.busy {
		return false
	}
	i.busy, i.now = true, Program{Name: name, State: "installing"}
	return true
}

func (i *installing) progress(done, total int64) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.now.Done, i.now.Total = done, total
}

func (i *installing) end(err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.busy = false
	if err != nil {
		i.now.State, i.now.Error = "failed", err.Error()
	} else {
		i.now = Program{}
	}
}

// program is gh or git: there, missing, or on its way.
func (s *server) program(ctx context.Context, name string) Program {
	s.installs.mu.Lock()
	now := s.installs.now
	s.installs.mu.Unlock()
	if now.Name == name && now.State == "installing" {
		return now
	}
	if s.has(ctx, name) {
		return Program{Name: name, State: "ready"}
	}
	if now.Name == name && now.State == "failed" {
		return now
	}
	return Program{Name: name, State: "missing"}
}

// hasProgram reports whether gh or git can be run.
func hasProgram(ctx context.Context, name string) bool {
	path, err := exec.LookPath(name)
	if err != nil {
		return false
	}
	if runtime.GOOS == "darwin" && path == "/usr/bin/git" {
		// Without Apple's command line tools this is only an offer to install them.
		return exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Run() == nil
	}
	return true
}

func (s *server) programsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		list := []Program{s.program(r.Context(), "gh"), s.program(r.Context(), "git")}
		if s.opencode != nil {
			list = append([]Program{s.opencode.get()}, list...)
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	var in struct {
		Name string `json:"name"`
		Do   string `json:"do"` // install, or start: opencode, once more
	}
	if !readJSON(w, r, &in) {
		return
	}
	var err error
	switch {
	case in.Name == "opencode" && s.opencode != nil && in.Do == "install":
		err = s.opencode.Install(s.life)
	case in.Name == "opencode" && s.opencode != nil && in.Do == "start":
		err = s.opencode.Start(s.life)
	case in.Name == "gh" && in.Do == "install" && s.install != nil:
		err = s.installGitHubTool()
	case in.Name == "git" && in.Do == "install":
		if runtime.GOOS == "darwin" && atTheHost(w, r, "Install git") { // Apple's window asks there
			return
		}
		err = s.installGit(s.opener(r))
	default:
		writeError(w, http.StatusBadRequest, errors.New("there is nothing like that to install"))
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// installGitHubTool installs gh by itself, before the sign-in needs it.
func (s *server) installGitHubTool() error {
	if !s.installs.begin("gh") {
		return errors.New("something is being installed already")
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.life, 20*time.Minute)
		defer cancel()
		s.installs.end(s.install(ctx, "gh", s.installs.progress))
		s.dropGitHub() // what it said without gh
	}()
	return nil
}

// gitWindows is where git's own installer puts it, which this process's PATH
// doesn't name yet.
const gitWindows = `Git\cmd`

// installGit has the system install git: it isn't the app's to bring.
func (s *server) installGit(open func(string) error) error {
	switch runtime.GOOS {
	case "darwin":
		// Apple's own window asks and shows how it goes.
		if err := exec.CommandContext(s.life, "/usr/bin/xcode-select", "--install").Run(); err != nil {
			return errors.New("macOS didn't offer to install git: run xcode-select --install in Terminal")
		}
		return nil
	case "windows":
		winget, err := exec.LookPath("winget")
		if err != nil {
			return open("https://git-scm.com/downloads/win")
		}
		if !s.installs.begin("git") {
			return errors.New("something is being installed already")
		}
		go func() {
			cmd := exec.CommandContext(s.life, winget, "install", "--id", "Git.Git", "--exact", "--source", "winget", "--silent", "--accept-package-agreements", "--accept-source-agreements")
			ownConsole(cmd)
			err := cmd.Run()
			for _, root := range []string{os.Getenv("ProgramFiles"), filepath.Join(os.Getenv("LocalAppData"), "Programs")} {
				addPATH(filepath.Join(root, gitWindows))
			}
			if err != nil && !s.has(s.life, "git") {
				err = errors.New("git wasn't installed: get it from git-scm.com")
			} else {
				err = nil
			}
			s.installs.end(err)
		}()
		return nil
	default:
		return errors.New("install git with your distribution's package manager")
	}
}

// AddPATH names a folder on this process's PATH that a program will be installed
// into: opencode, which starts before that, then finds it there.
func AddPATH(dir string) {
	if !slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) {
		_ = os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+dir)
	}
}

// addPATH adds a folder at the end of this process's PATH, and so of the
// programs it starts, when it is there.
func addPATH(dir string) {
	if _, err := os.Stat(dir); err == nil { //nolint:gosec // G703: a folder of this app's or of git's installer
		AddPATH(dir)
	}
}

// InstallTool is Options.Install in the binary: it installs into dir.
func InstallTool(dir string) func(context.Context, string, func(done, total int64)) error {
	return func(ctx context.Context, name string, progress func(done, total int64)) error {
		if name == "claude" {
			return tools.InstallClaude(ctx, dir, progress, func(ctx context.Context, program string, args ...string) error {
				_, err := runProgram(ctx, homeDir(), program, args...)
				return err
			})
		}
		if name == antigravity.Program {
			return tools.InstallAntigravity(ctx, dir, tools.AntigravityDir(homeDir()), progress, func(ctx context.Context, program string, args ...string) error {
				_, err := runProgram(ctx, homeDir(), program, args...)
				return err
			})
		}
		for _, t := range []tools.Tool{tools.Opencode, tools.GitHub} {
			if t.Name == name {
				_, err := tools.Install(ctx, t, dir, progress)
				if err == nil {
					addPATH(dir)
				}
				return err
			}
		}
		return fmt.Errorf("there is no %s to install", name)
	}
}
