// Package tools installs the programs the desktop app works with, when the
// person doesn't have them: opencode, which runs the agents, and gh, GitHub's
// command line tool (docs/decisions.md, D45).
//
// Each is one pinned version from its maker's own GitHub release, checked
// against the SHA-256 below before anything is unpacked. It goes to
// ~/.vramless/tools: nothing else on the computer changes, and the person's own
// copy, when there is one, is used instead.
package tools

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/momoElbn/vramless/internal/private"
)

// Tool is a program at a pinned version.
type Tool struct {
	Name    string
	Version string
	files   map[string]file // by GOOS/GOARCH
}

type file struct {
	url     string
	sha256  string
	program string // its path in the archive
}

const (
	opencodeVersion = "2.6.7"
	opencodeAt      = "https://github.com/anomalyco/opencode/releases/download/v" + opencodeVersion + "/opencode-"
	ghVersion       = "2.108.0"
	ghAt            = "https://github.com/cli/cli/releases/download/v" + ghVersion + "/gh_" + ghVersion + "_"
)

// Opencode is the release that the app was tested with. The x64 builds are the
// "baseline" ones, which run on every x64 processor.
//
// To move to another version: change it, take the sums from the release's
// SHA256SUMS, and run the app's checks with it (docs/desktop.md).
var Opencode = Tool{Name: "opencode", Version: opencodeVersion, files: map[string]file{
	"darwin/arm64":  {opencodeAt + "darwin-arm64.zip", "d9e33dc8611784f98bfdf290a43fa3cd08c6c3da81e241bea583fe09c728ce51", "opencode"},
	"darwin/amd64":  {opencodeAt + "darwin-x64-baseline.zip", "f903b6fc3554c1531b8425da925681b14f29a489ca35858851731ed85d7754f1", "opencode"},
	"linux/arm64":   {opencodeAt + "linux-arm64.tar.gz", "0dfa90d9c80b232d017b6d14432306e47ed491eb9e99efdf2a8c2b4e261ee184", "opencode"},
	"linux/amd64":   {opencodeAt + "linux-x64-baseline.tar.gz", "528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217", "opencode"},
	"windows/arm64": {opencodeAt + "windows-arm64.zip", "bef0125416678332c391f9ef3f806b4b83961350572017f8639c6ded2660c385", "opencode.exe"},
	"windows/amd64": {opencodeAt + "windows-x64-baseline.zip", "3c983d26dba540fd984ba5c49af219ac5dc59067ee45ed3b293e500b6dbd3ea6", "opencode.exe"},
}}

// GitHub is gh.
var GitHub = Tool{Name: "gh", Version: ghVersion, files: map[string]file{
	"darwin/arm64":  {ghAt + "macOS_arm64.zip", "1d64e18a3b08c9c22109179b4c7e71efee59851afdcf36a67f0dbedbb77dc509", "gh_" + ghVersion + "_macOS_arm64/bin/gh"},
	"darwin/amd64":  {ghAt + "macOS_amd64.zip", "6cbee34b495083414c5d24539741b1cd0628ac96f8ee1007ca205f1a4a3f50c4", "gh_" + ghVersion + "_macOS_amd64/bin/gh"},
	"linux/arm64":   {ghAt + "linux_arm64.tar.gz", "46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02", "gh_" + ghVersion + "_linux_arm64/bin/gh"},
	"linux/amd64":   {ghAt + "linux_amd64.tar.gz", "09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e", "gh_" + ghVersion + "_linux_amd64/bin/gh"},
	"windows/arm64": {ghAt + "windows_arm64.zip", "b5c83ab9c836e89ebbe779902495565903b9eddf98688c7bf4af8898693c087e", "bin/gh.exe"},
	"windows/amd64": {ghAt + "windows_amd64.zip", "fbf16c540c4c167fd0b55da15e52cd62ee47a36bdb54e3092583699eff301ef7", "bin/gh.exe"},
}}

// Dir is where the tools are, under the person's home.
func Dir(home string) string { return filepath.Join(home, ".vramless", "tools") }

// Path is where a tool is, or would be, in dir.
func Path(dir, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name)
}

// maxArchive is more than any of the archives: a download never fills the disk.
const maxArchive = 512 << 20

// maxProgram is more than any of the programs in them.
const maxProgram = 1 << 30

// Install downloads the tool, checks it, and puts it in dir. progress is
// called as the download goes on, with the bytes so far and in all (0 when the
// server doesn't say); it may be nil.
func Install(ctx context.Context, t Tool, dir string, progress func(done, total int64)) (string, error) {
	f, ok := t.files[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return "", fmt.Errorf("there is no %s for %s/%s", t.Name, runtime.GOOS, runtime.GOARCH)
	}
	if err := private.MkdirAll(dir); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".new-*") // on the same disk, so that the last step is a rename
	if err != nil {
		return "", fmt.Errorf("install %s: %w", t.Name, err)
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "archive")
	if err := Download(ctx, f.url, f.sha256, archive, progress); err != nil {
		return "", fmt.Errorf("download %s: %w", t.Name, err)
	}
	program := filepath.Join(tmp, "program")
	unpack := unzip
	if strings.HasSuffix(f.url, ".tar.gz") {
		unpack = untar
	}
	if err := unpack(archive, f.program, program); err != nil {
		return "", fmt.Errorf("unpack %s: %w", t.Name, err)
	}
	path := Path(dir, t.Name)
	// Windows doesn't replace a program that runs, but lets it be renamed.
	old := filepath.Join(tmp, "old")
	replaced := os.Rename(path, old) == nil
	if err := os.Rename(program, path); err != nil {
		if replaced {
			_ = os.Rename(old, path)
		}
		return "", fmt.Errorf("install %s: %w", t.Name, err)
	}
	return path, nil
}

// Download puts the file at url in path, a new file, and fails when its checksum
// isn't sum: a SHA-256, or a SHA-512 when it is that long. progress is as for Install.
func Download(ctx context.Context, url, sum, path string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	if len(sum) == hex.EncodedLen(sha512.Size) {
		hash = sha512.New()
	}
	count := &counter{total: max(resp.ContentLength, 0), report: progress}
	n, err := io.Copy(io.MultiWriter(out, hash, count), io.LimitReader(resp.Body, maxArchive+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); n > maxArchive || got != sum {
		return errors.New("the file isn't the one that was expected (its checksum differs), so it wasn't installed")
	}
	return nil
}

type counter struct {
	done, total int64
	report      func(done, total int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.done += int64(len(p))
	if c.report != nil {
		c.report(c.done, c.total)
	}
	return len(p), nil
}

// unzip writes one file of a zip archive to path, as a program.
func unzip(archive, name, path string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer r.Close()
	in, err := r.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeProgram(path, in)
}

// untar writes one file of a tar.gz archive to path, as a program.
func untar(archive, name, path string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("there is no %s in it", name)
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg && strings.TrimPrefix(h.Name, "./") == name {
			return writeProgram(path, r)
		}
	}
}

func writeProgram(path string, in io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700) //nolint:gosec // G302: a program, for its owner
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, maxProgram+1))
	if err == nil && n > maxProgram {
		err = errors.New("the program is larger than it can be")
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
