package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain makes this test binary stand in for the gateway: a unit's ExecStart
// is `<executable> serve`, and with that argument it waits to be stopped.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
		fmt.Println("serving")
		<-stop
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// systemdManager is a manager on this machine's real systemd user session, and
// a stack name nobody uses. Its service is removed when the test ends.
func systemdManager(t *testing.T, name string) (Manager, Spec) {
	t.Helper()
	if os.Getenv("VRAMLESS_SYSTEMD_TEST") != "1" {
		t.Skip("set VRAMLESS_SYSTEMD_TEST=1 to install a service in your systemd user session")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := Manager{GOOS: "linux", Home: home, ConfigHome: os.Getenv("XDG_CONFIG_HOME"), Run: Exec}
	s := Spec{
		Stack:      fmt.Sprintf("test-%s-%d", name, os.Getpid()),
		Executable: exe,
		Env:        map[string]string{"VRAMLESS_STACK": "test"},
		LogPath:    filepath.Join(t.TempDir(), "gateway.log"),
	}
	t.Cleanup(func() {
		if err := m.Remove(context.Background(), s.Stack); err != nil {
			t.Errorf("clean up: %v", err)
		}
	})
	return m, s
}

func systemctl(t *testing.T, args ...string) string {
	t.Helper()
	// The error is dropped: is-enabled and show say what is wrong in their output.
	out, _ := exec.CommandContext(t.Context(), "systemctl", append([]string{"--user"}, args...)...).CombinedOutput() //nolint:gosec // G204: the test's own arguments
	return strings.TrimSpace(string(out))
}

// eventually waits for cond, and fails with the unit's state if it never holds.
func eventually(t *testing.T, unit, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("%s: not within 15 s\n%s", what, systemctl(t, "status", "--no-pager", unit))
}

func TestSystemdRunsRestartsAndRemoves(t *testing.T) {
	ctx := context.Background()
	m, s := systemdManager(t, "life")
	unit := m.Name(s.Stack)

	if err := m.Install(ctx, s); err != nil {
		t.Fatal(err)
	}
	eventually(t, unit, "running", func() bool { return m.Running(ctx, s.Stack) })
	if got := systemctl(t, "is-enabled", unit); got != "enabled" {
		t.Errorf("is-enabled = %q: it wouldn't start at the next login", got)
	}

	// Restart=on-failure brings a crashed gateway back.
	pid := systemctl(t, "show", "--value", "--property=MainPID", unit)
	systemctl(t, "kill", "--signal=KILL", unit)
	eventually(t, unit, "restarted after a crash", func() bool {
		now := systemctl(t, "show", "--value", "--property=MainPID", unit)
		return now != "0" && now != pid && m.Running(ctx, s.Stack)
	})

	// Installing again runs the service anew, so that it has the current binary.
	pid = systemctl(t, "show", "--value", "--property=MainPID", unit)
	if err := m.Install(ctx, s); err != nil {
		t.Fatal(err)
	}
	eventually(t, unit, "replaced by a second install", func() bool {
		now := systemctl(t, "show", "--value", "--property=MainPID", unit)
		return now != "0" && now != pid && m.Running(ctx, s.Stack)
	})

	if err := m.Remove(ctx, s.Stack); err != nil {
		t.Fatal(err)
	}
	if m.Running(ctx, s.Stack) || m.Installed(s.Stack) {
		t.Error("still running or installed")
	}
	if got := systemctl(t, "show", "--value", "--property=LoadState", unit); got != "not-found" {
		t.Errorf("LoadState = %q after the removal, want not-found", got)
	}
}

// The shell's $XDG_CONFIG_HOME is often not systemd's: a shell profile sets it
// after systemd has started.
func TestSystemdFindsTheUnitWhateverConfigHomeSays(t *testing.T) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(t *testing.T, m *Manager){
		"set in the shell only": func(t *testing.T, m *Manager) { m.ConfigHome = t.TempDir() },
		// As if systemd had another ~/.config: the unit isn't where it looks.
		"set for systemd only": func(t *testing.T, m *Manager) { m.Home = t.TempDir() },
		// ~/.config is a link to the folder where systemd looks: one file, two paths.
		"a link to systemd's folder": func(t *testing.T, m *Manager) {
			m.Home = t.TempDir()
			if err := os.Symlink(configDir, filepath.Join(m.Home, ".config")); err != nil {
				t.Fatal(err)
			}
		},
		// A unit that an earlier version enabled where systemd looks, and Vramless no longer writes.
		"after an earlier version": func(t *testing.T, m *Manager) {
			m.Home, m.ConfigHome = t.TempDir(), configDir
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, s := systemdManager(t, "config")
			unit := m.Name(s.Stack)
			links := []string{
				filepath.Join(configDir, "systemd", "user", unit),
				filepath.Join(configDir, "systemd", "user", "default.target.wants", unit),
			}
			if name == "after an earlier version" {
				old := m // its unit goes to ~/.config/systemd/user
				if err := old.Install(t.Context(), s); err != nil {
					t.Fatal(err)
				}
				s.Env["VRAMLESS_REGION"] = "new"
			}
			change(t, &m)
			t.Cleanup(func() {
				if err := m.Remove(context.Background(), s.Stack); err != nil {
					t.Errorf("clean up: %v", err)
				}
			})
			for range 2 { // `vramless up`, twice
				if err := m.Install(t.Context(), s); err != nil {
					t.Fatal(err)
				}
				eventually(t, unit, "running", func() bool { return m.Running(t.Context(), s.Stack) })
				if got, want := systemctl(t, "show", "--value", "--property=Environment", unit), s.Env["VRAMLESS_REGION"]; !strings.Contains(got, "VRAMLESS_REGION="+want) && want != "" {
					t.Errorf("the earlier unit runs: %s", got)
				}
				if got := systemctl(t, "is-enabled", unit); got != "enabled" && got != "linked" {
					t.Errorf("is-enabled = %q", got)
				}
				if _, err := os.Stat(links[1]); err != nil {
					t.Errorf("it won't start at the next login: %v", err)
				}
			}
			if err := m.Remove(t.Context(), s.Stack); err != nil {
				t.Fatal(err)
			}
			if m.Running(t.Context(), s.Stack) || m.Installed(s.Stack) {
				t.Error("still running or installed")
			}
			for _, link := range links {
				if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s is still there: %v", link, err)
				}
			}
		})
	}
}

// Someone deletes systemd's link to the unit while the gateway runs: systemd no
// longer finds the unit, and it still has to stop.
func TestSystemdStopsAUnitThatLostItsLink(t *testing.T) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	m, s := systemdManager(t, "lostlink")
	m.Home = t.TempDir() // not where systemd looks, so it is linked
	unit := m.Name(s.Stack)
	t.Cleanup(func() { _ = m.systemctl(context.Background(), "stop", unit) }) // if Remove didn't
	if err := m.Install(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	eventually(t, unit, "running", func() bool { return m.Running(t.Context(), s.Stack) })
	for _, link := range []string{unit, filepath.Join("default.target.wants", unit)} {
		if err := os.Remove(filepath.Join(configDir, "systemd", "user", link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Remove(t.Context(), s.Stack); err != nil {
		t.Fatal(err)
	}
	if m.Running(t.Context(), s.Stack) {
		t.Error("Remove succeeded and the service still runs")
	}
}

// What su, sudo and cron give a shell: the real systemctl, and no session.
func TestSystemdWithoutASession(t *testing.T) {
	_, s := systemdManager(t, "nosession")
	for _, k := range []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, "") // puts it back after the test
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	m := Manager{GOOS: "linux", Home: t.TempDir(), Run: Exec}
	if err := m.Install(t.Context(), s); !errors.Is(err, errNoSession) {
		t.Errorf("Install: %v, want %v", err, errNoSession)
	}
	if m.Installed(s.Stack) {
		t.Error("the unit file was left behind")
	}
}

// systemd splits words, and expands % and $, in the lines the unit is made of.
func TestSystemdPathsWithSpecialCharacters(t *testing.T) {
	ctx := context.Background()
	m, s := systemdManager(t, "path")
	dir := filepath.Join(t.TempDir(), "a b")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "vram$less%")
	copyFile(t, s.Executable, exe)
	s.Executable = exe
	s.LogPath = filepath.Join(dir, "100%", "gateway.log")
	s.Env["AWS_PROFILE"] = `me & "you" $HOME 100%`

	if err := m.Install(ctx, s); err != nil {
		t.Fatal(err)
	}
	unit := m.Name(s.Stack)
	eventually(t, unit, "running", func() bool { return m.Running(ctx, s.Stack) })
	eventually(t, unit, "writing its log", func() bool {
		data, err := os.ReadFile(s.LogPath)
		return err == nil && strings.Contains(string(data), "serving")
	})

	pid := systemctl(t, "show", "--value", "--property=MainPID", unit)
	env, err := os.ReadFile(filepath.Join("/proc", pid, "environ"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "\x00AWS_PROFILE=" + s.Env["AWS_PROFILE"] + "\x00"; !strings.Contains("\x00"+string(env), want) {
		t.Errorf("the service's environment doesn't hold AWS_PROFILE=%s", s.Env["AWS_PROFILE"])
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700) //nolint:gosec // G302: a program has to be executable
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
