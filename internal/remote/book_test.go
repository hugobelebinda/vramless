package remote

import (
	"fmt"
	"sync"
	"testing"
)

// The app and `vramless host` are two processes with one book: each has a shelf
// of its own. What both write at once is all there afterwards, and both have the
// same key.
func TestTwoShelvesWriteOneBook(t *testing.T) {
	t.Parallel()
	const shelves, each = 4, 25
	dir := t.TempDir()
	keys := make([]string, shelves)
	var all sync.WaitGroup
	for i := range shelves {
		all.Go(func() {
			s := NewShelf(dir)
			key, err := s.key()
			if err != nil {
				t.Errorf("shelf %d: %v", i, err)
				return
			}
			keys[i] = string(key)
			for n := range each {
				if err := s.Change(func(b *Book) { b.Guests = put(b.Guests, Computer{Key: fmt.Sprintf("%d-%d", i, n)}) }); err != nil {
					t.Errorf("shelf %d: %v", i, err)
				}
				if _, err := s.Get(); err != nil {
					t.Errorf("shelf %d: %v", i, err)
				}
			}
		})
	}
	all.Wait()
	b, err := NewShelf(dir).Get()
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Guests) != shelves*each {
		t.Errorf("%d of %d computers are there", len(b.Guests), shelves*each)
	}
	for i, k := range keys {
		if k != keys[0] {
			t.Errorf("shelf %d has another key", i)
		}
	}
}
