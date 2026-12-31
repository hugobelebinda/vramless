package pool

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/backend"
)

// member answers from a script: each call takes the next error (nil means
// answer); after the script it answers.
type member struct {
	script []error
	calls  int
	body   string // of the last call
}

func (m *member) Chat(_ context.Context, req *backend.Request) (backend.Stream, error) {
	m.calls++
	m.body = string(req.Body)
	if len(m.script) > 0 {
		err := m.script[0]
		m.script = m.script[1:]
		if err != nil {
			return nil, err
		}
	}
	return stream{}, nil
}

func (m *member) Health(context.Context) error { return nil }

type stream struct{}

func (stream) ContentType() string   { return "application/json" }
func (stream) Next() ([]byte, error) { return nil, io.EOF }
func (stream) Close() error          { return nil }

func throttled(after string) error { return &backend.HTTPError{StatusCode: 429, RetryAfter: after} }

type clock struct {
	t     time.Time
	slept []time.Duration
}

func (c *clock) now() time.Time { return c.t }
func (c *clock) sleep(_ context.Context, d time.Duration) error {
	c.slept = append(c.slept, d)
	c.t = c.t.Add(d)
	return nil
}

func newPool(t *testing.T, c *clock, ms ...*member) *Pool {
	t.Helper()
	var members []Member
	for i, m := range ms {
		members = append(members, Member{Name: string(rune('a' + i)), Backend: m})
	}
	p, err := New(Config{Members: members, Logger: slog.New(slog.DiscardHandler), now: c.now, sleep: c.sleep})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ask(t *testing.T, p *Pool, ctx context.Context) (string, error) {
	t.Helper()
	st, err := p.Chat(ctx, &backend.Request{Path: backend.PathChatCompletions})
	if err != nil {
		return "", err
	}
	return st.(Answered).FrontierModel(), nil
}

func TestMovesOnAtOnceAndStays(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a, b, d := &member{script: []error{throttled("")}}, &member{script: []error{errors.New("dial tcp: refused")}}, &member{}
	p := newPool(t, c, a, b, d)

	got, err := ask(t, p, context.Background())
	if err != nil || got != "c" || len(c.slept) != 0 {
		t.Fatalf("answered by %q, err %v, slept %v; want c at once", got, err, c.slept)
	}
	// The next request stays on c, and a and b rest.
	if got, _ := ask(t, p, context.Background()); got != "c" || a.calls != 1 || b.calls != 1 {
		t.Errorf("second request: %q, a called %d, b called %d", got, a.calls, b.calls)
	}
	// A minute later the first member is tried again.
	c.t = c.t.Add(DefaultRecheck)
	if got, _ := ask(t, p, context.Background()); got != "a" {
		t.Errorf("after the recheck: %q, want a", got)
	}
}

func TestWaitsOnlyWhenAllRefuse(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a := &member{script: []error{throttled(""), throttled(""), nil}}
	b := &member{script: []error{throttled(""), throttled("")}}
	p := newPool(t, c, a, b)
	got, err := ask(t, p, context.Background())
	if err != nil || got != "a" {
		t.Fatalf("answered by %q, err %v", got, err)
	}
	if !slices.Equal(c.slept, []time.Duration{2 * time.Second, 4 * time.Second}) {
		t.Errorf("slept %v, want 2 s then 4 s", c.slept)
	}
}

func TestGivesUpAfterMaxWait(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	refuse := make([]error, 20)
	for i := range refuse {
		refuse[i] = throttled("")
	}
	a := &member{script: refuse}
	p := newPool(t, c, a)
	_, err := ask(t, p, context.Background())
	var he *backend.HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("err = %v, want the member's 429", err)
	}
	// 2 + 4 + 8 + 16 = 30 s: the next 16 s would pass DefaultMaxWait.
	if !slices.Equal(c.slept, []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}) || a.calls != 5 {
		t.Errorf("slept %v and called %d times", c.slept, a.calls)
	}
}

func TestNoWaitGetsOnePass(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a, b := &member{script: []error{throttled("")}}, &member{script: []error{throttled("")}}
	p := newPool(t, c, a, b)
	if _, err := ask(t, p, backend.WithNoWait(context.Background())); err == nil || len(c.slept) != 0 {
		t.Fatalf("err %v, slept %v: want the refusal at once", err, c.slept)
	}
	// Both rest now: a NoWait request gets a 429 without calling them.
	_, err := ask(t, p, backend.WithNoWait(context.Background()))
	var he *backend.HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusTooManyRequests || a.calls != 1 || b.calls != 1 {
		t.Errorf("err %v, calls %d and %d", err, a.calls, b.calls)
	}
}

func TestRestFollowsRetryAfterAndClosedModels(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a := &member{script: []error{throttled("40")}}
	b := &member{script: []error{&backend.HTTPError{StatusCode: 403}}}
	d := &member{}
	p := newPool(t, c, a, b, d)
	if got, _ := ask(t, p, context.Background()); got != "c" {
		t.Fatalf("answered by %q", got)
	}
	c.t = c.t.Add(39 * time.Second)
	if !p.resting(0) || !p.resting(1) {
		t.Error("a should rest 40 s and b 10 minutes")
	}
	c.t = c.t.Add(2 * time.Second)
	if p.resting(0) || !p.resting(1) {
		t.Error("after 41 s a should be back and b still resting")
	}
}

func TestBadRequestDoesntMove(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a, b := &member{script: []error{&backend.HTTPError{StatusCode: 400}}}, &member{}
	p := newPool(t, c, a, b)
	if _, err := ask(t, p, context.Background()); err == nil || b.calls != 0 {
		t.Errorf("err %v, b called %d times: a 400 should come back as is", err, b.calls)
	}
}

func TestCancelStopsTheWait(t *testing.T) {
	a := &member{script: []error{throttled(""), throttled("")}}
	p, err := New(Config{Members: []Member{{Name: "a", Backend: a}}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Chat(ctx, &backend.Request{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestNewRefusesBadMembers(t *testing.T) {
	for _, ms := range [][]Member{nil, {{Name: "a"}}, {{Name: "a", Backend: &member{}}, {Name: "a", Backend: &member{}}}} {
		if _, err := New(Config{Members: ms}); err == nil {
			t.Errorf("New(%v) worked", ms)
		}
	}
}

// opencode's prompt names the GPU's model: each member is told its own name.
func TestEachMemberIsToldItsOwnName(t *testing.T) {
	first, second := &member{script: []error{throttled("")}}, &member{}
	p, err := New(Config{Logger: slog.New(slog.DiscardHandler), Members: []Member{
		{Name: "ergo", Title: "Amazon Ergo 1.0", Efforts: []string{}, Backend: first}, {Name: "deepseek-v3.2", Title: "DeepSeek V3.2", Backend: second},
	}})
	if err != nil {
		t.Fatal(err)
	}
	prompt := func(name, id string) string {
		return `{"messages":[{"role":"system","content":"# Your Model\n- Name: ` + name + `\n- Provider ID: vramless\n- Model ID: ` + id + `\nMore"}]}`
	}
	req := &backend.Request{Path: backend.PathChatCompletions, Body: []byte(prompt("muse", "muse-1"))}
	if _, err := p.Chat(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	effort := &backend.Request{Path: backend.PathChatCompletions, Body: []byte(`{"reasoning_effort":"xhigh"}`)}
	for _, m := range p.cfg.Members { // Ergo's effort is fixed; nothing is known about the other
		one, err := New(Config{Logger: slog.New(slog.DiscardHandler), Members: []Member{m}})
		if err != nil {
			t.Fatal(err)
		}
		was := m.Backend.(*member).body
		if _, err := one.Chat(t.Context(), effort); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"ergo": `{}`, "deepseek-v3.2": `{"reasoning_effort":"xhigh"}`}[m.Name]
		if got := m.Backend.(*member).body; got != want {
			t.Errorf("%s got %s, want %s", m.Name, got, want)
		}
		m.Backend.(*member).body = was
	}
	if first.body != prompt("Amazon Ergo 1.0", "ergo") || second.body != prompt("DeepSeek V3.2", "deepseek-v3.2") || string(req.Body) != prompt("muse", "muse-1") {
		t.Errorf("first got %s\nsecond got %s\nthe request is now %s", first.body, second.body, req.Body)
	}
}

// An AWS sign-in that has ended is no refusal: nothing waits or rests, and
// the first model answers as soon as the person has signed in.
func TestSignInEndedIsReturnedAtOnce(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	a, b := &member{script: []error{&backend.SignInError{Msg: "sign in"}}}, &member{}
	p := newPool(t, c, a, b)
	if _, err := ask(t, p, t.Context()); backend.NeedsSignIn(err) == nil || len(c.slept) != 0 {
		t.Errorf("err = %v after waiting %v", err, c.slept)
	}
	if name, err := ask(t, p, t.Context()); name != "a" || err != nil {
		t.Errorf("then %q, %v; want the first model", name, err)
	}
}
