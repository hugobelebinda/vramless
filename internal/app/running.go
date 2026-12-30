package app

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/private"
	"github.com/momoElbn/vramless/internal/remote"
)

// ---- one server for this computer's own window and the paired ones (D70). A
// server that others may use says where it is in ~/.vramless/running.json, and
// an app opened after it shows that server instead of starting its own.

// Running is a server that is there already.
type Running struct {
	PID     int    `json:"pid"`
	URL     string `json:"url"` // http://127.0.0.1:<port>
	Key     string `json:"key"` // the window's; the file is for its owner only
	Version string `json:"version"`

	dir    string
	client *http.Client
}

func runningFile(dir string) string { return filepath.Join(dir, "running.json") }

func (r Running) write(dir string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := private.MkdirAll(dir); err != nil {
		return err
	}
	return private.WriteFile(runningFile(dir), data)
}

// forget removes the file, unless another server wrote it since.
func (r Running) forget(dir string) {
	data, err := os.ReadFile(runningFile(dir))
	var now Running
	if err == nil && json.Unmarshal(data, &now) == nil && now.Key == r.Key {
		_ = os.Remove(runningFile(dir))
	}
}

// FindRunning finds the server that others may use, if one runs.
func FindRunning(ctx context.Context, dir string) (*Running, bool) {
	data, err := os.ReadFile(runningFile(dir))
	if err != nil {
		return nil, false
	}
	var r Running
	if json.Unmarshal(data, &r) != nil {
		return nil, false
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || r.Key == "" {
		return nil, false
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, false
	}
	r.dir = dir
	r.client = &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// The file stays after a crash, and another program may have the port since:
	// only the server that wrote it knows the key.
	ask := rand.Text()
	resp, err := r.call(ctx, http.MethodGet, "/running?ask="+ask)
	if err != nil {
		return nil, false
	}
	proof, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	_ = resp.Body.Close()
	if err != nil || !hmac.Equal(proof, []byte(runningProof(r.Key, ask))) {
		return nil, false
	}
	resp, err = r.call(ctx, http.MethodGet, "/?key="+r.Key)
	if err != nil {
		return nil, false
	}
	_ = resp.Body.Close()
	return &r, resp.StatusCode == http.StatusSeeOther
}

// runningProof shows that who answers ask knows the window's key.
func runningProof(key, ask string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = io.WriteString(mac, "vramless running "+ask)
	return hex.EncodeToString(mac.Sum(nil))
}

func (r *Running) call(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, r.URL+path, nil)
	if err != nil {
		return nil, err
	}
	return r.client.Do(req)
}

// Code has it open a new code, for `vramless host --code`.
func (r *Running) Code(ctx context.Context) (remote.HostState, error) {
	var v remote.HostState
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, r.URL+"/api/app/host", strings.NewReader(`{"code":true}`))
	if err != nil {
		return v, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return v, fmt.Errorf("the running Vramless doesn't answer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return v, fmt.Errorf("the running Vramless answered %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBody)).Decode(&v); err != nil {
		return v, fmt.Errorf("read the running Vramless's answer: %w", err)
	}
	return v, nil
}

// join shows the running server in a window of this process until the person
// closes it, or the server ends.
func (r *Running) join(ctx context.Context, open func(context.Context, string) error, front func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := r.call(ctx, http.MethodGet, "/api/app/window?pid="+strconv.Itoa(os.Getpid())+"&parent="+strconv.Itoa(os.Getppid())) //nolint:bodyclose // closed below
	if err != nil {
		return fmt.Errorf("the running Vramless doesn't answer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the running Vramless answered %s", resp.Status)
	}
	ended := make(chan struct{})
	go func() {
		for lines := bufio.NewScanner(resp.Body); lines.Scan(); { // until the server ends
			if lines.Text() == "front" && front != nil {
				front()
			}
		}
		close(ended)
		cancel()
	}()
	err = open(ctx, r.URL+"/?key="+r.Key)
	select {
	case <-ended:
		return nil // it closed the window with itself, for a new version
	default:
		return err
	}
}

// end asks an older server to make room. It doesn't while a task works.
func (r *Running) end(ctx context.Context) bool {
	resp, err := r.call(ctx, http.MethodPost, "/api/app/end")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return false
	}
	for range 100 {
		if _, there := FindRunning(ctx, r.dir); !there {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

// joined are the windows that other processes show of this server.
type joined struct {
	mu  sync.Mutex
	all []*joinedWindow // the newest last
}

type joinedWindow struct {
	pids  [2]int        // its process, and that one's parent
	front chan struct{} // come to the front
}

func (o *joined) add(r *http.Request) *joinedWindow {
	n := func(name string) int { v, _ := strconv.Atoi(r.URL.Query().Get(name)); return v }
	w := &joinedWindow{pids: [2]int{n("pid"), n("parent")}, front: make(chan struct{}, 1)}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.all = append(o.all, w)
	return w
}

func (o *joined) drop(w *joinedWindow) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.all = slices.DeleteFunc(o.all, func(x *joinedWindow) bool { return x == w })
}

// bringUp has the newest window come to the front, if there is one.
func (o *joined) bringUp() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.all) == 0 {
		return false
	}
	select {
	case o.all[len(o.all)-1].front <- struct{}{}:
	default: // it is about to
	}
	return true
}

func (o *joined) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.all)
}

// processes are those of the windows, which a new version waits for.
func (o *joined) processes() []int {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []int
	for _, w := range o.all {
		out = append(out, w.pids[0], w.pids[1])
	}
	return out
}

// windowHandler stays open as long as another process shows this server in its
// window: GET /api/app/window.
func (s *server) windowHandler(w http.ResponseWriter, r *http.Request) {
	me := s.windows.add(r)
	defer s.windows.drop(me)
	w.WriteHeader(http.StatusOK)
	if err := http.NewResponseController(w).Flush(); err != nil {
		return
	}
	for {
		select {
		case <-me.front:
			_, _ = io.WriteString(w, "front\n")
			_ = http.NewResponseController(w).Flush()
		case <-r.Context().Done():
			return
		case <-s.life.Done():
			return
		}
	}
}

// endHandler makes room for a newer version of the app, when nothing would be
// cut off by it.
func (s *server) endHandler(w http.ResponseWriter, r *http.Request) {
	if s.windows.count() > 0 || s.opencode != nil && !s.opencode.Idle(r.Context()) {
		writeError(w, http.StatusConflict, errors.New("it is in use"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
	time.AfterFunc(200*time.Millisecond, s.quit) // once the answer is out
}
