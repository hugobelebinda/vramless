// Package awslogin signs a person in to AWS in their browser, without the AWS
// CLI: with their console sign-in, as `aws login` does (a new account
// included, as `aws signup` does), or with their company's IAM Identity Center,
// as `aws configure sso` and `aws sso login` do.
//
// What it keeps is what the AWS CLI keeps, in the same files and formats:
// temporary credentials under ~/.aws, and a profile that names them. So the AWS
// SDKs, Terraform and the AWS CLI all use the sign-in (docs/decisions.md, D46).
// It never sees a password, and it never makes an access key.
package awslogin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client signs in. Open is required; the rest has defaults.
type Client struct {
	// Open opens a page in the person's browser.
	Open func(url string) error
	// Show gets the address of the page before it opens, for a browser that
	// didn't come up. May be nil.
	Show func(url string)
	// Files is where the profiles and the credentials are.
	Files Files

	apis apis // the tests' own
}

// waitForBrowser is how long the person has to finish in the browser, as in
// the AWS CLI.
const waitForBrowser = 10 * time.Minute

// ErrBrowser is returned when the person didn't finish in the browser in time.
var ErrBrowser = errors.New("the sign-in in your browser didn't finish")

const callbackPath = "/oauth/callback"

// callback is the address on this computer the browser comes back to.
type callback struct {
	ln    net.Listener
	state string
	codes chan answer
	srv   *http.Server
}

type answer struct {
	code string
	err  error
}

func listen(ctx context.Context) (*callback, error) {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the browser: %w", err)
	}
	state, err := newUUID()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	c := &callback{ln: ln, state: state, codes: make(chan answer, 1)}
	c.srv = &http.Server{Handler: c, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = c.srv.Serve(ln) }() // it ends with close
	return c, nil
}

func (c *callback) url() string { return "http://" + c.ln.Addr().String() + callbackPath }

func (c *callback) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if c.srv.Shutdown(ctx) != nil { // the page is still on its way to the browser
		_ = c.srv.Close()
	}
}

// ServeHTTP takes the browser's answer. A request without this sign-in's state
// comes from another page and changes nothing.
func (c *callback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method != http.MethodGet || r.URL.Path != callbackPath || q.Get("state") != c.state {
		http.NotFound(w, r)
		return
	}
	a := answer{code: q.Get("code")}
	title, text := "You're signed in", "Go back to Vramless. You can close this page."
	if a.code == "" {
		why := q.Get("error_description")
		if why == "" {
			why = q.Get("error")
		}
		if why == "" {
			why = "it gave no reason"
		}
		a.err = fmt.Errorf("AWS didn't sign you in: %s", why)
		title, text = "You're not signed in", a.err.Error()
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	fmt.Fprintf(w, page, title, title, html.EscapeString(text))
	select {
	case c.codes <- a:
	default: // the browser came back twice
	}
}

const page = `<!doctype html><html lang="en"><meta charset="utf-8"><title>%s</title>
<style>body{margin:0;height:100vh;display:grid;place-content:center;text-align:center;background:#000;color:#ededed;font:14px/1.6 system-ui,sans-serif}h1{margin:0;font-size:20px;font-weight:600}p{margin:6px 0 0;color:#a3a3a3}</style>
<h1>%s</h1><p>%s</p></html>
`

// wait opens the page and waits for the browser to come back with a code.
func (c *Client) wait(ctx context.Context, cb *callback, address string) (string, error) {
	if c.Show != nil {
		c.Show(address)
	}
	if err := c.Open(address); err != nil {
		return "", fmt.Errorf("open your browser: %w", err)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, waitForBrowser, ErrBrowser)
	defer cancel()
	select {
	case a := <-cb.codes:
		return a.code, a.err
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

// proof is a PKCE pair: the code is worth nothing without the verifier.
type proof struct{ verifier, challenge string }

func newProof() (proof, error) {
	b := make([]byte, 48)
	if _, err := rand.Read(b); err != nil {
		return proof{}, fmt.Errorf("random bytes: %w", err)
	}
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return proof{v, base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random bytes: %w", err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	s := hex.EncodeToString(b)
	return strings.Join([]string{s[:8], s[8:12], s[12:16], s[16:20], s[20:]}, "-"), nil
}

func query(pairs ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Set(pairs[i], pairs[i+1])
	}
	return strings.ReplaceAll(v.Encode(), "+", "%20")
}
