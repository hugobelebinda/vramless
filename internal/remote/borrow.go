package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// ---- a host used from here without showing it in the window: its model answers
// this computer's tasks (D84). The line is Link's, and a second one when the
// window shows the same host: each ends on its own.

// idleAfter is how long a borrowed line stays without a request.
const idleAfter = 3 * time.Minute

// borrowed is a line that ends once nobody uses it.
type borrowed struct {
	*Link
	mu   sync.Mutex
	busy int       // requests whose answer isn't read to its end
	last time.Time // when the last one was
}

func (b *borrowed) hold(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy += n
	b.last = time.Now()
}

func (b *borrowed) idle(after time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.busy == 0 && time.Since(b.last) >= after
}

// Paired is the host with this id, if there is one.
func (g *Guest) Paired(id string) (Computer, bool) {
	b, err := g.shelf.Get()
	if err != nil {
		return Computer{}, false
	}
	return find(b.Hosts, id)
}

// Paireds are the hosts that can be used from here.
func (g *Guest) Paireds() []Computer {
	b, err := g.shelf.Get()
	if err != nil {
		return nil
	}
	return b.Hosts
}

// Borrow sends requests to a host, whatever the window shows. Only their path,
// query, body and headers count. The line opens with the first one.
func (g *Guest) Borrow(id string) http.RoundTripper { return borrower{g, id} }

type borrower struct {
	g  *Guest
	id string
}

func (b borrower) RoundTrip(r *http.Request) (*http.Response, error) {
	l, err := b.g.borrow(b.id)
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "https", "vramless", "vramless"
	resp, err := noInterim{l.tr}.RoundTrip(out)
	if err != nil {
		l.hold(-1)
		return nil, err
	}
	resp.Body = &held{ReadCloser: resp.Body, end: sync.OnceFunc(func() { l.hold(-1) })}
	return resp, nil
}

// held tells its line when the answer is over.
type held struct {
	io.ReadCloser
	end func()
}

func (h *held) Close() error {
	defer h.end()
	return h.ReadCloser.Close()
}

// ErrNotPaired is what a request to a computer hears that was removed here.
var ErrNotPaired = errors.New("that computer isn't paired with this one")

// borrow is the open line to a host, held for one request.
func (g *Guest) borrow(id string) (*borrowed, error) {
	h, ok := g.Paired(id)
	if !ok {
		return nil, ErrNotPaired
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.lent[id]; l != nil {
		l.hold(1)
		return l, nil
	}
	l := &borrowed{Link: g.newLink(h)}
	l.hold(1)
	ctx, cancel := context.WithCancel(g.life)
	l.stop = cancel
	if g.lent == nil {
		g.lent = map[string]*borrowed{}
	}
	g.lent[id] = l
	go l.follow(ctx) // hello again and again: a line that dropped is cut at once
	go func() {
		tick := time.NewTicker(g.beat)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				g.mu.Lock()
				if g.lent[id] == l && l.idle(idleAfter) {
					delete(g.lent, id)
					cancel()
				}
				g.mu.Unlock()
			}
		}
	}()
	return l, nil
}

// giveBack ends the borrowed line to a host.
func (g *Guest) giveBack(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.lent[id]; l != nil {
		delete(g.lent, id)
		l.stop()
	}
}
