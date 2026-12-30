// Package evals scores a model as Vramless serves it (PLAN.md, Phase 16):
// whether its tool calls are well formed, and later whether it finishes coding
// tasks and how fast it writes. The runner is evals/run.
//
// The suite is what a model is asked, and the limits it is held to. They are
// files, written before a model is run, and their hash is in every result: two
// results compare only when it is the same.
package evals

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Files is the suite: everything that changes what a result means.
//
//go:embed suite.json conformance/cases conformance/opencode
var Files embed.FS

// Suite is suite.json.
type Suite struct {
	Limits Limits `json:"limits"`
	// MaxOutputTokens caps one answer, reasoning included. It is what opencode
	// asks of dev-tiny.
	MaxOutputTokens int `json:"max_output_tokens"`
	RequestTimeoutS int `json:"request_timeout_s"`
}

// Limits are what a model has to reach. They don't change to fit a result.
type Limits struct {
	// ConformanceMinShare is the share of the conformance cases that pass.
	ConformanceMinShare float64 `json:"conformance_min_share"`
	// ConformanceAllOf names the groups in which every case has to pass.
	ConformanceAllOf []string `json:"conformance_all_of"`
}

// LoadSuite reads suite.json.
func LoadSuite(fsys fs.FS) (Suite, error) {
	data, err := fs.ReadFile(fsys, "suite.json")
	if err != nil {
		return Suite{}, fmt.Errorf("evals: %w", err)
	}
	var s Suite
	if err := json.Unmarshal(data, &s); err != nil {
		return Suite{}, fmt.Errorf("evals: suite.json: %w", err)
	}
	if s.Limits.ConformanceMinShare <= 0 || s.MaxOutputTokens <= 0 || s.RequestTimeoutS <= 0 {
		return Suite{}, errors.New("evals: suite.json: a limit is missing")
	}
	return s, nil
}

// Version is a short hash of every file of the suite.
func Version(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		// The lengths keep two files from hashing as one.
		fmt.Fprintf(h, "%s\n%d\n", path, len(data))
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("evals: hash the suite: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// Result is one model's run, as it is kept in evals/results/.
type Result struct {
	Date  string `json:"date"` // YYYY-MM-DD
	Model string `json:"model"`
	// The build, from the catalog; empty when the catalog doesn't have it.
	HFRepo   string   `json:"hf_repo,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Engine   string   `json:"engine,omitempty"`
	Image    string   `json:"image,omitempty"`
	Args     []string `json:"args,omitempty"`

	SuiteVersion string `json:"suite_version"`
	Limits       Limits `json:"limits"`

	Conformance *Conformance `json:"conformance,omitempty"`

	// Pass is true when every part was run and is within the limits. Missing
	// says what keeps it from that.
	Pass    bool     `json:"pass"`
	Missing []string `json:"missing,omitempty"`
}

// Conformance is how a model's tool calls did.
type Conformance struct {
	Cases    int              `json:"cases"`
	Passed   int              `json:"passed"`
	Share    float64          `json:"share"`
	Groups   map[string]Count `json:"groups"`
	Failures []Failure        `json:"failures,omitempty"`
}

// Count is how many cases of a group passed.
type Count struct {
	Cases  int `json:"cases"`
	Passed int `json:"passed"`
}

// Failure is one case that didn't pass.
type Failure struct {
	Case   string `json:"case"`
	Mode   string `json:"mode"` // "streamed" or "whole"
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Problems says how the conformance run misses the limits; empty when it
// doesn't.
func (c *Conformance) Problems(l Limits) []string {
	if c == nil || c.Cases == 0 {
		return []string{"conformance wasn't run"}
	}
	var out []string
	if c.Share < l.ConformanceMinShare {
		out = append(out, fmt.Sprintf("conformance: %d of %d cases passed, under the limit of %g %%", c.Passed, c.Cases, 100*l.ConformanceMinShare))
	}
	for _, g := range l.ConformanceAllOf {
		if n := c.Groups[g]; n.Cases == 0 || n.Passed < n.Cases {
			out = append(out, fmt.Sprintf("conformance: %d of %d cases of %q passed, and all have to", n.Passed, n.Cases, g))
		}
	}
	return out
}

// Judge sets Pass and Missing. Coding and speed aren't built yet, so no result
// passes.
func (r *Result) Judge() {
	r.Missing = append(r.Conformance.Problems(r.Limits), "coding wasn't run", "speed wasn't measured")
	r.Pass = len(r.Missing) == 0
}

// Write writes the result to path. The file is replaced whole, so a run that is
// stopped doesn't leave half of one.
func (r Result) Write(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("evals: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".evals-*")
	if err != nil {
		return fmt.Errorf("evals: %w", err)
	}
	_, err = tmp.Write(append(data, '\n'))
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("evals: %w", errors.Join(err, os.Remove(tmp.Name())))
	}
	return nil
}

// Read reads a result file.
func Read(path string) (Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Result{}, fmt.Errorf("evals: %w", err)
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return Result{}, fmt.Errorf("evals: %s: %w", path, err)
	}
	return r, nil
}

var secrets = regexp.MustCompile(`\b\d{12}\b|\b(?:AKIA|ASIA)[A-Z0-9]{16}\b|(?i:bearer\s+)\S+`)

// Redact makes text from a server fit for a committed file: short, and without
// an AWS account, a key ID or a bearer key.
func Redact(s string) string {
	s = secrets.ReplaceAllString(s, "<redacted>")
	s = strings.ToValidUTF8(s, "?")
	if r := []rune(s); len(r) > 300 {
		s = string(slices.Concat(r[:300], []rune("…")))
	}
	return s
}
