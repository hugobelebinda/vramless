package catalog

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

const testSuite = "suitefixture"

func TestStableNeedsAPassingResult(t *testing.T) {
	c, err := load(t, "testdata/promotion/stable.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rev := "0123456789abcdef0123456789abcdef01234567"
	own := "big-" + rev + "-2026-12-13.json"

	t.Run("no file", func(t *testing.T) {
		err := c.Validate(fstest.MapFS{}, testSuite)
		want := "status stable needs evals/results/big-" + rev + "-*.json"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate with no file: err = %v, want one containing %q", err, want)
		}
	})
	t.Run("pass false", func(t *testing.T) {
		err := c.Validate(resultFS(t, own, "testdata/evals/fail.json"), testSuite)
		if err == nil || !strings.Contains(err.Error(), "pass") {
			t.Errorf("Validate with pass false: err = %v, want one saying the result did not pass", err)
		}
	})
	t.Run("another revision", func(t *testing.T) {
		err := c.Validate(resultFS(t, own, "testdata/evals/other-revision.json"), testSuite)
		if err == nil || !strings.Contains(err.Error(), "revision") {
			t.Errorf("Validate with another revision: err = %v, want one naming the revision", err)
		}
	})
	t.Run("old suite version", func(t *testing.T) {
		err := c.Validate(resultFS(t, own, "testdata/evals/old-suite.json"), testSuite)
		if err == nil || !strings.Contains(err.Error(), "suite") {
			t.Errorf("Validate with an old suite: err = %v, want one naming the suite", err)
		}
	})
	t.Run("passing file", func(t *testing.T) {
		if err := c.Validate(resultFS(t, own, "testdata/evals/pass.json"), testSuite); err != nil {
			t.Errorf("Validate with a passing file: %v", err)
		}
	})
}

func TestCoversASiblingOfTheSameBuild(t *testing.T) {
	c, err := load(t, "testdata/promotion/same-build.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files := resultFS(t, "run-0123456789abcdef0123456789abcdef01234567-2026-12-13.json", "testdata/evals/covers-sibling.json")
	if err := c.Validate(files, testSuite); err != nil {
		t.Errorf("Validate with covers of the same build: %v", err)
	}
}

func TestCoversAModelWithOtherWeights(t *testing.T) {
	c, err := load(t, "testdata/promotion/other-weights.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files := resultFS(t, "run-0123456789abcdef0123456789abcdef01234567-2026-12-13.json", "testdata/evals/covers-other.json")
	err = c.Validate(files, testSuite)
	if err == nil || !strings.Contains(err.Error(), "covers") {
		t.Errorf("Validate with covers of other weights: err = %v, want one refusing the covers", err)
	}
}

func resultFS(t *testing.T, name, path string) fstest.MapFS {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{name: {Data: data}}
}
