package remote

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// A code has 16 characters out of 32: 80 bits, so whoever sits between the two
// computers can't try them all while it is good.
const (
	codeLetters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // no I, L, O or U: they are misread
	codeLength  = 16
	codeLasts   = 10 * time.Minute
	codeTries   = 5
)

// newCode is a code as its owner reads it: four groups of four.
func newCode() (string, error) {
	b := make([]byte, codeLength)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a code: %w", err)
	}
	var out strings.Builder
	for i, v := range b {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(codeLetters[v&31])
	}
	return out.String(), nil
}

// plainCode is what was typed, as it was meant.
func plainCode(typed string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == 'O':
			return '0'
		case r == 'I', r == 'L':
			return '1'
		case strings.ContainsRune(codeLetters, r):
			return r
		}
		return -1
	}, strings.ToUpper(typed))
}

// pairing is the code that is good now, if there is one.
type pairing struct {
	mu    sync.Mutex
	code  string
	until time.Time
	wrong int
	now   func() time.Time // time.Now; the tests' own
}

func (p *pairing) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *pairing) open() (string, time.Time, error) {
	code, err := newCode()
	if err != nil {
		return "", time.Time{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code, p.until, p.wrong = code, p.clock().Add(codeLasts), 0
	return p.code, p.until, nil
}

func (p *pairing) get() (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || !p.clock().Before(p.until) {
		p.code = ""
		return "", time.Time{}
	}
	return p.code, p.until
}

func (p *pairing) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code = ""
}

var (
	errNoCode    = errors.New("no code is open on that computer: make a new one there")
	errWrongCode = errors.New("that code isn't right")
)

// use checks a computer's proof that it knows the code, and gives this one's.
// The right proof ends the code: it lets in one computer. So does the fifth
// wrong one.
func (p *pairing) use(line [32]byte, guest, host []byte, proof []byte) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" || !p.clock().Before(p.until) {
		p.code = ""
		return nil, errNoCode
	}
	code := plainCode(p.code)
	if !hmac.Equal(proof, proofOf(code, "guest", line, guest, host)) {
		if p.wrong++; p.wrong >= codeTries {
			p.code = ""
		}
		return nil, errWrongCode
	}
	p.code = ""
	return proofOf(code, "host", line, guest, host), nil
}

// lineOf names this very TLS connection: both ends compute the same value, and
// a computer in the middle, with one connection to each, has two others
// (RFC 9266 uses the exporter the same way).
func lineOf(cs *tls.ConnectionState) ([32]byte, error) {
	var line [32]byte
	b, err := cs.ExportKeyingMaterial("EXPORTER-vramless-pairing", nil, len(line))
	if err != nil {
		return line, fmt.Errorf("pair: %w", err)
	}
	copy(line[:], b)
	return line, nil
}

// proofOf shows that who knows the code, that they are at the end of this
// connection, and with which keys.
func proofOf(code, who string, line [32]byte, guest, host []byte) []byte {
	mac := hmac.New(sha256.New, []byte(code))
	g, h := sha256.Sum256(guest), sha256.Sum256(host)
	fmt.Fprintf(mac, "vramless pairing 1 %-5s", who) // of one length for both
	mac.Write(line[:])
	mac.Write(g[:])
	mac.Write(h[:])
	return mac.Sum(nil)
}
