package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/private"
)

// The tasks, in the shapes opencode's API has them in: the interface reads both
// the same way (PLAN.md, the /api/oc contract).

// Provider is the provider every model of Antigravity has in the interface.
const Provider = "antigravity"

// prefix begins the id of every task here, which tells it from opencode's.
const prefix = "agy_"

// Mine reports whether a task with this id runs in Antigravity.
func Mine(id string) bool { return strings.HasPrefix(id, prefix) }

// ModelRef names a model, and how much it thinks.
type ModelRef struct {
	Provider string `json:"providerID"`
	ID       string `json:"id"`
	Variant  string `json:"variant,omitempty"`
}

// Rule is one of opencode's permission rules; the last that fits holds.
type Rule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

// Location is where a task works.
type Location struct {
	Directory string `json:"directory"`
}

// Times are in milliseconds.
type Times struct {
	Created  int64 `json:"created"`
	Updated  int64 `json:"updated,omitempty"`
	Archived int64 `json:"archived,omitempty"`
}

// Task is a conversation with Antigravity.
type Task struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Location    Location        `json:"location"`
	Agent       string          `json:"agent"` // build or plan
	Model       ModelRef        `json:"model"`
	Permissions []Rule          `json:"permissions"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	Time        Times           `json:"time"`
}

// saved is a task as its file has it.
type saved struct {
	Task
	Session  string     `json:"session,omitempty"` // Antigravity's own id of the conversation
	Named    bool       `json:"named,omitempty"`   // the title is the person's
	Allowed  []string   `json:"allowed,omitempty"` // the commands that aren't asked about again
	Notes    []string   `json:"notes,omitempty"`   // what goes with the next message
	Messages []*Message `json:"messages"`
}

// Message is one of the person's or of the agent's.
type Message struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"` // user or assistant
	Text    string          `json:"text,omitempty"`
	Files   []File          `json:"files,omitempty"`
	Content []*Part         `json:"content,omitempty"`
	Agent   string          `json:"agent,omitempty"`
	Model   *ModelRef       `json:"model,omitempty"`
	Tokens  *Tokens         `json:"tokens,omitempty"`
	Error   *Problem        `json:"error,omitempty"`
	Time    json.RawMessage `json:"time,omitempty"`
}

// File goes with a message: a picture, or a file that it mentions.
type File struct {
	URI     string          `json:"uri"`
	Name    string          `json:"name,omitempty"`
	Mime    string          `json:"mime,omitempty"`
	Mention json.RawMessage `json:"mention,omitempty"`
}

// Tokens say how full the model's memory is.
type Tokens struct {
	Input int64 `json:"input"`
}

// Problem is why something ended.
type Problem struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message"`
}

// Part is a piece of what the agent did: text, reasoning or a tool call.
type Part struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Text  string `json:"text,omitempty"`
	State *State `json:"state,omitempty"`
}

// State is where a tool call is.
type State struct {
	Status   string         `json:"status"` // running, completed or error
	Input    map[string]any `json:"input"`
	Content  []Text         `json:"content,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Error    *Problem       `json:"error,omitempty"`
}

// Text is what a tool gave.
type Text struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func span(created, completed int64) json.RawMessage {
	if completed == 0 {
		return json.RawMessage(fmt.Sprintf(`{"created":%d}`, created))
	}
	return json.RawMessage(fmt.Sprintf(`{"created":%d,"completed":%d}`, created, completed))
}

func now() int64 { return time.Now().UnixMilli() }

var taskFile = regexp.MustCompile(`^agy_[0-9a-f]+\.json$`)

// load reads the tasks, once. One whose file can't be read is left out, and its
// file stays.
func (a *Agent) load() {
	a.loaded.Do(func() {
		names, err := os.ReadDir(a.dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.log.Warn("Antigravity's tasks can't be read", slog.String("error", err.Error()))
		}
		for _, e := range names {
			if !taskFile.MatchString(e.Name()) {
				continue
			}
			t := &task{}
			data, err := os.ReadFile(filepath.Join(a.dir, e.Name()))
			if err == nil {
				err = json.Unmarshal(data, &t.saved)
			}
			if err != nil || t.ID+".json" != e.Name() {
				a.log.Warn("a task of Antigravity's can't be read", slog.String("file", e.Name()))
				continue
			}
			t.cutOff()
			a.tasks[t.ID] = t
			if t.Session != "" {
				a.sessions[t.Session] = t
			}
		}
	})
}

// cutOff closes what was running when the app ended.
func (t *task) cutOff() {
	for _, m := range t.Messages {
		for _, p := range m.Content {
			if p.State != nil && p.State.Status == "running" {
				p.State.Status, p.State.Error = "error", &Problem{Message: "Vramless was closed before it finished"}
			}
		}
	}
}

// save writes the task to its file: first beside it, so that one that is cut
// off leaves the last one whole.
func (a *Agent) save(t *task) {
	if t.gone {
		return
	}
	data, err := json.Marshal(&t.saved)
	if err == nil {
		err = a.write(t.ID+".json", data)
	}
	if err != nil {
		a.log.Warn("a task can't be saved", slog.String("task", t.ID), slog.String("error", err.Error()))
	}
}

func (a *Agent) write(name string, data []byte) error {
	if err := private.MkdirAll(a.dir); err != nil {
		return err
	}
	path := filepath.Join(a.dir, name)
	if err := private.WriteFile(path+".new", data); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
