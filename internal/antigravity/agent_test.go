package antigravity

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// agy is a pretend Antigravity: it answers as agy 1.6.6 does, and a prompt runs
// the script the test gives it.
type agy struct {
	t       *testing.T
	mu      sync.Mutex
	out     io.Writer
	version string
	signed  bool
	calls   []string // method and what matters of its parameters
	known   map[string]bool
	n       int
	prompt  func(p *turn)
	answers map[string]chan json.RawMessage
	cancel  chan struct{}
	starts  int
}

type turn struct {
	*agy
	session string
	text    string
	blocks  []map[string]any
}

type duplex struct {
	io.Reader
	io.WriteCloser
}

func newAgy(t *testing.T) *agy {
	return &agy{t: t, version: "1.6.6", signed: true, known: map[string]bool{}, answers: map[string]chan json.RawMessage{}, cancel: make(chan struct{}, 8)}
}

func (g *agy) start() (io.ReadWriteCloser, error) {
	fromApp, toAgy := io.Pipe()
	fromAgy, toApp := io.Pipe()
	g.mu.Lock()
	g.out = toApp
	g.starts++
	g.mu.Unlock()
	go func() {
		defer toApp.Close()
		sc := bufio.NewScanner(fromApp)
		sc.Buffer(nil, 1<<24)
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage
				Method string
				Params json.RawMessage
				Result json.RawMessage
			}
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				g.t.Errorf("sent %s", sc.Bytes())
				continue
			}
			if m.Method == "" {
				g.mu.Lock()
				ch := g.answers[string(m.ID)]
				g.mu.Unlock()
				ch <- slices.Clone(m.Result)
				continue
			}
			g.take(m.ID, m.Method, slices.Clone(m.Params))
		}
	}()
	return duplex{fromAgy, toAgy}, nil
}

func (g *agy) write(format string, args ...any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fmt.Fprintf(g.out, format+"\n", args...)
}

const models = `{"id":"model","type":"select","currentValue":"gemini-3.8-pro","options":[{"group":"g","name":"Google","options":[{"value":"gemini-3.8-pro","name":"Gemini 3.8 Pro"},{"value":"gemini-3.8-flash","name":"Gemini 3.8 Flash"}]},{"value":"claude-sonnet","name":"Claude Sonnet"}]}`

func (g *agy) take(id json.RawMessage, method string, params json.RawMessage) {
	var p struct {
		SessionID, Cwd, ConfigID, Value, ModeID string
		Prompt                                  []map[string]any
	}
	_ = json.Unmarshal(params, &p)
	note := method
	for _, s := range []string{p.SessionID, p.ConfigID, p.Value, p.ModeID} {
		if s != "" {
			note += " " + s
		}
	}
	g.mu.Lock()
	g.calls = append(g.calls, note)
	signed, known := g.signed, g.known[p.SessionID]
	g.mu.Unlock()
	fail := func(code int, msg string) {
		g.write(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%q}}`, id, code, msg)
	}
	give := func(result string) { g.write(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result) }
	switch method {
	case "initialize":
		if !strings.Contains(string(params), `"name":"vramless"`) {
			g.t.Errorf("it doesn't say who it is: %s", params)
		}
		give(`{"protocolVersion":1,"agentInfo":{"name":"Antigravity ACP Server","version":"` + g.version + `"}}`)
	case "session/new":
		if !signed {
			fail(-32000, "Authentication required")
			return
		}
		g.mu.Lock()
		g.n++
		s := fmt.Sprintf("s%d", g.n)
		g.known[s] = true
		g.mu.Unlock()
		give(`{"sessionId":"` + s + `","configOptions":[` + models + `]}`)
	case "session/resume":
		if !known {
			fail(-32002, "Session not found: "+p.SessionID)
			return
		}
		give(`{}`)
	case "session/set_config_option":
		think := ""
		if p.Value != "claude-sonnet" {
			think = `,{"id":"thought_level","category":"thought_level","type":"select","currentValue":"medium","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}`
		}
		if p.Value == "gone" {
			fail(-32602, "unknown model")
			return
		}
		give(`{"configOptions":[` + models + think + `]}`)
	case "session/set_mode":
		give(`{}`)
	case "session/cancel":
		g.cancel <- struct{}{}
	case "session/prompt":
		one := &turn{agy: g, session: p.SessionID, blocks: p.Prompt}
		for _, b := range p.Prompt {
			if s, ok := b["text"].(string); ok {
				one.text += s
			}
		}
		go func() {
			g.prompt(one)
			give(`{"stopReason":"end_turn"}`)
		}()
	case "session/close":
	default:
		g.t.Errorf("agy doesn't know %s", method)
		fail(-32601, "Method not found")
	}
}

func (p *turn) update(json string) {
	p.write(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":%s}}`, p.session, json)
}

func (p *turn) says(text string) {
	p.update(fmt.Sprintf(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%q}}`, text))
}

// asks for a permission, and gives what was chosen.
func (p *turn) asks(call string) string {
	p.mu.Lock()
	id := fmt.Sprintf("%d", 100+len(p.answers))
	ch := make(chan json.RawMessage, 1)
	p.answers[id] = ch
	p.mu.Unlock()
	p.write(`{"jsonrpc":"2.0","id":%s,"method":"session/request_permission","params":{"sessionId":%q,"toolCall":%s,"options":[{"optionId":"always-this","name":"Allow Always","kind":"allow_always"},{"optionId":"yes","name":"Allow","kind":"allow_once"},{"optionId":"no","name":"Deny","kind":"reject_once"}]}}`, id, p.session, call)
	var out struct {
		Outcome struct{ Outcome, OptionID string }
	}
	_ = json.Unmarshal(<-ch, &out)
	return strings.TrimSpace(out.Outcome.Outcome + " " + out.Outcome.OptionID)
}

func (g *agy) heard() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls)
}

// ---- the app's side

type fixture struct {
	*Agent
	t      *testing.T
	agy    *agy
	folder string
	events <-chan []byte
	seen   []event
}

type event struct {
	Type string
	Data map[string]any
}

func begin(t *testing.T) *fixture {
	t.Helper()
	g := newAgy(t)
	f := &fixture{t: t, agy: g, folder: t.TempDir()}
	f.Agent = New(Options{Dir: filepath.Join(t.TempDir(), "antigravity"), Version: "v0.8.0", Start: g.start})
	f.late = 50 * time.Millisecond
	t.Cleanup(f.Close)
	f.events, _ = f.Listen()
	return f
}

func rules(shell, edit string) []Rule {
	return []Rule{{"shell", "*", shell}, {"edit", "*", edit}, {"question", "*", "deny"}}
}

func (f *fixture) task(r []Rule) Task {
	f.t.Helper()
	task, err := f.Create(Draft{Location: Location{f.folder}, Model: ModelRef{Provider, "gemini-3.8-pro", "high"}, Permissions: r, Metadata: json.RawMessage(`{"vramless":{}}`)})
	if err != nil {
		f.t.Fatal(err)
	}
	return task
}

func (f *fixture) send(id, text string) {
	f.t.Helper()
	if err := f.Prompt(id, Prompt{Text: text}); err != nil {
		f.t.Fatal(err)
	}
}

// until reads the events up to the first of a type.
func (f *fixture) until(kind string) event {
	f.t.Helper()
	for {
		select {
		case raw := <-f.events:
			var e event
			if err := json.Unmarshal(raw, &e); err != nil {
				f.t.Fatal(err)
			}
			f.seen = append(f.seen, e)
			if e.Type == kind {
				return e
			}
		case <-time.After(10 * time.Second):
			f.t.Fatalf("no %s; there were %v", kind, f.kinds())
		}
	}
}

func (f *fixture) kinds() []string {
	var out []string
	for _, e := range f.seen {
		out = append(out, strings.TrimPrefix(e.Type, "session."))
	}
	return out
}

func (f *fixture) messages(id string) []*Message {
	f.t.Helper()
	raw, err := f.Messages(id, 200)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []*Message
	if err := json.Unmarshal(raw, &out); err != nil {
		f.t.Fatal(err)
	}
	slices.Reverse(out)
	return out
}

func TestConnect(t *testing.T) {
	f := begin(t)
	if f.Connected() || len(f.Models()) != 0 {
		t.Fatal("it is connected before anyone did")
	}
	f.agy.signed = false
	if err := f.Connect(t.Context()); !errors.Is(err, errSignIn) {
		t.Fatalf("without a sign-in: %v", err)
	}
	if f.agy.starts != 2 {
		t.Errorf("agy was started %d times: one that ran before the sign-in must make room", f.agy.starts)
	}
	f.agy.signed = true
	if err := f.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := f.Models()
	if len(m) != 3 || m[1].Name != "Gemini 3.8 Flash" || m[1].Provider != "antigravity" || len(m[1].Variants) != 2 || len(m[2].Variants) != 0 {
		t.Errorf("the models: %+v", m)
	}
	for _, c := range f.agy.heard() {
		if strings.HasPrefix(c, "session/prompt") {
			t.Error("connecting sent a message to a model")
		}
	}
	again := New(Options{Dir: f.dir})
	if !again.Connected() || len(again.Models()) != 3 || again.Stale() {
		t.Error("the next run of the app doesn't know them")
	}
	if err := f.Disconnect(); err != nil || f.Connected() || len(f.Models()) != 0 || New(Options{Dir: f.dir}).Connected() {
		t.Errorf("it is still connected (%v)", err)
	}
}

func TestAnOldAgyIsRefused(t *testing.T) {
	f := begin(t)
	f.agy.version = "1.5.29"
	if err := f.Connect(t.Context()); !errors.Is(err, ErrOld) {
		t.Errorf("got %v", err)
	}
	for v, old := range map[string]bool{"1.6.0": true, "agy_acp_server_1.6.1": false, "2.0.0": false, "": false} {
		if tooOld(v) != old {
			t.Errorf("tooOld(%q) = %v", v, !old)
		}
	}
}

func TestATask(t *testing.T) {
	f := begin(t)
	file := filepath.Join(f.folder, "a.go")
	if err := os.WriteFile(file, []byte("package a\n\n// one\n// two\nvar x = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, _ := json.Marshal(file)
	f.agy.prompt = func(p *turn) {
		p.update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"I look at the file."}}`)
		p.says("I'll ")
		p.says("change it.")
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Running view_file","kind":"read","status":"in_progress","rawInput":{"AbsolutePath":` + string(path) + `}}`)
		p.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"package a"}}]}`)
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"12345678-1234-1234-1234-123456789012:c9","title":"Running view_file","kind":"read"}`)
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"c2","title":"Edit a.go","kind":"edit","status":"pending","content":[{"type":"diff","path":` + string(path) + `,"oldText":"var x = 1","newText":"var x = 2"}]}`)
		p.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c2","status":"completed"}`)
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"c3","title":"run_command","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"go test","Cwd":` + string(path) + `}}`)
		p.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c3","status":"completed","rawOutput":{"combinedOutput":"FAIL\n","exitCode":1}}`)
		p.update(`{"sessionUpdate":"session_info_update","title":"Change x"}`)
		p.says("Done.")
		p.update(`{"sessionUpdate":"usage_update","used":1200,"size":1000000}`)
	}
	if err := f.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	task := f.task(rules("ask", "allow"))
	if !Mine(task.ID) || Mine("ses_1") {
		t.Errorf("the id is %s", task.ID)
	}
	if err := f.Note(task.ID, "You are in your own copy."); err != nil {
		t.Fatal(err)
	}
	f.send(task.ID, "Set x to 2\nplease")
	f.until("session.execution.succeeded")
	want := "inbox.enqueued renamed execution.started step.started reasoning.started reasoning.delta reasoning.ended text.started text.delta text.delta text.ended tool.input.started tool.called tool.success tool.input.started tool.called tool.success tool.input.started tool.called tool.success renamed text.started text.delta text.ended step.ended execution.succeeded"
	if got := strings.Join(f.kinds(), " "); got != want {
		t.Errorf("the events:\n got %s\nwant %s", got, want)
	}
	ms := f.messages(task.ID)
	if len(ms) != 2 || ms[0].Text != "Set x to 2\nplease" || ms[1].Tokens.Input != 1200 || ms[1].Model.ID != "gemini-3.8-pro" {
		t.Fatalf("the messages: %+v", ms)
	}
	var names []string
	for _, p := range ms[1].Content {
		names = append(names, p.Type+p.Name)
	}
	if got := strings.Join(names, " "); got != "reasoning text toolread tooledit toolshell text" {
		t.Errorf("the content: %s", got)
	}
	edit := ms[1].Content[3].State.Metadata["files"].([]any)[0].(map[string]any)
	if edit["patch"] != "--- "+file+"\n+++ "+file+"\n@@ -5,1 +5,1 @@\n-var x = 1\n+var x = 2\n" || edit["additions"] != 1.0 || edit["deletions"] != 1.0 {
		t.Errorf("the edit: %v", edit)
	}
	if s := ms[1].Content[4].State; s.Input["command"] != "go test" || s.Metadata["exit"] != 1.0 || s.Content[0].Text != "FAIL\n" {
		t.Errorf("the command: %+v", s)
	}
	if now, _ := f.Get(task.ID); now.Title != "Change x" {
		t.Errorf("the title is %q", now.Title)
	}
	calls := f.agy.heard()
	calls = calls[slices.Index(calls, "session/close s1")+1:]
	if got := strings.Join(calls, ", "); got != "session/new, session/set_config_option s2 model gemini-3.8-pro, session/set_config_option s2 thought_level high, session/set_mode s2 default, session/prompt s2" {
		t.Errorf("agy was asked %s", got)
	}
	if m := f.Models(); m[0].Limit == nil || m[0].Limit.Context != 1000000 {
		t.Error("how much the model holds isn't remembered")
	}

	// The next run of the app goes on with the same conversation.
	f.Close()
	next := &fixture{t: t, agy: f.agy, folder: f.folder}
	next.Agent = New(Options{Dir: f.dir, Start: f.agy.start})
	defer next.Close()
	next.events, _ = next.Listen()
	if l := next.List(false); len(l) != 1 || l[0].ID != task.ID || len(next.List(true)) != 0 {
		t.Fatalf("the tasks: %+v", l)
	}
	f.agy.prompt = func(p *turn) {
		p.says("Yes.")
		f.agy.mu.Lock()
		f.agy.calls = append(f.agy.calls, p.text)
		f.agy.mu.Unlock()
	}
	next.send(task.ID, "Really?")
	next.until("session.execution.succeeded")
	if calls = f.agy.heard(); !slices.Contains(calls, "session/resume s2") || calls[len(calls)-1] != "Really?" {
		t.Errorf("agy was asked %q", calls)
	}
	// And when Antigravity has forgotten it, it is told.
	f.agy.mu.Lock()
	f.agy.known = map[string]bool{}
	f.agy.mu.Unlock()
	next.Close()
	last := &fixture{t: t, agy: f.agy, folder: f.folder}
	last.Agent = New(Options{Dir: f.dir, Start: f.agy.start})
	defer last.Close()
	last.events, _ = last.Listen()
	last.send(task.ID, "Go on")
	last.until("session.execution.succeeded")
	if calls = f.agy.heard(); !strings.Contains(calls[len(calls)-1], "The person: Set x to 2") || !strings.HasSuffix(calls[len(calls)-1], "Go on") {
		t.Errorf("agy was told %q", calls[len(calls)-1])
	}
}

func TestPermissions(t *testing.T) {
	outside, _ := json.Marshal(filepath.Join(t.TempDir(), "b.go"))
	shell := `{"toolCallId":"c1","title":"Run command?","kind":"execute","rawInput":{"CommandLine":"npm test"}}`
	edit := func(f *fixture) string {
		in, _ := json.Marshal(filepath.Join(f.folder, "a.go"))
		return `{"toolCallId":"c2","title":"Edit","kind":"edit","rawInput":{"TargetFile":` + string(in) + `}}`
	}
	away := func(*fixture) string {
		return `{"toolCallId":"c3","title":"Edit","kind":"edit","rawInput":{"TargetFile":` + string(outside) + `}}`
	}
	for name, c := range map[string]struct {
		rules []Rule
		agent string
		call  func(*fixture) string
		asks  string // the action the person is asked about; empty: none
	}{
		"a command, asked":          {rules("ask", "allow"), "build", func(*fixture) string { return shell }, "shell"},
		"a command, allowed":        {rules("allow", "allow"), "build", func(*fixture) string { return shell }, ""},
		"an edit, asked":            {rules("ask", "ask"), "build", edit, "edit"},
		"an edit, allowed":          {rules("ask", "allow"), "build", edit, ""},
		"an edit in Plan":           {rules("allow", "allow"), "plan", edit, "edit"},
		"an edit elsewhere":         {rules("ask", "allow"), "build", away, "edit"},
		"an edit elsewhere, full":   {rules("allow", "allow"), "build", away, ""},
		"something unknown":         {rules("ask", "allow"), "build", func(*fixture) string { return `{"toolCallId":"c4","title":"Run do_it?"}` }, "tool"},
		"something unknown, full":   {rules("allow", "allow"), "build", func(*fixture) string { return `{"toolCallId":"c4","title":"Run do_it?"}` }, ""},
		"no rules":                  {nil, "build", edit, "edit"},
		"a command without a name":  {[]Rule{{"shell", "*", "allow"}, {"edit", "*", "ask"}}, "build", func(*fixture) string { return `{"toolCallId":"c5","title":"Run command?","kind":"execute"}` }, "shell"},
		"a file that is read, full": {rules("allow", "allow"), "build", func(*fixture) string { return `{"toolCallId":"c6","title":"Read","kind":"read"}` }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := begin(t)
			got := make(chan string, 1)
			f.agy.prompt = func(p *turn) { got <- p.asks(c.call(f)); p.says("ok") }
			task := f.task(c.rules)
			if err := f.SetAgent(task.ID, c.agent); err != nil {
				t.Fatal(err)
			}
			f.send(task.ID, "go")
			if c.asks != "" {
				e := f.until("permission.asked")
				if e.Data["action"] != c.asks || e.Data["sessionID"] != task.ID {
					t.Errorf("asked %v", e.Data)
				}
				if err := f.Reply(task.ID, e.Data["id"].(string), "reject"); err != nil {
					t.Fatal(err)
				}
			}
			want := "selected yes"
			if c.asks != "" {
				want = "selected no"
			}
			if g := <-got; g != want {
				t.Errorf("answered %q", g)
			}
			f.until("session.execution.succeeded")
			if c.asks == "" && slices.Contains(f.kinds(), "permission.asked") {
				t.Error("the person was asked")
			}
		})
	}
}

func TestAlwaysIsForThisCommandInThisTask(t *testing.T) {
	f := begin(t)
	got := make(chan string, 3)
	f.agy.prompt = func(p *turn) {
		for i, command := range []string{"npm test", "npm test", "npm test; rm -rf ."} {
			got <- p.asks(fmt.Sprintf(`{"toolCallId":"c%d","title":"Run command?","kind":"execute","rawInput":{"CommandLine":%q}}`, i, command))
		}
		p.says("ok")
	}
	task := f.task(rules("ask", "allow"))
	f.send(task.ID, "test it")
	e := f.until("permission.asked")
	if e.Data["scope"] != "task" || fmt.Sprint(e.Data["save"]) != "[npm test]" || e.Data["source"].(map[string]any)["id"] != "c0" {
		t.Errorf("asked %v", e.Data)
	}
	if a := f.Asks(); len(a) != 1 || a[0].ID != e.Data["id"] {
		t.Errorf("the questions: %+v", a)
	}
	if err := f.Reply(task.ID, e.Data["id"].(string), "maybe"); err == nil {
		t.Error("any word is an answer")
	}
	if err := f.Reply(task.ID, e.Data["id"].(string), "always"); err != nil {
		t.Fatal(err)
	}
	e = f.until("permission.asked")
	if fmt.Sprint(e.Data["resources"]) != "[npm test; rm -rf .]" {
		t.Errorf("asked %v", e.Data)
	}
	if err := f.Reply(task.ID, e.Data["id"].(string), "once"); err != nil {
		t.Fatal(err)
	}
	f.until("session.execution.succeeded")
	for range 3 { // agy's own "always" is for every place it works in: it is never chosen
		if g := <-got; g != "selected yes" {
			t.Errorf("answered %q", g)
		}
	}
}

func TestAQuestion(t *testing.T) {
	f := begin(t)
	got := make(chan string, 1)
	f.agy.prompt = func(p *turn) {
		got <- p.asks(`{"toolCallId":"interaction_1","title":"Which one?"}`)
		p.says("ok")
	}
	task := f.task(rules("allow", "allow")) // full access doesn't answer for the person
	f.send(task.ID, "choose")
	e := f.until("permission.asked")
	if e.Data["action"] != "question" || len(e.Data["choices"].([]any)) != 3 {
		t.Errorf("asked %v", e.Data)
	}
	if err := f.Reply(task.ID, e.Data["id"].(string), "always-this"); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != "selected always-this" {
		t.Errorf("answered %q", g)
	}
}

func TestStop(t *testing.T) {
	f := begin(t)
	got := make(chan string, 1)
	f.agy.prompt = func(p *turn) {
		p.says("I start.")
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"run_command","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"sleep 100"}}`)
		got <- p.asks(`{"toolCallId":"c2","title":"Run command?","kind":"execute","rawInput":{"CommandLine":"ls"}}`)
		<-f.agy.cancel
	}
	task := f.task(rules("ask", "allow"))
	f.send(task.ID, "go")
	f.until("permission.asked")
	if err := f.Interrupt(task.ID); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != "cancelled" {
		t.Errorf("answered %q", g)
	}
	f.until("session.execution.interrupted")
	ms := f.messages(task.ID)
	last := ms[len(ms)-1]
	if last.Error == nil || last.Error.Type != "aborted" || last.Content[1].State.Status != "error" || len(f.Asks()) != 0 || len(f.Active()) != 0 {
		t.Errorf("after the stop: %+v", last)
	}
	f.agy.prompt = func(p *turn) { p.says("Yes.") }
	f.send(task.ID, "Still there?")
	f.until("session.execution.succeeded")
}

func TestAMessageWhileItWorks(t *testing.T) {
	f := begin(t)
	second := make(chan struct{})
	f.agy.prompt = func(p *turn) {
		if p.text == "second" {
			p.says("I do both.")
			close(second)
			return
		}
		p.says("I do the first.")
		<-second
	}
	task := f.task(nil)
	f.send(task.ID, "first")
	f.until("session.text.delta")
	f.send(task.ID, "second")
	f.until("session.execution.succeeded")
	var order []string
	for _, m := range f.messages(task.ID) {
		order = append(order, m.Type)
	}
	if got := strings.Join(order, " "); got != "user assistant user assistant" {
		t.Errorf("the messages: %s", got)
	}
	if n := strings.Count(strings.Join(f.kinds(), " "), "execution."); n != 2 {
		t.Errorf("%d starts and ends for one stretch of work", n)
	}
}

func TestItGoesOnByItself(t *testing.T) {
	f := begin(t)
	f.agy.prompt = func(p *turn) {
		p.update(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"run_command","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"make"}}`)
		p.says("It runs in the background.")
		go func() {
			time.Sleep(20 * time.Millisecond)
			p.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed","rawOutput":{"exitCode":0}}`)
			p.says("It is done.")
		}()
	}
	task := f.task(nil)
	f.send(task.ID, "build")
	f.until("session.execution.succeeded")
	f.until("session.execution.started")
	f.until("session.execution.succeeded")
	ms := f.messages(task.ID)
	if len(ms) != 3 || ms[2].Content[0].Text != "It is done." || ms[1].Content[0].State.Status != "completed" {
		t.Errorf("the messages: %d", len(ms))
	}
}

func TestWhatGoesWrong(t *testing.T) {
	t.Run("nothing is said", func(t *testing.T) {
		f := begin(t)
		f.agy.prompt = func(*turn) {}
		task := f.task(nil)
		f.send(task.ID, "go")
		e := f.until("session.execution.failed")
		if !strings.Contains(fmt.Sprint(e.Data["error"]), "plan's limit") || f.messages(task.ID)[1].Error == nil {
			t.Errorf("it says %v", e.Data)
		}
	})
	t.Run("no sign-in", func(t *testing.T) {
		f := begin(t)
		f.agy.signed = false
		f.send(f.task(nil).ID, "go")
		if e := f.until("session.execution.failed"); !strings.Contains(fmt.Sprint(e.Data["error"]), "Connect Google again") {
			t.Errorf("it says %v", e.Data)
		}
	})
	t.Run("a model that is gone", func(t *testing.T) {
		f := begin(t)
		task := f.task(nil)
		if err := f.SetModel(task.ID, ModelRef{Provider: Provider, ID: "gone"}); err != nil {
			t.Fatal(err)
		}
		f.send(task.ID, "go")
		if e := f.until("session.execution.failed"); !strings.Contains(fmt.Sprint(e.Data["error"]), "Choose another model") {
			t.Errorf("it says %v", e.Data)
		}
	})
	t.Run("agy ends", func(t *testing.T) {
		f := begin(t)
		f.agy.prompt = func(p *turn) { p.says("I"); _ = f.agy.out.(io.Closer).Close(); select {} }
		task := f.task(nil)
		f.send(task.ID, "go")
		if e := f.until("session.execution.failed"); !strings.Contains(fmt.Sprint(e.Data["error"]), "Send the message again") {
			t.Errorf("it says %v", e.Data)
		}
		f.agy.prompt = func(p *turn) { p.says("Here again.") }
		f.send(task.ID, "go")
		f.until("session.execution.succeeded")
	})
	t.Run("a message that can't go", func(t *testing.T) {
		f := begin(t)
		task := f.task(nil)
		for _, in := range []Prompt{{}, {Text: "a", Files: []File{{URI: "file:///nowhere/at/all", Name: "all"}}}, {Text: "a", Files: []File{{URI: "https://example.com/a.png"}}}, {Text: "a", Skills: []struct{ ID string }{{"tidy"}}}} {
			var r *Refused
			if err := f.Prompt(task.ID, in); !errors.As(err, &r) || r.Status != 400 {
				t.Errorf("%+v: %v", in, err)
			}
		}
		if err := f.Prompt("agy_none", Prompt{Text: "a"}); err == nil {
			t.Error("a task that isn't there takes a message")
		}
		if err := f.SetModel(task.ID, ModelRef{Provider: "vramless", ID: "x"}); !errors.Is(err, ErrOther) {
			t.Errorf("another agent's model: %v", err)
		}
	})
}

func TestFilesGoAlong(t *testing.T) {
	f := begin(t)
	path := filepath.Join(f.folder, "a b.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	uri := "file:///" + strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(path), " ", "%20"), "/")
	got := make(chan []map[string]any, 1)
	f.agy.prompt = func(p *turn) { got <- p.blocks; p.says("ok") }
	task := f.task(nil)
	if err := f.Prompt(task.ID, Prompt{Text: "look", Files: []File{{URI: uri, Name: "a b.txt", Mention: json.RawMessage(`{"text":"@a b.txt"}`)}, {URI: "data:image/png;base64,AAAA", Name: "p.png"}}}); err != nil {
		t.Fatal(err)
	}
	b := <-got
	if len(b) != 3 || b[1]["type"] != "resource_link" || b[1]["uri"] != uri || b[2]["type"] != "image" || b[2]["mimeType"] != "image/png" || b[2]["data"] != "AAAA" {
		t.Errorf("sent %v", b)
	}
	f.until("session.execution.succeeded")
	if m := f.messages(task.ID)[0]; m.Files[1].Mime != "image/png" || len(m.Files[0].Mention) == 0 {
		t.Errorf("kept %+v", m.Files)
	}
}

func TestATaskIsKept(t *testing.T) {
	f := begin(t)
	f.agy.prompt = func(p *turn) { p.says("ok") }
	task := f.task(nil)
	yes, title := true, "Mine"
	got, err := f.Patch(task.ID, Change{Archived: &yes, Title: &title, Metadata: json.RawMessage(`{"a":1}`), Permissions: rules("allow", "allow")})
	if err != nil || got.Time.Archived == 0 || got.Title != "Mine" || string(got.Metadata) != `{"a":1}` || len(got.Permissions) != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(f.List(true)) != 1 || len(f.List(false)) != 0 {
		t.Error("it isn't settled")
	}
	if err := os.WriteFile(filepath.Join(f.dir, "agy_00.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	next := New(Options{Dir: f.dir})
	if l := next.List(true); len(l) != 1 || l[0].Title != "Mine" {
		t.Errorf("the next run has %+v", l)
	}
	if err := f.Delete(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(task.ID); err == nil || len(New(Options{Dir: f.dir}).List(true)) != 0 {
		t.Error("it is still there")
	}
	if _, err := f.Create(Draft{Location: Location{filepath.Join(f.folder, "none")}}); err == nil {
		t.Error("a task works in a folder that isn't there")
	}
}

func TestASlowListenerReadsAgain(t *testing.T) {
	f := begin(t)
	f.mu.Lock()
	tk := &task{}
	for range 5000 {
		f.tell(tk, "session.text.delta", map[string]any{})
	}
	f.mu.Unlock()
	n := 0
	for range f.events {
		n++
	}
	if n != 4096 {
		t.Errorf("%d events", n)
	}
}

func TestDiff(t *testing.T) {
	const before = "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n"
	for name, c := range map[string]struct {
		before, after string
		first         int
		isNew         bool
		add, del      int
		patch         string
	}{
		"a new file":    {"", "x\ny\n", 1, true, 2, 0, "@@ -0,0 +1,2 @@\n+x\n+y\n"},
		"emptied":       {"x\n", "", 1, false, 0, 1, "@@ -1,1 +0,0 @@\n-x\n"},
		"one line":      {before, strings.Replace(before, "e\n", "E\n", 1), 1, false, 1, 1, "@@ -2,7 +2,7 @@\n b\n c\n d\n-e\n+E\n f\n g\n h\n"},
		"two places":    {before, "A\n" + before[2:len(before)-2] + "L\n", 10, false, 2, 2, "@@ -10,4 +10,4 @@\n-a\n+A\n b\n c\n d\n@@ -18,4 +18,4 @@\n i\n j\n k\n-l\n+L\n"},
		"one more line": {"a\nb\n", "a\nx\nb\n", 1, false, 1, 0, "@@ -1,2 +1,3 @@\n a\n+x\n b\n"},
		"nothing":       {"a\n", "a\r\n", 1, false, 0, 0, ""},
	} {
		got := diff("f", c.before, c.after, c.first, c.isNew)
		if got.Patch != "--- f\n+++ f\n"+c.patch || got.Additions != c.add || got.Deletions != c.del {
			t.Errorf("%s: +%d -%d\n%s", name, got.Additions, got.Deletions, got.Patch)
		}
	}
	long := strings.Repeat("a\n", 3000)
	if got := diff("f", long, strings.Repeat("b\n", 3000), 1, false); got.Additions != 3000 || got.Deletions != 3000 {
		t.Errorf("a large one: +%d -%d", got.Additions, got.Deletions)
	}
}

func TestClosingSavesWhatWasAtWork(t *testing.T) {
	f := begin(t)
	hold := make(chan struct{})
	defer close(hold)
	f.agy.prompt = func(p *turn) {
		p.says("I begin.")
		<-hold
	}
	task := f.task(rules("ask", "allow"))
	f.send(task.ID, "Go")
	f.until("session.text.started")
	f.Close()
	if n := len(f.Active()); n != 0 {
		t.Errorf("%d tasks are at work after the end", n)
	}
	data, err := os.ReadFile(filepath.Join(f.dir, task.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Messages []*Message }
	if err := json.Unmarshal(data, &saved); err != nil || len(saved.Messages) != 2 || saved.Messages[1].Error == nil || saved.Messages[1].Content[0].Text != "I begin." {
		t.Errorf("%v: it saved %s", err, data)
	}
}
