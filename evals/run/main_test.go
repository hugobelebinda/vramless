package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/evals"
)

// talker is a model that only ever answers in plain text.
func talker(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret-key" {
			http.Error(w, "bad request", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Sure."},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"Sure."}}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

func TestRunWritesTheResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result.json")
	var out bytes.Buffer
	err := run(t.Context(), []string{"-base-url", talker(t) + "/", "-model", "talker", "-parallel", "8", "-out", path}, "secret-key", &out, io.Discard)
	if !errors.Is(err, errMissed) {
		t.Fatalf("err = %v, want %v\n%s", err, errMissed, &out)
	}
	for _, want := range []string{"no-call      10 of 10", "valid-json    0 of 15", "all          10 of 50 (20 %)", "Missed: conformance: 10 of 50", "Wrote "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, &out)
		}
	}
	r, err := evals.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if r.Pass || r.Model != "talker" || r.SuiteVersion == "" || r.Conformance.Passed != 10 || len(r.Conformance.Failures) != 80 {
		t.Errorf("result: pass %v, model %q, suite %q, %d passed, %d failures", r.Pass, r.Model, r.SuiteVersion, r.Conformance.Passed, len(r.Conformance.Failures))
	}
	if strings.Contains(fmt.Sprint(r), "secret-key") {
		t.Error("the key is in the result")
	}
}

func TestRunSomeCases(t *testing.T) {
	url := talker(t)
	if err := run(t.Context(), []string{"-base-url", url, "-model", "m", "-cases", "^none-"}, "secret-key", io.Discard, io.Discard); err != nil {
		t.Errorf("the cases it passes: %v", err)
	}
	if err := run(t.Context(), []string{"-base-url", url, "-model", "m", "-cases", "^tool-ask$"}, "secret-key", io.Discard, io.Discard); !errors.Is(err, errMissed) {
		t.Errorf("a case it fails: %v", err)
	}
}

func TestRunRefuses(t *testing.T) {
	for name, args := range map[string][]string{
		"no server":           {"-model", "m"},
		"no model":            {"-base-url", "http://127.0.0.1:1/v1"},
		"part of a result":    {"-base-url", "http://127.0.0.1:1/v1", "-model", "m", "-cases", "none", "-out", "x.json"},
		"no such case":        {"-base-url", "http://127.0.0.1:1/v1", "-model", "m", "-cases", "nothing-like-it"},
		"a server that's off": {"-base-url", "http://127.0.0.1:1/v1", "-model", "m"},
	} {
		if err := run(t.Context(), args, "", io.Discard, io.Discard); err == nil || errors.Is(err, errMissed) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
