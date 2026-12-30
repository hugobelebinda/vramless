// Command run scores a model with the suite in evals/ (PLAN.md, Phase 16). It
// works against any OpenAI-compatible server and touches no AWS:
//
//	go run ./evals/run -base-url http://127.0.0.1:8000/v1 -model dev-tiny
//
// It sends VRAMLESS_API_KEY when that is set, and exits with 1 when the model
// misses a limit of the suite.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/momoElbn/vramless/evals"
	"github.com/momoElbn/vramless/evals/conformance"
	"github.com/momoElbn/vramless/evals/internal/chat"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Getenv("VRAMLESS_API_KEY"), os.Stdout, os.Stderr)
	stop()
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errMissed):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(2)
	}
}

// errMissed is a run that worked, of a model that misses a limit.
var errMissed = errors.New("the model misses a limit")

func run(ctx context.Context, args []string, key string, out, progress io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(progress)
	baseURL := fs.String("base-url", "", "the server, ending in /v1")
	model := fs.String("model", "", "the model's name on that server")
	cases := fs.String("cases", "", "only the tool-call cases whose name matches this regular expression; not with -out")
	parallel := fs.Int("parallel", 1, "requests at a time")
	path := fs.String("out", "", "write the result to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *baseURL == "" || *model == "":
		return errors.New("-base-url and -model are needed")
	case *cases != "" && *path != "":
		return errors.New("-out needs every case: leave out -cases")
	case fs.NArg() > 0:
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	suite, err := evals.LoadSuite(evals.Files)
	if err != nil {
		return err
	}
	version, err := evals.Version(evals.Files)
	if err != nil {
		return err
	}
	set, err := conformance.Load(evals.Files)
	if err != nil {
		return err
	}
	if *cases != "" {
		re, err := regexp.Compile(*cases)
		if err != nil {
			return fmt.Errorf("-cases: %w", err)
		}
		set.Cases = slices.DeleteFunc(set.Cases, func(c conformance.Case) bool { return !re.MatchString(c.ID) })
		if len(set.Cases) == 0 {
			return fmt.Errorf("-cases: no case matches %q", *cases)
		}
	}

	// The build isn't in the result: a server doesn't say which weights and
	// image it runs.
	result := evals.Result{Date: time.Now().Format(time.DateOnly), Model: *model, SuiteVersion: version, Limits: suite.Limits}
	client := &chat.Client{BaseURL: strings.TrimSuffix(*baseURL, "/"), Key: key, Model: *model, HTTP: &http.Client{}}
	total, n := 2*len(set.Cases), 0
	c, err := set.Run(ctx, client, conformance.Options{
		Parallel: *parallel, MaxTokens: suite.MaxOutputTokens, Timeout: time.Duration(suite.RequestTimeoutS) * time.Second,
		Done: func(id, mode, reason string) {
			n++
			if reason == "" {
				reason = "ok"
			}
			fmt.Fprintf(progress, "%3d/%d  %-28s %-8s  %s\n", n, total, id, mode, reason)
		},
	})
	if err != nil {
		return err
	}
	result.Conformance = &c
	result.Judge()

	fmt.Fprintf(out, "\n%s, suite %s\n", *model, version)
	for _, g := range slices.Sorted(maps.Keys(c.Groups)) {
		fmt.Fprintf(out, "  %-12s %2d of %2d\n", g, c.Groups[g].Passed, c.Groups[g].Cases)
	}
	fmt.Fprintf(out, "  %-12s %2d of %2d (%.0f %%)\n", "all", c.Passed, c.Cases, 100*c.Share)
	if *path != "" {
		if err := result.Write(*path); err != nil {
			return err
		}
		fmt.Fprintf(out, "Wrote %s\n", *path)
	}
	if *cases != "" {
		// A group that was left out can't miss its limit.
		if c.Passed < c.Cases {
			return errMissed
		}
		return nil
	}
	if missed := c.Problems(suite.Limits); len(missed) > 0 {
		for _, m := range missed {
			fmt.Fprintln(out, "Missed:", m)
		}
		return errMissed
	}
	return nil
}
