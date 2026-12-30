package antigravity

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// call is a tool call, as agy tells of it piece by piece.
type call struct {
	message string // the id of the message it is in
	part    *Part
	title   string
	kind    string
	path    string
	input   map[string]any
	output  json.RawMessage
	content []piece
}

type piece struct {
	Type    string  `json:"type"` // content or diff
	Content Text    `json:"content"`
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

func (c *call) merge(u update) {
	if u.Title != nil && *u.Title != "" {
		c.title = *u.Title
	}
	if u.ToolKind != "" {
		c.kind = u.ToolKind
	}
	if len(u.Locations) > 0 {
		c.path = u.Locations[0].Path
	}
	var in map[string]any
	if json.Unmarshal(u.RawInput, &in) == nil && len(in) > 0 {
		c.input = in
	}
	if len(u.RawOutput) > 0 && string(u.RawOutput) != "null" {
		c.output = u.RawOutput
	}
	var all []json.RawMessage
	if json.Unmarshal(u.Content, &all) == nil && len(all) > 0 {
		c.content = nil
		for _, one := range all {
			var p piece
			if json.Unmarshal(one, &p) == nil {
				c.content = append(c.content, p)
			}
		}
	}
}

// pick is the first of these that has words in it.
func pick(from map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := from[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

var (
	running  = regexp.MustCompile(`^Run(?:ning)? (.+?)\??$`)
	subagent = regexp.MustCompile(`^Run(?:ning)? (?:start|invoke)_subagent\??$`)
)

// mostText is how much of a tool's output is kept: its end.
const mostText = 200_000

func (c *call) text() string {
	var out []string
	for _, p := range c.content {
		if p.Type == "content" && p.Content.Text != "" {
			out = append(out, p.Content.Text)
		}
	}
	return strings.Join(out, "\n")
}

// show writes the call as opencode has its own: the name of its tool, what it
// was asked and what it gave.
func (c *call) show(dir string) {
	s := c.part.State
	text := c.text()
	command := pick(c.input, "CommandLine", "command_line", "commandLine", "command")
	path := pick(c.input, "TargetFile", "AbsolutePath", "target_file", "absolute_path", "DirectoryPath", "File", "Path", "path")
	if path == "" {
		path = c.path
	}
	s.Input, s.Metadata = map[string]any{}, nil
	switch {
	case c.kind == "execute" || (c.kind == "" && command != ""):
		c.part.Name = "shell"
		if command == "" {
			command = c.title
		}
		s.Input["command"] = command
		if at := pick(c.input, "Cwd", "WorkingDirectory", "cwd", "working_dir", "workingDir"); at != "" {
			s.Input["workdir"] = at
		}
		if why := pick(c.input, "Description", "description"); why != "" {
			s.Input["description"] = why
		}
		var out map[string]any
		if json.Unmarshal(c.output, &out) == nil {
			if all := pick(out, "combinedOutput", "combined_output", "formatted_output"); all != "" {
				text = all
			}
			for _, k := range []string{"exitCode", "exit_code"} {
				if code, ok := out[k].(float64); ok {
					s.Metadata = map[string]any{"exit": int(code)}
				}
			}
		}
	case c.kind == "edit" || c.kind == "move":
		c.part.Name = "edit"
		files := []change{}
		for _, p := range c.content {
			if p.Type != "diff" {
				continue
			}
			if path == "" {
				path = p.Path
			}
			files = append(files, p.change())
		}
		if len(files) > 0 {
			s.Metadata = map[string]any{"files": files}
		}
		s.Input["path"] = path
	case c.kind == "delete":
		c.part.Name = "delete"
		s.Input["path"] = path
	case c.kind == "read":
		c.part.Name = "read"
		s.Input["path"] = path
		if text != "" {
			text = path + "\n" + text // opencode names the file first, and the interface leaves that out
		}
	case c.kind == "search":
		c.part.Name = "search"
		s.Input["pattern"] = pick(c.input, "Query", "query", "Pattern", "pattern", "SearchPattern")
	case c.kind == "fetch":
		if at := pick(c.input, "Url", "URL", "url"); at != "" {
			c.part.Name, s.Input["url"] = "webfetch", at
		} else {
			c.part.Name, s.Input["query"] = "websearch", pick(c.input, "Query", "query")
		}
	case subagent.MatchString(c.title):
		c.part.Name = "subagent"
		s.Input["description"] = oneLine(pick(c.input, "Description", "description", "Name", "name", "Task", "task", "Prompt", "prompt"), 80)
		s.Input["prompt"] = pick(c.input, "Prompt", "prompt", "Task", "task")
	default:
		c.part.Name = c.title
		if m := running.FindStringSubmatch(c.title); m != nil {
			c.part.Name = strings.ReplaceAll(m[1], "_", " ")
		}
		if c.part.Name == "" {
			c.part.Name = "a tool"
		}
	}
	if len(text) > mostText {
		text = "[Earlier output left out]\n" + strings.ToValidUTF8(text[len(text)-mostText:], "")
	}
	s.Content = nil
	if text != "" {
		s.Content = []Text{{"text", text}}
	}
}

// change is the edit as a diff. agy gives the lines it replaced: where they are
// is looked up in the file.
func (p piece) change() change {
	before, isNew := "", p.OldText == nil
	if !isNew {
		before = *p.OldText
	}
	first := 1
	if info, err := os.Stat(p.Path); err == nil && !isNew && info.Mode().IsRegular() && info.Size() < 4<<20 {
		if data, err := os.ReadFile(p.Path); err == nil {
			whole := strings.ReplaceAll(string(data), "\r\n", "\n")
			for _, part := range []string{p.NewText, before} { // it is written already, or still asked about
				part = strings.ReplaceAll(part, "\r\n", "\n")
				if i := strings.Index(whole, part); part != "" && i >= 0 {
					first = 1 + strings.Count(whole[:i], "\n")
					break
				}
			}
		}
	}
	return diff(p.Path, before, p.NewText, first, isNew)
}

// why is the reason a call failed.
func (c *call) why() string {
	var out struct{ Error, Message string }
	if len(c.part.State.Content) > 0 {
		return c.part.State.Content[0].Text
	}
	if json.Unmarshal(c.output, &out) == nil && out.Error+out.Message != "" {
		return strings.TrimSpace(out.Error + " " + out.Message)
	}
	return "It didn't work"
}

// ---- permissions. agy asks before it changes a file or runs a command; what
// the person chose for the task answers, or the person does.

// Ask is a question that waits for the person, as opencode has its own. Choices
// are there when the agent asks something else than whether it may.
type Ask struct {
	ID        string   `json:"id"`
	SessionID string   `json:"sessionID"`
	Action    string   `json:"action"`
	Resources []string `json:"resources"`
	Save      []string `json:"save,omitempty"`  // what "always" would allow
	Scope     string   `json:"scope,omitempty"` // task: only in this one
	Source    *Source  `json:"source,omitempty"`
	Choices   []Choice `json:"choices,omitempty"`
}

// Source is the tool call that waits.
type Source struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Choice is an answer to a question.
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ask struct {
	Ask
	options []offered
	reply   func(any)
}

type offered struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (k *ask) choose(kind string) {
	if i := slices.IndexFunc(k.options, func(o offered) bool { return o.Kind == kind }); i >= 0 {
		k.selected(k.options[i].ID)
	} else {
		k.reply(cancelled)
	}
}

func (k *ask) selected(id string) {
	k.reply(map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": id}})
}

var cancelled = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}

// effect is what the rules say of an action.
func effect(rules []Rule, action string) string {
	out := "ask"
	for _, r := range rules {
		if (r.Action == action || r.Action == "*") && r.Resource == "*" {
			out = r.Effect
		}
	}
	return out
}

// may reports whether the task's rules allow it without a question.
func (t *task) may(action, what string) bool {
	shell, edit := effect(t.Permissions, "shell") == "allow", effect(t.Permissions, "edit") == "allow"
	switch action {
	case "shell":
		return what != "" && (shell || slices.Contains(t.Allowed, what))
	case "edit":
		// Plan changes nothing by itself, and only full access reaches out of the folder.
		return edit && t.Agent != "plan" && (shell || inside(t.Location.Directory, what))
	default:
		return shell && edit
	}
}

func inside(dir, path string) bool {
	if path == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// asked takes a question of agy's.
func (a *Agent) asked(method string, params json.RawMessage, reply func(any)) bool {
	var p struct {
		SessionID string    `json:"sessionId"`
		Call      update    `json:"toolCall"`
		Options   []offered `json:"options"`
	}
	if method != "session/request_permission" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if json.Unmarshal(params, &p) != nil || a.sessions[p.SessionID] == nil || a.sessions[p.SessionID].deaf || a.sessions[p.SessionID].stopped {
		reply(cancelled)
		return true
	}
	t := a.sessions[p.SessionID]
	k := &ask{options: p.Options, reply: reply, Ask: Ask{ID: newID("per_"), SessionID: t.ID, Resources: []string{}}}
	title := ""
	if p.Call.Title != nil {
		title = *p.Call.Title
	}
	if strings.HasPrefix(p.Call.ToolCallID, "interaction_") { // not about a tool: only the person can answer
		k.Action, k.Resources = "question", []string{title}
		for _, o := range p.Options {
			k.Choices = append(k.Choices, Choice{o.ID, o.Name})
		}
	} else {
		what := title
		k.Action = "tool"
		p.Call.Status = ""
		if c := a.tool(t, p.Call); c != nil {
			k.Source = &Source{"tool", c.part.ID}
			in := c.part.State.Input
			switch c.part.Name {
			case "shell":
				k.Action, what = "shell", pick(c.input, "CommandLine", "command_line", "commandLine", "command")
				if what != "" {
					k.Save, k.Scope = []string{what}, "task"
				}
			case "edit", "delete":
				k.Action, what = "edit", pick(in, "path")
			case "read", "search", "webfetch", "websearch":
				k.Action = c.part.Name
				if s := pick(in, "path", "pattern", "url", "query"); s != "" {
					what = s
				}
			}
		} else if what == "" {
			what = "a subagent's step"
		}
		if t.may(k.Action, what) {
			k.choose("allow_once")
			return true
		}
		if what == "" {
			what = title
		}
		k.Resources = []string{what}
	}
	a.awake(t)
	t.asks = append(t.asks, k)
	data := map[string]any{}
	if raw, err := json.Marshal(k.Ask); err == nil {
		_ = json.Unmarshal(raw, &data)
	}
	a.tell(t, "permission.asked", data)
	return true
}

// Asks are the questions that wait, of every task.
func (a *Agent) Asks() []Ask {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	out := []Ask{}
	for _, t := range a.tasks {
		for _, k := range t.asks {
			out = append(out, k.Ask)
		}
	}
	return out
}

// Reply answers a question: once, always, reject, or the id of a choice.
func (a *Agent) Reply(id, request, decision string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(id)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(t.asks, func(k *ask) bool { return k.ID == request })
	if i < 0 {
		return refuse(http.StatusNotFound, "Permission request not found: %s", request)
	}
	k := t.asks[i]
	switch {
	case decision == "reject":
		k.choose("reject_once")
	case k.Action == "question":
		if !slices.ContainsFunc(k.Choices, func(c Choice) bool { return c.ID == decision }) {
			return refuse(http.StatusBadRequest, "that isn't one of the answers")
		}
		k.selected(decision)
	case decision == "always" && len(k.Save) > 0:
		t.Allowed = append(t.Allowed, k.Save...)
		a.save(t)
		k.choose("allow_once")
	case decision == "once":
		k.choose("allow_once")
	default:
		return refuse(http.StatusBadRequest, "there is no decision %q", decision)
	}
	t.asks = slices.Delete(t.asks, i, i+1)
	a.tell(t, "permission.replied", map[string]any{"requestID": request})
	if t.late != nil {
		t.late.Reset(a.late)
	}
	return nil
}

// dismiss drops the questions of a task that was stopped; a.mu is held.
func (a *Agent) dismiss(t *task) {
	for _, k := range t.asks {
		k.reply(cancelled)
		a.tell(t, "permission.replied", map[string]any{"requestID": k.ID})
	}
	t.asks = nil
}
