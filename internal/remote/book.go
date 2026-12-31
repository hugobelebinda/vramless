// Package remote is the line between two of a person's computers (D70): the
// app's window is on one, and its server, with everything it can do, on the
// other. It holds the two computers' keys, how they are paired, and the TLS
// connection between them. What goes over it is internal/app's.
//
// Contracts: PLAN.md, "Another computer (internal/remote, from Phase 11H)".
package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/momoElbn/vramless/internal/private"
)

// Computer is a paired one.
type Computer struct {
	Name string `json:"name"`
	// Key is its public key (SubjectPublicKeyInfo, in base64): what it is
	// recognised by, and nothing else.
	Key string `json:"key"`
	// Addresses are where a host was last found.
	Addresses []string `json:"addresses,omitempty"`
	// Seen is when a computer that comes here was last there.
	Seen time.Time `json:"seen,omitzero"`
}

// ID names the computer in the interface: the start of its key's hash.
func (c Computer) ID() string {
	sum := sha256.Sum256([]byte(c.Key))
	return hex.EncodeToString(sum[:8])
}

// Book is ~/.vramless/host.json: this computer's key and the computers it is
// paired with.
type Book struct {
	// Private is this computer's Ed25519 key (its seed, in base64). The file is
	// for its owner only, as an SSH key is.
	Private string `json:"private"`
	On      bool   `json:"on"` // others may use this computer
	// Guests may use this computer. Hosts are used from here.
	Guests []Computer `json:"guests"`
	Hosts  []Computer `json:"hosts"`
	Active string     `json:"active,omitempty"` // the host the window shows; empty: this computer
}

// Shelf reads and writes the book. More than one process may: `vramless host`
// and the app. So nothing is kept that the file doesn't say, and they take turns
// at it (hold): without that, one's change is lost in the other's.
type Shelf struct {
	path string
	mu   sync.Mutex
	at   time.Time // the file as it was last read
	size int64
	book Book
	read bool
}

// NewShelf keeps the book in dir, ~/.vramless.
func NewShelf(dir string) *Shelf { return &Shelf{path: filepath.Join(dir, "host.json")} }

// Get returns the book. A computer without one has nothing paired.
func (s *Shelf) Get() (Book, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(s.path)
	if err == nil && s.read && info.ModTime().Equal(s.at) && info.Size() == s.size {
		return s.copy(), nil
	}
	if err == nil {
		release, err := hold(s.path + ".lock")
		if err != nil {
			return Book{}, fmt.Errorf("read the paired computers: %w", err)
		}
		defer release()
	}
	return s.get()
}

// get reads the file. The caller holds it: on Windows a file that is being read
// can't be replaced.
func (s *Shelf) get() (Book, error) {
	info, err := os.Stat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		s.read = false
		return Book{}, nil
	}
	if err != nil {
		return Book{}, fmt.Errorf("read the paired computers: %w", err)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return Book{}, fmt.Errorf("read the paired computers: %w", err)
	}
	var b Book
	if err := json.Unmarshal(data, &b); err != nil {
		return Book{}, fmt.Errorf("%s is broken: %w", s.path, err)
	}
	s.book, s.at, s.size, s.read = b, info.ModTime(), info.Size(), true
	return s.copy(), nil
}

// copy is the book that was read last, with lists that are the caller's own.
func (s *Shelf) copy() Book {
	b := s.book
	b.Guests, b.Hosts = slices.Clone(b.Guests), slices.Clone(b.Hosts)
	return b
}

// Change reads the book, lets edit change it, and writes it. A book that can't
// be read is never overwritten. From the read to the write the file is this
// shelf's alone.
func (s *Shelf) Change(edit func(*Book)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := private.MkdirAll(filepath.Dir(s.path)); err != nil {
		return fmt.Errorf("write the paired computers: %w", err)
	}
	release, err := hold(s.path + ".lock")
	if err != nil {
		return fmt.Errorf("write the paired computers: %w", err)
	}
	defer release()
	b, err := s.get()
	if err != nil {
		return err
	}
	edit(&b)
	return s.write(b)
}

func (s *Shelf) write(b Book) error {
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("write the paired computers: %w", err)
	}
	next := s.path + ".new"
	if err := private.WriteFile(next, append(data, '\n')); err != nil {
		return fmt.Errorf("write the paired computers: %w", err)
	}
	if err := os.Rename(next, s.path); err != nil {
		return fmt.Errorf("write the paired computers: %w", err)
	}
	s.read = false
	return nil
}

// key returns this computer's key, made the first time.
func (s *Shelf) key() (ed25519.PrivateKey, error) {
	b, err := s.Get()
	if err != nil {
		return nil, err
	}
	if b.Private == "" {
		err := s.Change(func(now *Book) {
			if now.Private == "" { // or another process was faster
				_, key, _ := ed25519.GenerateKey(rand.Reader)
				now.Private = base64.StdEncoding.EncodeToString(key.Seed())
			}
			b = *now
		})
		if err != nil {
			return nil, fmt.Errorf("make this computer's key: %w", err)
		}
	}
	seed, err := base64.StdEncoding.DecodeString(b.Private)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s holds no key", s.path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// publicKey is how a key is written in the book.
func publicKey(spki []byte) string { return base64.StdEncoding.EncodeToString(spki) }

func spkiOf(key ed25519.PrivateKey) ([]byte, error) {
	spki, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, fmt.Errorf("this computer's key: %w", err)
	}
	return spki, nil
}

// put adds c, or takes the place of the entry with the same key.
func put(list []Computer, c Computer) []Computer {
	if i := slices.IndexFunc(list, func(x Computer) bool { return x.Key == c.Key }); i >= 0 {
		list[i] = c
		return list
	}
	return append(list, c)
}

func drop(list []Computer, id string) []Computer {
	return slices.DeleteFunc(list, func(c Computer) bool { return c.ID() == id })
}

func find(list []Computer, id string) (Computer, bool) {
	i := slices.IndexFunc(list, func(c Computer) bool { return c.ID() == id })
	if i < 0 {
		return Computer{}, false
	}
	return list[i], true
}

// maxName is how long a computer's name may be: it comes from the other side.
const maxName = 64

func cleanName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > maxName {
		name = string(r[:maxName])
	}
	if name == "" {
		return "A computer"
	}
	return name
}

// ThisName is what this computer is called on the other one.
func ThisName() string {
	name, err := os.Hostname()
	if err != nil {
		return cleanName("")
	}
	name, _, _ = strings.Cut(name, ".") // macOS adds .local
	return cleanName(name)
}
