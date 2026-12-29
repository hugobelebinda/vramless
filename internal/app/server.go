package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// maxJSONBody is the limit for the JSON bodies the app itself takes
// (preferences); a prompt to opencode may be larger and is limited in the
// proxy.
const maxJSONBody = 1 << 20 // 1 MiB

// serverConfig is what newServer needs. Tests build it with a fake
// opencode URL and a testing/fstest.MapFS interface.
type serverConfig struct {
	HostPort   string // "127.0.0.1:<port>": the only Host and Origin allowed
	Key        string // the one-time key in the window's URL
	Session    string // the value of the cookie the key buys
	OcURL      string // opencode's base URL, http://127.0.0.1:<port>
	OcPassword string // opencode's HTTP Basic password
	PrefsDir   string // ~/.vramless, where app.json lives
	GPU        GPU
	Version    string // for /api/app/info
	OcVersion  string // for /api/app/info
	UI         fs.FS  // the interface
	Log        *slog.Logger
	Stack      Stack                                 // nil: none
	PickFolder func(context.Context) (string, error) // nil: no dialog
	OpenURL    func(url string) error                // nil: no browser
	UseProfile func(name string)                     // nil: the AWS profile isn't the app's to change
	Run        runFunc                               // nil: runProgram
}

type server struct {
	hostPort   string
	key        string
	session    string
	cookieName string
	proxy      *ocProxy
	prefs      *prefsStore
	gpus       *gpuCache
	version    string
	ocVersion  string
	ui         fs.FS
	log        *slog.Logger
	dir        string // ~/.vramless
	stack      Stack
	pickFolder func(context.Context) (string, error)
	openURL    func(url string) error
	useProfile func(name string)
	run        runFunc
	github     ghCache
}

func newServer(c serverConfig) *server {
	// The cookie's name holds the port: two app servers on two ports keep
	// two cookies, and neither reads the other's.
	port := c.HostPort
	if i := strings.LastIndex(port, ":"); i >= 0 {
		port = port[i+1:]
	}
	s := &server{
		hostPort:   c.HostPort,
		key:        c.Key,
		session:    c.Session,
		cookieName: "vramless_app_" + port,
		proxy:      newOcProxy(c.OcURL, c.OcPassword, c.Log),
		prefs:      newPrefsStore(filepath.Join(c.PrefsDir, "app.json")),
		gpus:       newGPUCache(c.GPU),
		version:    c.Version,
		ocVersion:  c.OcVersion,
		ui:         c.UI,
		log:        c.Log,
		dir:        c.PrefsDir,
		stack:      c.Stack,
		pickFolder: c.PickFolder,
		openURL:    c.OpenURL,
		useProfile: c.UseProfile,
		run:        c.Run,
	}
	if s.stack == nil {
		s.stack = noStack{}
	}
	if s.run == nil {
		s.run = runProgram
	}
	return s
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer carries these: the app is local and private, its files
	// are never cached, and nothing may frame it.
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")

	// The server can run commands on this computer, so these checks are
	// never optional: another Host is DNS rebinding, another Origin is a
	// page from elsewhere, and a state change from a cross-site page is
	// refused by Sec-Fetch-Site.
	if r.Host != s.hostPort {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.hostPort {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}

	// The one-time key in the window's URL: compared in constant time,
	// then exchanged for the cookie.
	if r.Method == http.MethodGet && r.URL.Path == "/" && r.URL.Query().Has("key") {
		s.handleKey(w, r, r.URL.Query().Get("key"))
		return
	}
	if !s.hasCookie(r) {
		http.Error(w, "not signed in", http.StatusUnauthorized)
		return
	}

	if route, ok := s.appRoutes()[r.URL.Path]; ok {
		if !methodIs(r, route.methods...) {
			methodNotAllowed(w)
			return
		}
		route.serve(w, r)
		return
	}
	switch {
	case r.URL.Path == "/api/app/info":
		if !methodIs(r, http.MethodGet, http.MethodHead) {
			methodNotAllowed(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"version": s.version, "opencode": s.ocVersion, "home": homeDir(), "copies": s.copiesDir()})
	case r.URL.Path == "/api/app/gpu":
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		writeJSON(w, http.StatusOK, s.gpus.get(r.Context()))
	case r.URL.Path == "/api/app/gpu/start" || r.URL.Path == "/api/app/gpu/stop":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.gpuAction(w, r, strings.TrimPrefix(r.URL.Path, "/api/app/gpu/"))
	case r.URL.Path == "/api/app/prefs":
		s.prefsHandler(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/oc/"):
		s.serveOc(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		http.NotFound(w, r)
	default:
		if !methodIs(r, http.MethodGet, http.MethodHead) {
			methodNotAllowed(w)
			return
		}
		// Windows reads the types from the registry, where another program may
		// have made .js plain text; with nosniff the page would then be empty.
		if t := uiTypes[path.Ext(r.URL.Path)]; t != "" {
			h.Set("Content-Type", t)
		}
		http.FileServerFS(s.ui).ServeHTTP(w, r)
	}
}

type appRoute struct {
	serve   http.HandlerFunc
	methods []string
}

// appRoutes are the app's own calls, beside the GPU and the preferences.
func (s *server) appRoutes() map[string]appRoute {
	get, post := []string{http.MethodGet}, []string{http.MethodPost}
	return map[string]appRoute{
		"/api/app/setup":        {s.setupHandler, []string{http.MethodGet, http.MethodPut}},
		"/api/app/scores":       {s.scoresHandler, get},
		"/api/app/usage":        {s.usageHandler, get},
		"/api/app/account":      {s.accountHandler, get},
		"/api/app/git":          {s.gitHandler, get},
		"/api/app/copy":         {s.copyHandler, post},
		"/api/app/github":       {s.githubHandler, get},
		"/api/app/github/pr":    {s.pullHandler, post},
		"/api/app/github/merge": {s.mergeHandler, post},
		"/api/app/folder":       {s.folderHandler, post},
		"/api/app/open":         {s.openHandler, post},
	}
}

func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// uiTypes are the types of the interface's files.
var uiTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".svg":   "image/svg+xml",
	".woff2": "font/woff2",
}

// handleKey answers GET /?key=<key>: the right key sets the cookie and
// answers 303 to /, a wrong one 401.
func (s *server) handleKey(w http.ResponseWriter, r *http.Request, key string) {
	if subtle.ConstantTimeCompare([]byte(key), []byte(s.key)) != 1 {
		http.Error(w, "wrong key", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: no Secure, since 127.0.0.1 has no TLS
		Name:     s.cookieName,
		Value:    s.session,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Path:     "/",
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// hasCookie reports whether the request carries the session cookie; the
// value is compared in constant time.
func (s *server) hasCookie(r *http.Request) bool {
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.session)) == 1
}

// gpuAction starts or stops the GPU. The call gets a context that outlives
// the request: the person may close the window while a start is under way.
// An error is 409 {"error"}.
func (s *server) gpuAction(w http.ResponseWriter, r *http.Request, action string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), gpuActionTimeout)
	defer cancel()
	var err error
	if action == "start" {
		err = s.gpus.start(ctx)
	} else {
		err = s.gpus.stop(ctx)
	}
	if err != nil {
		s.log.Debug("gpu action failed", slog.String("action", action), slog.String("error", err.Error()))
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *server) prefsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		p, err := s.prefs.load()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, p)
	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
		var p Prefs
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad preferences: " + err.Error()})
			return
		}
		before, _ := s.prefs.load() // a broken file has no projects to keep
		saved, err := validatePrefs(p, before.Projects)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.prefs.set(saved); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if s.useProfile != nil && saved.Profile != before.Profile {
			s.useProfile(saved.Profile)
			s.gpus.invalidate()
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		methodNotAllowed(w)
	}
}

// serveOc proxies /api/oc/<path> to opencode. The path is checked against
// the allow list first; anything else is 404.
func (s *server) serveOc(w http.ResponseWriter, r *http.Request) {
	if _, ok := ocAllowed(r); !ok {
		http.NotFound(w, r)
		return
	}
	// A prompt can carry a lot of context: 20 MiB, no more.
	if r.ContentLength > ocPromptBodyLimit {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "the prompt is too large"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, ocPromptBodyLimit)
	s.proxy.serve(w, r)
}

func methodIs(r *http.Request, methods ...string) bool {
	for _, m := range methods {
		if r.Method == m {
			return true
		}
	}
	return false
}

func methodNotAllowed(w http.ResponseWriter) {
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The headers are already out; nothing more to say.
		_ = err
	}
}
