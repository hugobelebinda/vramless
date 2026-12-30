package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// releasesURL is where the newest release is named. The request says nothing
// about the person, the computer or the version they have.
const releasesURL = "https://api.github.com/repos/momoElbn/vramless/releases/latest"

// Update is a newer release than this one, if there is one.
type Update struct {
	Version string `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
}

type updates struct {
	from string // releasesURL; the tests' own
	mu   sync.Mutex
	at   time.Time
	last Update
}

var release = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// newer reports whether release a comes after release b. A build that isn't a
// release is never behind one.
func newer(a, b string) bool {
	x, y := release.FindStringSubmatch(a), release.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		m, _ := strconv.Atoi(x[i]) // digits only
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// check asks at most once in 12 hours.
func (u *updates) check(ctx context.Context, mine string) (Update, error) {
	if !release.MatchString(mine) {
		return Update{}, nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if time.Since(u.at) < 12*time.Hour {
		return u.last, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	from := u.from
	if from == "" {
		from = releasesURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return Update{}, err
	}
	req.Header.Set("User-Agent", "vramless")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Update{}, fmt.Errorf("look for a new version: %w", err)
	}
	defer resp.Body.Close()
	var v struct {
		Tag string `json:"tag_name"`
		URL string `json:"html_url"`
	}
	if resp.StatusCode != http.StatusOK {
		return Update{}, fmt.Errorf("look for a new version: GitHub answered %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBody)).Decode(&v); err != nil {
		return Update{}, fmt.Errorf("look for a new version: %w", err)
	}
	u.at, u.last = time.Now(), Update{}
	if newer(v.Tag, mine) {
		u.last = Update{Version: v.Tag, URL: v.URL}
	}
	return u.last, nil
}

// upgrading is an update that is being installed.
type upgrading struct {
	mu      sync.Mutex
	State   string `json:"state,omitempty"` // downloading, installing, installed, failed
	Done    int64  `json:"done,omitempty"`  // bytes
	Total   int64  `json:"total,omitempty"`
	Problem string `json:"problem,omitempty"`
}

func (u *upgrading) set(state string, done, total int64, problem string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.State, u.Done, u.Total, u.Problem = state, done, total, problem
}

// begin reports whether an install may start: none is under way or done.
func (u *upgrading) begin() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.State != "" && u.State != "failed" {
		return false
	}
	u.State, u.Done, u.Total, u.Problem = "downloading", 0, 0, ""
	return true
}

// updateHandler answers GET /api/app/update with the newer release and how far
// its install is. POST installs it, and POST {"restart":true} then closes this
// version and opens the new one.
func (s *server) updateHandler(w http.ResponseWriter, r *http.Request) {
	v, err := s.updates.check(r.Context(), s.release)
	if r.Method == http.MethodGet {
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		s.upgrading.mu.Lock()
		defer s.upgrading.mu.Unlock()
		writeJSON(w, http.StatusOK, struct {
			Update
			Install bool `json:"install,omitempty"` // the app can do it itself
			*upgrading
		}{v, v.Version != "" && s.upgrade != nil, &s.upgrading})
		return
	}
	var in struct{ Restart bool }
	if !readJSON(w, r, &in) {
		return
	}
	switch {
	case s.upgrade == nil || v.Version == "" && !in.Restart:
		writeError(w, http.StatusConflict, errors.New("there is no update that the app can install"))
	case in.Restart:
		s.upgrading.mu.Lock()
		ready := s.upgrading.State == "installed"
		s.upgrading.mu.Unlock()
		if !ready {
			writeError(w, http.StatusConflict, errors.New("the update isn't installed yet"))
			return
		}
		if err := s.upgrade.Reopen(s.windows.processes()...); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		time.AfterFunc(200*time.Millisecond, s.quit) // once the answer is out
	case !s.upgrading.begin():
		w.WriteHeader(http.StatusAccepted) // it is under way
	default:
		go func() {
			ctx, cancel := context.WithTimeout(s.life, 30*time.Minute)
			defer cancel()
			err := s.upgrade.Install(ctx, v.Version, func(done, total int64) {
				state := "downloading"
				if total > 0 && done >= total {
					state = "installing"
				}
				s.upgrading.set(state, done, total, "")
			})
			if err != nil {
				s.log.Error("the update wasn't installed", slog.String("version", v.Version), slog.Any("error", err))
				s.upgrading.set("failed", 0, 0, err.Error())
				return
			}
			s.upgrading.set("installed", 0, 0, "")
		}()
		w.WriteHeader(http.StatusAccepted)
	}
}
