package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

func (s *server) updateHandler(w http.ResponseWriter, r *http.Request) {
	v, err := s.updates.check(r.Context(), s.release)
	answer(w, v, err)
}
