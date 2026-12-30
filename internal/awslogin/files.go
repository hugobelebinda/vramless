package awslogin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/momoElbn/vramless/internal/private"
)

// Files are the AWS CLI's own: ~/.aws/config, ~/.aws/credentials and the
// caches, or where AWS's variables put them.
type Files struct {
	Home   string
	Getenv func(string) string
}

// Style is how a profile gets its credentials.
type Style string

const (
	StyleNone    Style = ""        // the profile has none, or isn't there
	StyleConsole Style = "console" // Client.Console, or `aws login`
	StyleCompany Style = "company" // IAM Identity Center
	StyleOther   Style = "other"   // access keys, a role, a program: the person's own setup
)

func (f Files) path(env, name string) string {
	if p := f.Getenv(env); p != "" {
		return p
	}
	return filepath.Join(f.Home, ".aws", name)
}

func (f Files) config() string      { return f.path("AWS_CONFIG_FILE", "config") }
func (f Files) credentials() string { return f.path("AWS_SHARED_CREDENTIALS_FILE", "credentials") }

func profileSection(profile string) string {
	if profile == "default" {
		return "default"
	}
	return "profile " + profile
}

// Profiles are the names in both files, in their order, without reading a key.
func (f Files) Profiles() []string {
	names := []string{}
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, s := range readINI(f.config()) {
		if name, ok := strings.CutPrefix(s.name, "profile "); ok {
			add(strings.TrimSpace(name))
		} else if s.name == "default" {
			add(s.name)
		}
	}
	for _, s := range readINI(f.credentials()) {
		add(s.name)
	}
	return names
}

func (f Files) get(profile, key string) string {
	return readINI(f.config()).get(profileSection(profile), key)
}

// Style says how the profile gets its credentials.
func (f Files) Style(profile string) Style {
	if readINI(f.credentials()).get(profile, "aws_access_key_id") != "" {
		return StyleOther
	}
	for _, key := range []string{"aws_access_key_id", "role_arn", "credential_process", "web_identity_token_file", "credential_source"} {
		if f.get(profile, key) != "" {
			return StyleOther
		}
	}
	switch {
	case f.get(profile, "sso_session") != "" || f.get(profile, "sso_start_url") != "":
		return StyleCompany
	case f.get(profile, "login_session") != "":
		return StyleConsole
	}
	return StyleNone
}

// Portal is the company sign-in the profile uses.
func (f Files) Portal(profile string) Portal {
	if session := f.get(profile, "sso_session"); session != "" {
		ini := readINI(f.config())
		return Portal{Session: session, URL: ini.get("sso-session "+session, "sso_start_url"), Region: ini.get("sso-session "+session, "sso_region")}
	}
	// The old kind has no session: its sign-in is kept under the address.
	address := f.get(profile, "sso_start_url")
	return Portal{Session: address, URL: address, Region: f.get(profile, "sso_region")}
}

// Free reports whether a sign-in of this style may be written to the profile:
// it never replaces a setup of another kind.
func (f Files) Free(profile string, style Style) error {
	if now := f.Style(profile); now != StyleNone && now != style {
		return fmt.Errorf("the AWS profile %q is set up in another way", profile)
	}
	return nil
}

// Target is the profile a new sign-in goes to: the one in use when it is free
// or of the same style, so that `vramless` in a terminal finds it too, else one
// of Vramless's own.
func (f Files) Target(current string, style Style) string {
	if current == "" {
		current = "default"
	}
	for i, name := 1, current; ; i++ {
		if f.Free(name, style) == nil {
			return name
		}
		name = "vramless"
		if i > 1 {
			name = fmt.Sprintf("vramless-%d", i)
		}
	}
}

type setting struct{ key, value string }

type section struct {
	name     string
	settings []setting
}

type ini []section

func (all ini) get(name, key string) string {
	value := ""
	for _, s := range all {
		if s.name != name {
			continue
		}
		for _, kv := range s.settings {
			if kv.key == key {
				value = kv.value // the last one counts
			}
		}
	}
	return value
}

// readINI reads what the AWS CLI would; a file that isn't there is empty.
func readINI(path string) ini {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var all ini
	for line := range strings.Lines(string(data)) {
		if name, ok := header(line); ok {
			all = append(all, section{name: name})
			continue
		}
		key, value, ok := assignment(line)
		if ok && len(all) > 0 {
			last := &all[len(all)-1]
			last.settings = append(last.settings, setting{key, value})
		}
	}
	return all
}

func header(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") {
		return "", false
	}
	name, _, ok := strings.Cut(line[1:], "]")
	name = strings.ReplaceAll(name, `"`, "") // [profile "a name"]
	return strings.Join(strings.Fields(name), " "), ok
}

// assignment reads "key = value". A nested or a comment line isn't one.
func assignment(line string) (key, value string, ok bool) {
	if line == "" || strings.ContainsAny(line[:1], " \t#;") {
		return "", "", false
	}
	key, value, ok = strings.Cut(line, "=")
	return strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value), ok
}

// set changes the settings of a section of ~/.aws/config, which it adds when it
// isn't there. Everything else in the file, comments too, stays as it is.
func (f Files) set(name string, settings []setting) error {
	path := f.config()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	left := slices.Clone(settings)
	var out []string
	inside, end, found := false, 0, false // end: after the section's last line that isn't blank
	flush := func() {
		if inside && len(left) > 0 {
			var add []string
			for _, s := range left {
				add = append(add, s.key+" = "+s.value+eol)
			}
			out = slices.Insert(out, end, add...)
			left = nil
		}
	}
	for line := range strings.Lines(string(data)) {
		if !strings.HasSuffix(line, "\n") {
			line += eol
		}
		if h, ok := header(line); ok {
			flush()
			inside = h == name && !found
			found = found || inside
		} else if key, _, ok := assignment(line); ok && inside {
			if i := slices.IndexFunc(left, func(s setting) bool { return s.key == key }); i >= 0 {
				line = left[i].key + " = " + left[i].value + eol
				left = slices.Delete(left, i, i+1)
			}
		}
		out = append(out, line)
		if inside && strings.TrimSpace(line) != "" {
			end = len(out)
		}
	}
	flush()
	if !found {
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, eol)
		}
		out = append(out, "["+name+"]"+eol)
		inside, end = true, len(out)
		flush()
	}
	return writeFile(path, []byte(strings.Join(out, "")))
}

// saveToken writes a sign-in to the AWS CLI's cache, for the owner's eyes only.
func (f Files) saveToken(kind, name string, token any) error {
	dir := filepath.Join(f.Home, ".aws", kind, "cache")
	if p := f.Getenv("AWS_LOGIN_CACHE_DIRECTORY"); kind == "login" && p != "" {
		dir = p
	}
	data, err := json.Marshal(token)
	if err != nil {
		return fmt.Errorf("save the sign-in: %w", err)
	}
	return writeFile(filepath.Join(dir, name+".json"), data)
}

// writeFile replaces the file in one step, readable by its owner only.
func writeFile(path string, data []byte) error {
	// A config that is a link (dotfiles in a repository) stays one.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := private.MkdirAll(dir); err != nil {
			return fmt.Errorf("make %s: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".vramless-*") // 0600
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
