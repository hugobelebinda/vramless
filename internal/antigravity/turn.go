package antigravity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/acp"
)

// task is a Task while the app runs.
type task struct {
	saved
	gone    bool // deleted
	running int  // messages agy hasn't answered yet
	sent    bool // one of them has reached it
	stopped bool // the person stopped it
	deaf    bool // what agy says isn't for the conversation, until the next message
	problem error
	cancel  context.CancelFunc
	at      *Message // the agent's, being written
	began   int64
	open    *Part  // the text being written in it
	said    string // agy's id of that text
	calls   map[string]*call
	asks    []*ask
	savedAt time.Time
	late    *time.Timer // agy goes on by itself, after its answer

	opening sync.Mutex // one at a time gets the session ready
	set     struct {
		line *line
		m    ModelRef
		mode string
	}
}

// Refused is an error with the HTTP status that opencode has for it.
type Refused struct {
	Status  int
	Message string
}

func (r *Refused) Error() string { return r.Message }

func refuse(status int, format string, args ...any) error {
	return &Refused{status, fmt.Sprintf(format, args...)}
}

func newID(kind string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b) // it never fails
	return kind + hex.EncodeToString(b)
}

// get finds a task; a.mu is held.
func (a *Agent) get(id string) (*task, error) {
	a.load()
	t := a.tasks[id]
	if t == nil {
		return nil, refuse(http.StatusNotFound, "Session not found: %s", id)
	}
	return t, nil
}

// Draft is what a task starts with.
type Draft struct {
	Title       string          `json:"title"`
	Location    Location        `json:"location"`
	Agent       string          `json:"agent"`
	Model       ModelRef        `json:"model"`
	Permissions []Rule          `json:"permissions"`
	Metadata    json.RawMessage `json:"metadata"`
}

// Create makes a task. agy hears of it with its first message.
func (a *Agent) Create(n Draft) (Task, error) {
	if info, err := os.Stat(n.Location.Directory); err != nil || !info.IsDir() || !filepath.IsAbs(n.Location.Directory) {
		return Task{}, refuse(http.StatusBadRequest, "the folder isn't there: %s", n.Location.Directory)
	}
	if n.Agent == "" {
		n.Agent = "build"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	t := &task{saved: saved{Named: n.Title != "", Task: Task{ID: newID(prefix), Title: n.Title, Location: n.Location, Agent: n.Agent, Model: n.Model,
		Permissions: n.Permissions, Metadata: n.Metadata, Time: Times{Created: now(), Updated: now()}}}}
	a.tasks[t.ID] = t
	a.save(t)
	return t.Task, nil
}

// List gives the tasks, the settled ones or the others.
func (a *Agent) List(archived bool) []Task {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	out := []Task{}
	for _, t := range a.tasks {
		if (t.Time.Archived > 0) == archived {
			out = append(out, t.Task)
		}
	}
	slices.SortFunc(out, func(x, y Task) int { return int(y.Time.Updated - x.Time.Updated) })
	return out
}

// Get gives one task.
func (a *Agent) Get(id string) (Task, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return Task{}, err
	}
	return t.Task, nil
}

// Messages gives a task's last messages as JSON, the newest first.
func (a *Agent) Messages(id string, most int) (json.RawMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return nil, err
	}
	list := slices.Clone(t.Messages)
	slices.Reverse(list)
	if most > 0 && len(list) > most {
		list = list[:most]
	}
	if list == nil {
		list = []*Message{}
	}
	return json.Marshal(list) // here: a turn may be writing in them
}

// Active are the ids of the tasks at work.
func (a *Agent) Active() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	out := []string{}
	for id, t := range a.tasks {
		if t.running > 0 || t.late != nil {
			out = append(out, id)
		}
	}
	return out
}

// Change is what PATCH changes; nil leaves a thing as it is.
type Change struct {
	Title       *string         `json:"title"`
	Archived    *bool           `json:"archived"`
	Metadata    json.RawMessage `json:"metadata"`
	Permissions []Rule          `json:"permissions"`
}

// Patch changes a task.
func (a *Agent) Patch(id string, c Change) (Task, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return Task{}, err
	}
	if c.Title != nil {
		t.Title, t.Named = *c.Title, true
	}
	if c.Archived != nil {
		t.Time.Archived = 0
		if *c.Archived {
			t.Time.Archived = now()
		}
	}
	if c.Metadata != nil {
		t.Metadata = c.Metadata
	}
	if c.Permissions != nil {
		t.Permissions = c.Permissions
	}
	a.save(t)
	return t.Task, nil
}

// SetModel changes who answers the next message. Another provider's model
// can't: the conversation is Antigravity's.
func (a *Agent) SetModel(id string, m ModelRef) error {
	if m.Provider != Provider {
		return ErrOther
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	t.Model = m
	a.save(t)
	return nil
}

// ErrOther refuses to take a task from the one agent to the other.
var ErrOther = &Refused{http.StatusConflict, "A task stays with the agent it started with. Start a new task to use this model."}

// SetAgent changes between Build and Plan.
func (a *Agent) SetAgent(id, agent string) error {
	if agent != "build" && agent != "plan" {
		return refuse(http.StatusBadRequest, "there is no agent %q", agent)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	t.Agent = agent
	a.save(t)
	return nil
}

// Delete forgets a task. Antigravity keeps its own record of the conversation.
func (a *Agent) Delete(id string) error {
	if err := a.Interrupt(id); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(a.dir, t.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	t.gone, t.deaf = true, true
	delete(a.tasks, id)
	delete(a.sessions, t.Session)
	return nil
}

// Note goes to the agent with the next message, and isn't shown.
func (a *Agent) Note(id, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	t.Notes = append(t.Notes, text)
	a.save(t)
	return nil
}

// ---- a message

// Prompt is the person's message.
type Prompt struct {
	Text   string                `json:"text"`
	Files  []File                `json:"files"`
	Skills []struct{ ID string } `json:"skills"`
}

type block map[string]any

func words(text string) block { return block{"type": "text", "text": text} }

// block is a file as agy takes it: a picture whole, any other by its address.
func (f *File) block() (block, error) {
	if head, data, ok := strings.Cut(f.URI, ";base64,"); ok && strings.HasPrefix(head, "data:image/") {
		f.Mime = strings.TrimPrefix(head, "data:")
		return block{"type": "image", "mimeType": f.Mime, "data": data}, nil
	}
	path, err := filePath(f.URI)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "that file can't go with a message")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, refuse(http.StatusBadRequest, "File not found: %s", f.Name)
	}
	return block{"type": "resource_link", "uri": f.URI, "name": f.Name}, nil
}

func filePath(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return "", errors.New("not a file")
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		if u.Host != "" {
			path = "//" + u.Host + path
		} else {
			path = strings.TrimPrefix(path, "/")
		}
	}
	return filepath.FromSlash(path), nil
}

// Prompt sends the person's message. While the agent works, it reaches it in
// the middle of that.
func (a *Agent) Prompt(id string, in Prompt) error {
	if len(in.Skills) > 0 { // the interface then sends the skill's text as a note
		return refuse(http.StatusBadRequest, "Skill not found: %s", in.Skills[0].ID)
	}
	blocks := []block{}
	if strings.TrimSpace(in.Text) != "" {
		blocks = append(blocks, words(in.Text))
	}
	for i := range in.Files {
		b, err := in.Files[i].block()
		if err != nil {
			return err
		}
		blocks = append(blocks, b)
	}
	if len(blocks) == 0 {
		return refuse(http.StatusBadRequest, "the message is empty")
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	if t.stopped {
		return refuse(http.StatusConflict, "Antigravity is still stopping. Try again in a moment")
	}
	if len(t.Notes) > 0 {
		blocks = append([]block{words(strings.Join(t.Notes, "\n\n"))}, blocks...)
		t.Notes = nil
	}
	if t.late != nil {
		t.late.Stop()
		t.late = nil
	}
	a.shut(t)
	a.complete(t) // what comes now answers this message
	m := &Message{ID: newID("msg_"), Type: "user", Text: in.Text, Files: in.Files, Time: span(now(), 0)}
	t.Messages = append(t.Messages, m)
	t.Time.Updated, t.deaf = now(), false
	a.tell(t, "session.inbox.enqueued", map[string]any{"inboxID": m.ID, "item": map[string]any{"type": "user", "payload": m}})
	if t.Title == "" {
		if t.Title = oneLine(in.Text, 60); t.Title == "" {
			t.Title = "A picture"
		}
		a.tell(t, "session.renamed", map[string]any{"title": t.Title})
	}
	if t.running == 0 {
		t.problem, t.sent = nil, false
		a.tell(t, "session.execution.started", map[string]any{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	if before := t.cancel; before != nil {
		t.cancel = func() { before(); cancel() }
	} else {
		t.cancel = cancel
	}
	t.running++
	a.save(t)
	go func() {
		defer cancel()
		a.ended(t, a.turn(ctx, t, blocks))
	}()
	return nil
}

// turn has agy answer one message.
func (a *Agent) turn(ctx context.Context, t *task, blocks []block) error {
	l, err := a.connect(ctx)
	if err != nil {
		return err
	}
	id, recap, err := a.ready(ctx, l, t)
	if err != nil {
		return err
	}
	if recap != "" {
		blocks = append([]block{words(recap)}, blocks...)
	}
	a.mu.Lock()
	stopped := t.stopped
	t.sent = true
	a.mu.Unlock()
	if stopped {
		return nil
	}
	var out struct {
		StopReason string `json:"stopReason"`
	}
	if err := l.Call(ctx, "session/prompt", map[string]any{"sessionId": id, "prompt": blocks}, &out); err != nil {
		if errors.Is(err, acp.ErrClosed) {
			return errors.New("Antigravity ended before it answered. Send the message again") //nolint:staticcheck,revive // ST1005: a name
		}
		return plain(err)
	}
	switch out.StopReason {
	case "max_tokens":
		return errors.New("The answer grew longer than the model may write") //nolint:staticcheck,revive // ST1005: a sentence
	case "max_turn_requests":
		return errors.New("Antigravity stopped after its most steps for one message. Tell it to go on") //nolint:staticcheck,revive // ST1005: a name
	case "refusal":
		return errors.New("The model refused to answer") //nolint:staticcheck,revive // ST1005: a sentence
	}
	return nil
}

// ready opens the task's session in this agy, and gives it the model, how much
// it thinks and the mode that are chosen now.
func (a *Agent) ready(ctx context.Context, l *line, t *task) (id, recap string, err error) {
	t.opening.Lock()
	defer t.opening.Unlock()
	a.mu.Lock()
	id, m, mode, dir, open := t.Session, t.Model, "default", t.Location.Directory, l.open[t.Session]
	if t.Agent == "plan" {
		mode = "plan"
	}
	busy := t.running > 1 && open
	a.mu.Unlock()
	if busy {
		return id, "", nil // it reaches the agent at work as it is
	}
	if id != "" && !open {
		err := l.Call(ctx, "session/resume", map[string]any{"sessionId": id, "cwd": dir, "mcpServers": []any{}}, nil)
		if acp.IsCode(err, acp.CodeNoSession) {
			id, err = "", nil // the person cleaned them up, in Antigravity
		}
		if err != nil {
			return "", "", plain(err)
		}
	}
	if id == "" {
		s, err := a.newSession(ctx, l, dir)
		if err != nil {
			return "", "", err
		}
		id = s.ID
	}
	a.mu.Lock()
	if t.Session != id {
		delete(a.sessions, t.Session)
		recap = t.recap()
	}
	t.Session = id
	if !t.gone {
		a.sessions[id] = t
	}
	l.open[id] = true
	was := t.set
	a.save(t)
	a.mu.Unlock()

	if was.line != l || was.m != m {
		o, err := setOption(ctx, l, id, "model", m.ID)
		if err != nil {
			if acp.IsCode(err, -32602) {
				return "", "", fmt.Errorf("Antigravity doesn't offer %s now. Choose another model", m.ID) //nolint:staticcheck,revive // ST1005: a name
			}
			return "", "", plain(err)
		}
		think := o.thinking()
		if m.Variant != "" && slices.ContainsFunc(think.values(), func(c choice) bool { return c.Value == m.Variant }) {
			if _, err := setOption(ctx, l, id, think.ID, m.Variant); err != nil {
				return "", "", plain(err)
			}
		}
	}
	if was.line != l || was.mode != mode {
		if err := l.Call(ctx, "session/set_mode", map[string]string{"sessionId": id, "modeId": mode}, nil); err != nil {
			return "", "", plain(err)
		}
	}
	a.mu.Lock()
	t.set.line, t.set.m, t.set.mode = l, m, mode
	a.mu.Unlock()
	return id, recap, nil
}

// recap is the conversation so far, for a new session in its place. The last
// message is the one that goes with it.
func (t *task) recap() string {
	const most = 40000
	var b strings.Builder
	for _, m := range t.Messages[:max(len(t.Messages)-1, 0)] {
		text := m.Text
		for _, p := range m.Content {
			if p.Type == "text" {
				text += p.Text + "\n"
			}
		}
		if text = strings.TrimSpace(text); text != "" {
			fmt.Fprintf(&b, "%s: %s\n\n", map[string]string{"user": "The person", "assistant": "You"}[m.Type], text)
		}
	}
	all := b.String()
	if all == "" {
		return ""
	}
	if len(all) > most {
		all = "…" + strings.ToValidUTF8(all[len(all)-most:], "")
	}
	return "Our conversation so far, whose session is gone. The files are as you left them:\n\n" + all
}

// ended takes the end of one message's work.
func (a *Agent) ended(t *task, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil && t.problem == nil {
		t.problem = err
	}
	if t.running--; t.running == 0 {
		a.finish(t)
	}
}

// finish closes the turn; a.mu is held.
func (a *Agent) finish(t *task) {
	a.shut(t)
	var p *Problem
	switch {
	case t.stopped:
		p = &Problem{Type: "aborted", Message: "Stopped"}
		if t.at == nil && len(t.Messages) > 0 && t.Messages[len(t.Messages)-1].Type == "assistant" {
			p = nil // it had said all it had to
		}
		for _, c := range t.calls {
			if c.part.State.Status == "running" {
				a.over(t, c, "error", "Stopped")
			}
		}
		a.dismiss(t)
	case t.problem != nil:
		p = &Problem{Message: t.problem.Error()}
	case t.at == nil && len(t.Messages) > 0 && t.Messages[len(t.Messages)-1].Type == "user":
		// agy keeps why to itself.
		p = &Problem{Message: "Antigravity ended without an answer. You may have reached your plan's limit: /usage in agy shows it."}
	}
	if p != nil {
		a.message(t).Error = p
	}
	a.complete(t)
	switch {
	case t.stopped:
		a.tell(t, "session.execution.interrupted", map[string]any{})
	case p != nil:
		a.tell(t, "session.execution.failed", map[string]any{"error": p})
	default:
		a.tell(t, "session.execution.succeeded", map[string]any{})
	}
	t.stopped, t.problem, t.cancel, t.Time.Updated = false, nil, nil, now()
	a.save(t)
}

// patience is how long agy has to stop by itself.
const patience = 10 * time.Second

// Interrupt stops the agent.
func (a *Agent) Interrupt(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	if t.late != nil {
		t.late.Stop()
		t.late = nil
		t.stopped = true
		a.hush(t)
		a.finish(t)
		t.deaf = true
		return nil
	}
	if t.running == 0 || t.stopped {
		return nil
	}
	t.stopped = true
	cancel := t.cancel
	if !t.sent {
		cancel()
		return nil
	}
	a.dismiss(t)
	a.hush(t)
	time.AfterFunc(patience, func() {
		a.mu.Lock()
		if t.stopped {
			t.deaf = true // it didn't stop: what it still says isn't shown
		}
		a.mu.Unlock()
		cancel()
	})
	return nil
}

// hush tells agy to stop; a.mu is held.
func (a *Agent) hush(t *task) {
	if l := t.set.line; l != nil {
		id := t.Session
		go func() { _ = l.Notify("session/cancel", map[string]string{"sessionId": id}) }()
	}
}

// ---- what agy says meanwhile

type update struct {
	Kind       string          `json:"sessionUpdate"`
	MessageID  string          `json:"messageId"`
	Content    json.RawMessage `json:"content"`
	Title      *string         `json:"title"`
	Used       int64           `json:"used"`
	Size       int64           `json:"size"`
	ToolCallID string          `json:"toolCallId"`
	ToolKind   string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Locations  []struct {
		Path string `json:"path"`
	} `json:"locations"`
}

// told takes a notification of agy's.
func (a *Agent) told(method string, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    update `json:"update"`
	}
	if method != "session/update" || json.Unmarshal(params, &p) != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.sessions[p.SessionID]
	if t == nil || t.deaf {
		return
	}
	switch u := p.Update; u.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var c Text
		if json.Unmarshal(u.Content, &c) != nil || c.Text == "" {
			return
		}
		a.say(t, map[string]string{"agent_message_chunk": "text", "agent_thought_chunk": "reasoning"}[u.Kind], u.MessageID, c.Text)
	case "tool_call", "tool_call_update":
		a.tool(t, u)
	case "usage_update":
		if u.Used <= 0 {
			return
		}
		m := t.at
		if m == nil && len(t.Messages) > 0 && t.Messages[len(t.Messages)-1].Type == "assistant" {
			m = t.Messages[len(t.Messages)-1]
		}
		if m != nil {
			m.Tokens = &Tokens{Input: u.Used}
		}
		a.holds(t.Model.ID, u.Size)
	case "session_info_update":
		if u.Title != nil && *u.Title != "" && !t.Named {
			t.Title = oneLine(*u.Title, 80)
			a.tell(t, "session.renamed", map[string]any{"title": t.Title})
		}
	}
}

// holds remembers how much a model can hold, which agy only says while it works.
func (a *Agent) holds(model string, size int64) {
	k := a.remember()
	if i := slices.IndexFunc(k.Models, func(m listed) bool { return m.ID == model }); i >= 0 && size > 0 && k.Models[i].Context != size {
		k.Models[i].Context = size
		_ = a.keep() // it is said again the next time
	}
}

// awake notes that agy does something. Without a message of the person's it goes
// on by itself: a command it had left running has ended, say. Nothing says when
// that is over: a while without a word does.
func (a *Agent) awake(t *task) {
	switch {
	case t.running > 0:
	case t.late != nil:
		t.late.Reset(a.late)
	default:
		a.tell(t, "session.execution.started", map[string]any{})
		t.late = time.AfterFunc(a.late, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if t.late != nil && len(t.asks) == 0 {
				t.late = nil
				a.finish(t)
			}
		})
	}
}

// message is the agent's message being written.
func (a *Agent) message(t *task) *Message {
	if t.at == nil {
		model := t.Model
		t.began = now()
		t.at = &Message{ID: newID("msg_"), Type: "assistant", Agent: t.Agent, Model: &model, Time: span(t.began, 0)}
		t.Messages = append(t.Messages, t.at)
		a.tell(t, "session.step.started", map[string]any{"assistantMessageID": t.at.ID, "agent": t.Agent, "model": model})
	}
	return t.at
}

func (a *Agent) complete(t *task) {
	if t.at != nil {
		t.at.Time = span(t.began, now())
		a.tell(t, "session.step.ended", map[string]any{"assistantMessageID": t.at.ID})
		t.at = nil
	}
}

// ordinal is which text, or which reasoning, of the message p is.
func ordinal(m *Message, p *Part) int {
	n := 0
	for _, x := range m.Content {
		if x == p {
			break
		}
		if x.Type == p.Type {
			n++
		}
	}
	return n
}

func (a *Agent) say(t *task, kind, id, text string) {
	a.awake(t)
	m := a.message(t)
	if t.open != nil && (t.open.Type != kind || id != t.said) {
		a.shut(t)
	}
	if t.open == nil {
		t.open, t.said = &Part{Type: kind}, id
		m.Content = append(m.Content, t.open)
		a.tell(t, "session."+kind+".started", map[string]any{"assistantMessageID": m.ID, "ordinal": ordinal(m, t.open)})
	}
	t.open.Text += text
	a.tell(t, "session."+kind+".delta", map[string]any{"assistantMessageID": m.ID, "ordinal": ordinal(m, t.open), "delta": text})
}

// shut ends the text being written.
func (a *Agent) shut(t *task) {
	if t.open != nil && t.at != nil {
		a.tell(t, "session."+t.open.Type+".ended", map[string]any{"assistantMessageID": t.at.ID, "ordinal": ordinal(t.at, t.open), "text": t.open.Text})
	}
	t.open = nil
}

// forwarded is the id of a subagent's tool call: that agent's conversation goes
// before it. The task shows the subagent, not its every step.
var forwarded = regexp.MustCompile(`^([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}):.`)

// tool takes what agy says of a tool call, and gives what is known of it now.
func (a *Agent) tool(t *task, u update) *call {
	if m := forwarded.FindStringSubmatch(u.ToolCallID); u.ToolCallID == "" || (m != nil && m[1] != t.Session) {
		return nil
	}
	c, first := t.calls[u.ToolCallID], false
	if c == nil {
		if u.Title == nil && u.ToolKind == "" {
			return nil // the end of one from before the app started
		}
		first = true
		a.awake(t)
		a.shut(t)
		m := a.message(t)
		c = &call{message: m.ID, part: &Part{Type: "tool", ID: u.ToolCallID, State: &State{Status: "running"}}}
		if t.calls == nil {
			t.calls = map[string]*call{}
		}
		t.calls[u.ToolCallID] = c
		m.Content = append(m.Content, c.part)
	}
	c.merge(u)
	c.show(t.Location.Directory)
	if first {
		a.tell(t, "session.tool.input.started", map[string]any{"assistantMessageID": c.message, "id": c.part.ID, "name": c.part.Name})
	}
	switch u.Status {
	case "completed":
		a.over(t, c, "completed", "")
	case "failed":
		a.over(t, c, "error", c.why())
	default:
		if c.part.State.Status == "running" {
			a.tell(t, "session.tool.called", map[string]any{"assistantMessageID": c.message, "id": c.part.ID, "input": c.part.State.Input})
		}
	}
	return c
}

// over ends a tool call.
func (a *Agent) over(t *task, c *call, status, why string) {
	s := c.part.State
	s.Status = status
	data := map[string]any{"assistantMessageID": c.message, "id": c.part.ID, "content": s.Content}
	if status == "error" {
		s.Error, s.Metadata = &Problem{Message: why}, nil
		data["error"] = s.Error
		a.tell(t, "session.tool.failed", data)
	} else {
		data["metadata"] = s.Metadata
		a.tell(t, "session.tool.success", data)
	}
	if t.running == 0 || time.Since(t.savedAt) > 5*time.Second {
		t.savedAt = time.Now()
		a.save(t)
	}
}
