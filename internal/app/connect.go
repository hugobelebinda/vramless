package app

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/awslogin"
)

// SignIn is the sign-in to AWS (internal/awslogin.Flow).
type SignIn interface {
	Start(r awslogin.Request) error
	Status() awslogin.Status
	Choose(account, role string) error
	Cancel()
}

// awsHandler starts a sign-in (POST), says where it is (GET), or drops it
// (DELETE). The page's address stays here: it is only good for this sign-in.
func (s *server) awsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && atTheHost(w, r, "Sign in to AWS") { // the page comes back to the computer that asked
		return
	}
	if s.signIn == nil {
		writeError(w, http.StatusNotImplemented, errors.New("this app can't sign in to AWS"))
		return
	}
	switch r.Method {
	case http.MethodPost:
		var in awslogin.Request
		if !readJSON(w, r, &in) {
			return
		}
		if err := s.signIn.Start(in); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	case http.MethodDelete:
		s.signIn.Cancel()
	}
	st := s.signIn.Status()
	if st.State == "done" {
		s.keepProfile(st.Profile)
		s.gpus.invalidate()
	}
	st.URL = ""
	writeJSON(w, http.StatusOK, st)
}

// keepProfile remembers the profile a sign-in went to: the next start of the
// app uses it too, whatever its environment holds.
func (s *server) keepProfile(name string) {
	p, err := s.prefs.load()
	if err != nil || name == "" || p.Profile == name {
		return // a broken file is never overwritten here
	}
	p.Profile = name
	if err := s.prefs.set(p); err != nil {
		s.log.Warn("the AWS profile isn't remembered", slog.String("error", err.Error()))
	}
}

// awsPageHandler opens the sign-in's page once more.
func (s *server) awsPageHandler(w http.ResponseWriter, r *http.Request) {
	if atTheHost(w, r, "Sign in to AWS") {
		return
	}
	if s.signIn == nil || s.openURL == nil || s.signIn.Status().URL == "" {
		writeError(w, http.StatusConflict, errors.New("no sign-in is under way"))
		return
	}
	if err := s.openURL(s.signIn.Status().URL); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) awsRoleHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ Account, Role string }
	if !readJSON(w, r, &in) {
		return
	}
	if s.signIn == nil {
		writeError(w, http.StatusNotImplemented, errors.New("this app can't sign in to AWS"))
		return
	}
	if err := s.signIn.Choose(in.Account, in.Role); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- GitHub: gh signs in, and keeps the sign-in where it always does

// ghSignIn is where the sign-in to GitHub is.
type ghSignIn struct {
	State string `json:"state"`          // idle, installing, browser, done, failed
	Code  string `json:"code,omitempty"` // browser: what the person types there
	Done  int64  `json:"done,omitempty"` // installing: bytes
	Total int64  `json:"total,omitempty"`
	Error string `json:"error,omitempty"`
}

type ghConnect struct {
	mu     sync.Mutex
	now    ghSignIn
	cancel context.CancelFunc
	turn   int
}

func (c *ghConnect) get() ghSignIn {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now
	if now.State == "" {
		now.State = "idle"
	}
	return now
}

func (c *ghConnect) set(turn int, now ghSignIn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == turn {
		c.now = now
	}
}

func (c *ghConnect) begin(cancel context.CancelFunc, now ghSignIn) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	c.turn++
	c.cancel, c.now = cancel, now
	return c.turn
}

const ghDevicePage = "https://github.com/login/device"

// ghCode is the one-time code that gh prints.
var ghCode = regexp.MustCompile(`\b[0-9A-Z]{4}-[0-9A-Z]{4}\b`)

func (s *server) ghConnectHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		ctx, cancel := context.WithTimeout(s.life, 20*time.Minute)
		open := s.opener(r)
		turn := s.ghLogin.begin(cancel, ghSignIn{State: "installing"})
		go func() {
			defer cancel()
			if err := s.connectGitHub(ctx, turn, open); err != nil {
				s.ghLogin.set(turn, ghSignIn{State: "failed", Error: err.Error()})
				return
			}
			s.dropGitHub()
			s.ghLogin.set(turn, ghSignIn{State: "done"})
		}()
	case http.MethodDelete:
		s.ghLogin.begin(nil, ghSignIn{})
	}
	writeJSON(w, http.StatusOK, s.ghLogin.get())
}

func (s *server) connectGitHub(ctx context.Context, turn int, open func(string) error) error {
	// The tools step may be installing gh already.
	for p := s.program(ctx, "gh"); p.State == "installing"; p = s.program(ctx, "gh") {
		s.ghLogin.set(turn, ghSignIn{State: "installing", Done: p.Done, Total: p.Total})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !s.has(ctx, "gh") {
		if s.install == nil {
			return errors.New("install GitHub's command line tool first (cli.github.com)")
		}
		if err := s.install(ctx, "gh", func(done, total int64) { s.ghLogin.set(turn, ghSignIn{State: "installing", Done: done, Total: total}) }); err != nil {
			return err
		}
	}
	s.ghLogin.set(turn, ghSignIn{State: "browser"})
	last := ""
	err := s.follow(ctx, func(line string) {
		if code := ghCode.FindString(line); code != "" {
			s.ghLogin.set(turn, ghSignIn{State: "browser", Code: code})
			if open != nil {
				if err := open(ghDevicePage); err != nil {
					s.log.Warn("the browser didn't open", slog.String("error", err.Error()))
				}
			}
		} else if strings.TrimSpace(line) != "" {
			last = strings.TrimSpace(line)
		}
	}, "gh", "auth", "login", "--hostname", "github.com", "--git-protocol", "https", "--skip-ssh-key", "--web")
	if err != nil && last != "" {
		return errors.New(last)
	}
	return err
}

// followProgram runs a program and gives each line it prints to line.
func followProgram(ctx context.Context, line func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GH_BROWSER=")
	ownConsole(cmd)
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		return err
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		for sc := bufio.NewScanner(r); sc.Scan(); {
			line(sc.Text())
		}
		_, _ = io.Copy(io.Discard, r)
	}()
	err := cmd.Wait()
	_ = w.Close()
	<-read
	return err
}
