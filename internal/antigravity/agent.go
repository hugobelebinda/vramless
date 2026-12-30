// Package antigravity runs tasks in Google's Antigravity, for the person's own
// Google account (docs/decisions.md, D76). It starts Google's own program, agy,
// as an ACP server and talks to it as any editor does: agy signs in, holds the
// sign-in, runs the tools and speaks to Google. Nothing here reads the sign-in,
// and nothing passes agy on as a model for another agent: Google's terms allow
// neither.
//
// The tasks are kept and told of in the shapes opencode's API has, so that the
// interface shows both alike.
package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/acp"
	"github.com/momoElbn/vramless/internal/private"
)

// Options is what New needs.
type Options struct {
	Dir     string                             // where the tasks are kept
	Version string                             // Vramless's own, which agy is told
	Prepare func(*exec.Cmd)                    // before the program starts; may be nil
	Start   func() (io.ReadWriteCloser, error) // nil: agy acp. For the tests
	Log     *slog.Logger
}

// Agent is Antigravity, as the app uses it.
type Agent struct {
	dir     string
	version string
	prepare func(*exec.Cmd)
	start   func() (io.ReadWriteCloser, error)
	log     *slog.Logger
	late    time.Duration // how long a word of agy's own stays the last one

	loaded   sync.Once
	mu       sync.Mutex // all below
	tasks    map[string]*task
	sessions map[string]*task // by Antigravity's own id
	known    known
	read     bool // known was read from its file
	heard    map[chan []byte]struct{}

	lining sync.Mutex // one start at a time
	line   *line
	closed bool
}

// New makes the agent. Nothing starts before a task or Connect needs it.
func New(o Options) *Agent {
	a := &Agent{
		dir: o.Dir, version: o.Version, prepare: o.Prepare, start: o.Start, log: o.Log, late: 4 * time.Second,
		tasks: map[string]*task{}, sessions: map[string]*task{}, heard: map[chan []byte]struct{}{},
	}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	if a.start == nil {
		a.start = a.program
	}
	return a
}

// ---- the program

// Program is the command of Google's Antigravity.
const Program = "agy"

// oldest is the first release that runs several sessions in one process, each
// in its own folder.
var oldest = [3]int{1, 6, 1}

// ErrOld is the error of an agy that is older than that.
var ErrOld = errors.New("Antigravity is too old: run `agy update` in a terminal") //nolint:staticcheck,revive // ST1005: a name

// errSignIn is what a task says when agy has no sign-in any more.
var errSignIn = errors.New("Antigravity isn't signed in any more. Connect Google again in the settings") //nolint:staticcheck,revive // ST1005: a name

// line is one running agy.
type line struct {
	*acp.Conn
	rw   io.ReadWriteCloser
	open map[string]bool // the sessions it has open; under Agent.mu
}

// pipes are a program's own input and output.
type pipes struct {
	io.Reader
	io.WriteCloser
	end func()
}

func (p *pipes) Close() error {
	err := p.WriteCloser.Close()
	p.end()
	return err
}

// secret is a variable of the app's environment that agy has no business with.
var secret = regexp.MustCompile(`^(VRAMLESS_|OPENROUTER_|AWS_|OPENCODE_|GEMINI_API_KEY=|GOOGLE_API_KEY=)`)

// program starts agy. Its input's end is what ends it.
func (a *Agent) program() (io.ReadWriteCloser, error) {
	cmd := exec.Command(Program, "acp") //nolint:noctx // Close ends it, so that it can finish writing
	cmd.Env = slices.DeleteFunc(os.Environ(), secret.MatchString)
	cmd.Dir = a.dir
	if a.prepare != nil {
		a.prepare(cmd)
	}
	if err := private.MkdirAll(a.dir); err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start Antigravity: %w", err)
	}
	out, w := io.Pipe()
	cmd.Stdout = w
	cmd.WaitDelay = 2 * time.Second // what the agent left running may hold the pipe
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("Antigravity isn't installed. Connect Google again in the settings") //nolint:staticcheck,revive // ST1005: a name
		}
		return nil, fmt.Errorf("start Antigravity: %w", err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = w.Close()
		close(ended)
	}()
	return &pipes{Reader: out, WriteCloser: in, end: func() {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}}, nil
}

var versionOf = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

func tooOld(version string) bool {
	m := versionOf.FindStringSubmatch(version)
	if m == nil {
		return false // it doesn't say: let it try
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return slices.Compare(v[:], oldest[:]) < 0
}

// connect gives the running agy, started if it isn't.
func (a *Agent) connect(ctx context.Context) (*line, error) {
	a.lining.Lock()
	defer a.lining.Unlock()
	if a.closed {
		return nil, errors.New("the app is closing")
	}
	if a.line != nil {
		select {
		case <-a.line.Done():
			_ = a.line.rw.Close()
			a.line = nil
		default:
			return a.line, nil
		}
	}
	rw, err := a.start()
	if err != nil {
		return nil, err
	}
	l := &line{rw: rw, open: map[string]bool{}}
	l.Conn = acp.New(rw, rw, acp.Handler{Notify: a.told, Ask: a.asked})
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var hello struct {
		AgentInfo struct {
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	err = l.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientInfo":         map[string]string{"name": "vramless", "title": "Vramless", "version": a.version},
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
	}, &hello)
	if err == nil && tooOld(hello.AgentInfo.Version) {
		err = ErrOld
	}
	if err != nil {
		_ = rw.Close()
		return nil, err
	}
	a.line = l
	return l, nil
}

// Close ends agy, and with it what it runs. The tasks that were at work are
// saved as they are then, before it returns.
func (a *Agent) Close() {
	a.lining.Lock()
	a.closed = true
	if a.line != nil {
		_ = a.line.rw.Close()
		a.line = nil
	}
	a.lining.Unlock()
	for end := time.Now().Add(3 * time.Second); a.atWork() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
}

// atWork reports whether a task isn't over yet, once agy has ended.
func (a *Agent) atWork() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	busy := false
	for _, t := range a.tasks {
		if t.late != nil { // agy went on by itself, and says no more
			t.late.Stop()
			t.late = nil
			a.finish(t)
		}
		busy = busy || t.running > 0
	}
	return busy
}

// ---- the models

// Model is one that the person's account may use, as opencode lists its own.
type Model struct {
	Provider     string         `json:"providerID"`
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Enabled      bool           `json:"enabled"`
	Status       string         `json:"status"`
	Capabilities map[string]any `json:"capabilities"`
	Variants     []Variant      `json:"variants"`
	Limit        *Limit         `json:"limit,omitempty"`
}

// Variant is how much a model thinks.
type Variant struct {
	ID string `json:"id"`
}

// Limit is how much a model can hold.
type Limit struct {
	Context int64 `json:"context"`
}

// known is what is remembered between two runs of the app.
type known struct {
	Connected bool      `json:"connected"`
	At        time.Time `json:"at"`
	Models    []listed  `json:"models"`
}

type listed struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Variants []string `json:"variants"`
	Context  int64    `json:"context,omitempty"`
}

const knownFile = "account.json"

// remember reads what is known, once; a.mu is held.
func (a *Agent) remember() *known {
	if !a.read {
		a.read = true
		if data, err := os.ReadFile(filepath.Join(a.dir, knownFile)); err == nil {
			_ = json.Unmarshal(data, &a.known) // a broken one: connect again
		}
	}
	return &a.known
}

func (a *Agent) keep() error {
	data, err := json.Marshal(a.known)
	if err != nil {
		return err
	}
	return a.write(knownFile, data)
}

// Connected reports whether the person connected their Google account here.
func (a *Agent) Connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.remember().Connected
}

// Models are those of the connected account; none without one.
func (a *Agent) Models() []Model {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := a.remember()
	out := []Model{}
	if !k.Connected {
		return out
	}
	for _, m := range k.Models {
		v := Model{Provider: Provider, ID: m.ID, Name: m.Name, Enabled: true, Status: "active", Variants: []Variant{},
			Capabilities: map[string]any{"tools": true, "input": []string{"text", "image"}}}
		for _, id := range m.Variants {
			v.Variants = append(v.Variants, Variant{ID: id})
		}
		if m.Context > 0 {
			v.Limit = &Limit{Context: m.Context}
		}
		out = append(out, v)
	}
	return out
}

// stale is when the models are looked at again: Google adds some now and then.
const stale = 24 * time.Hour

// Stale reports whether the connected account's models were last read long ago.
func (a *Agent) Stale() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := a.remember()
	return k.Connected && time.Since(k.At) > stale
}

// Connect asks agy, which is signed in, for the account's models, and remembers
// that the person wants them here. It sends no message to a model.
func (a *Agent) Connect(ctx context.Context) error {
	err := a.look(ctx)
	if errors.Is(err, errSignIn) && a.end() { // one that ran before the sign-in may not know of it
		err = a.look(ctx)
	}
	return err
}

// end closes an agy that has nothing to do, so that the next use starts another.
func (a *Agent) end() bool {
	a.lining.Lock()
	defer a.lining.Unlock()
	a.mu.Lock()
	busy := false
	for _, t := range a.tasks {
		busy = busy || t.running > 0
	}
	a.mu.Unlock()
	if busy || a.line == nil {
		return false
	}
	_ = a.line.rw.Close()
	a.line = nil
	return true
}

func (a *Agent) look(ctx context.Context) error {
	l, err := a.connect(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	place := filepath.Join(a.dir, "empty") // a session needs a folder: not one of the person's
	if err := private.MkdirAll(place); err != nil {
		return err
	}
	s, err := a.newSession(ctx, l, place)
	if err != nil {
		return err
	}
	defer func() { _ = l.Notify("session/close", map[string]string{"sessionId": s.ID}) }()
	models := []listed{}
	for _, m := range s.Options.model().values() {
		one := listed{ID: m.Value, Name: m.Name}
		if one.Name == "" {
			one.Name = one.ID
		}
		// How much it can think is only said of the chosen one.
		if o, err := setOption(ctx, l, s.ID, "model", m.Value); err == nil {
			for _, v := range o.thinking().values() {
				one.Variants = append(one.Variants, v.Value)
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
		models = append(models, one)
	}
	if len(models) == 0 {
		return errors.New("Antigravity gave no models for this account") //nolint:staticcheck,revive // ST1005: a name
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := a.remember()
	for i := range models {
		if j := slices.IndexFunc(k.Models, func(m listed) bool { return m.ID == models[i].ID }); j >= 0 {
			models[i].Context = k.Models[j].Context
		}
	}
	*k = known{Connected: true, At: time.Now(), Models: models}
	return a.keep()
}

// Disconnect takes the models away. agy itself stays signed in, and the tasks
// stay.
func (a *Agent) Disconnect() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.read, a.known = true, known{}
	return a.keep()
}

// ---- what agy says of a session

type option struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Current  any      `json:"currentValue"`
	Options  []choice `json:"options"`
}

// choice is one of an option's values, or a group of them.
type choice struct {
	Value   string   `json:"value"`
	Name    string   `json:"name"`
	Options []choice `json:"options"`
}

func (o option) values() []choice {
	var out []choice
	for _, c := range o.Options {
		if len(c.Options) > 0 {
			out = append(out, c.Options...)
		} else if c.Value != "" {
			out = append(out, c)
		}
	}
	return out
}

type options []option

func (o options) find(is func(option) bool) option {
	if i := slices.IndexFunc(o, is); i >= 0 {
		return o[i]
	}
	return option{}
}
func (o options) model() option { return o.find(func(x option) bool { return x.ID == "model" }) }
func (o options) thinking() option {
	return o.find(func(x option) bool { return x.ID == "thought_level" || x.Category == "thought_level" })
}

type session struct {
	ID      string  `json:"sessionId"`
	Options options `json:"configOptions"`
}

// asking is what every session of Antigravity is told: the app shows the
// conversation, and has no form for a question.
const asking = "Your replies are shown in Vramless, a desktop app. When you need an answer from the person, ask in your reply instead of with a question tool."

func (a *Agent) newSession(ctx context.Context, l *line, dir string) (session, error) {
	var s session
	err := plain(l.Call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{},
		"_meta": map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]string{"append": asking}}}}, &s))
	if err == nil && s.ID == "" {
		err = errors.New("Antigravity made no session") //nolint:staticcheck,revive // ST1005: a name
	}
	return s, err
}

// plain says in the app's words what agy answers when it has no sign-in.
func plain(err error) error {
	if acp.IsCode(err, acp.CodeSignIn) {
		return errSignIn
	}
	return err
}

func setOption(ctx context.Context, l *line, session, id, value string) (options, error) {
	var out struct {
		Options options `json:"configOptions"`
	}
	err := l.Call(ctx, "session/set_config_option", map[string]string{"sessionId": session, "configId": id, "value": value}, &out)
	return out.Options, err
}

// ---- who listens

// Listen gives what happens from now on, one event of opencode's shape at a
// time, until stop. The channel closes when the listener is too slow: it then
// has to read everything again.
func (a *Agent) Listen() (events <-chan []byte, stop func()) {
	ch := make(chan []byte, 4096)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.heard[ch] = struct{}{}
	return ch, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.heard, ch)
	}
}

// tell sends an event to everyone who listens; a.mu is held, so that they come
// in order.
func (a *Agent) tell(t *task, kind string, data map[string]any) {
	data["sessionID"] = t.ID
	msg, err := json.Marshal(map[string]any{"type": kind, "created": now(), "location": t.Location, "data": data})
	if err != nil {
		return
	}
	for ch := range a.heard {
		select {
		case ch <- msg:
		default:
			delete(a.heard, ch)
			close(ch)
		}
	}
}

// oneLine is the start of a text, for a title.
func oneLine(text string, most int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	r := []rune(strings.TrimSpace(line))
	if len(r) > most {
		cut := strings.TrimSpace(string(r[:most]))
		if i := strings.LastIndexByte(cut, ' '); i > most/2 {
			cut = cut[:i]
		}
		return cut + "…"
	}
	return string(r)
}
