package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/momoElbn/vramless/bench/results"
	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/opencode"
	"github.com/momoElbn/vramless/internal/private"
	"github.com/momoElbn/vramless/internal/tf"
	"github.com/momoElbn/vramless/internal/version"
)

// newAppCmd opens the desktop app. run is a parameter so that the tests
// replace app.Run with a capture; nothing here starts a real window.
func newAppCmd(load catalogLoader, env cloudEnv) *cobra.Command {
	return appCmd(load, env, app.Run)
}

func appCmd(load catalogLoader, env cloudEnv, run func(context.Context, app.Options) error) *cobra.Command {
	var stack string
	var background bool
	var windowPipe bool
	cmd := &cobra.Command{
		Use:   "app",
		Short: "Open the desktop app",
		Long: `Opens the desktop app: a window of its own, with opencode and the stack's
GPU behind it. The window starts and stops the GPU; with --background, which
the Start menu, the Dock and the applications menu use, everything goes to
~/.vramless/app.log instead of a terminal.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if windowPipe {
				// The window runs already and talks to this command over the
				// pipe: there is no terminal to show anything in.
				background = true
			}
			if background {
				// A program started from the Dock or an applications menu has
				// none of what the person's shell sets: load it first.
				loadShellEnv(context.Background())
			}
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if background {
				// Started without a terminal: stdout, stderr and the log all
				// go to one owner-only file.
				hideConsole()
				logFile, err := appLogFile(env)
				if err != nil {
					return err
				}
				defer logFile.Close()
				cmd.SetOut(logFile)
				cmd.SetErr(logFile)
				slog.SetDefault(slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelWarn})))
				out, errOut = logFile, logFile
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			// The window is made before the steps of runApp that can fail, so
			// that their error can reach the person through it.
			win, err := appWindow(env, windowPipe)
			if err != nil {
				return err
			}
			err = runApp(ctx, out, errOut, load, env, stack, run, win)
			if err != nil && background && !errors.Is(err, context.Canceled) {
				// The person who started it has no terminal to see it in.
				fmt.Fprintln(out, err)
				win.Fail(err.Error())  // macOS and Linux
				showError(err.Error()) // Windows
			}
			return err
		},
	}
	cmd.Flags().StringVar(&stack, "stack", "", "stack to open (default VRAMLESS_STACK, else dev)")
	cmd.Flags().BoolVar(&background, "background", false, "start without a terminal, as the Start menu does")
	_ = cmd.Flags().MarkHidden("background") // it exists: the line above made it
	cmd.Flags().BoolVar(&windowPipe, "window-pipe", false, "talk to the window that started the app")
	_ = cmd.Flags().MarkHidden("window-pipe")
	return cmd
}

// appLogFile is where --background sends stdout, stderr and the log.
func appLogFile(env cloudEnv) (*os.File, error) {
	home, err := env.home()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".vramless")
	if err := private.MkdirAll(dir); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	return os.OpenFile(filepath.Join(dir, "app.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
}

func runApp(ctx context.Context, out, errOut io.Writer, load catalogLoader, env cloudEnv, flag string,
	run func(context.Context, app.Options) error, win *app.Window) error {
	v, err := opencode.DetectVersion(ctx, env.look, env.run)
	if errors.Is(err, opencode.ErrNotInstalled) {
		return fmt.Errorf("%w: the app needs opencode %d.x (https://opencode.ai/docs)", err, opencode.SupportedMajor)
	}
	if err != nil {
		return fmt.Errorf("find the opencode version: %w", err)
	}
	if err := v.Check(); err != nil {
		return fmt.Errorf("%w; install opencode %d.x", err, opencode.SupportedMajor)
	}
	path, err := env.look("opencode")
	if err != nil {
		return fmt.Errorf("find opencode: %w", err)
	}
	home, err := env.home()
	if err != nil {
		return fmt.Errorf("home directory: %w", err)
	}
	dir := filepath.Join(home, ".vramless")
	original, wasSet := os.LookupEnv("AWS_PROFILE")
	profile := useProfile(original, wasSet)
	if saved := app.SavedProfile(dir); saved != "" {
		profile(saved)
	}
	environ, note := gpuEnviron(ctx, env, load, flag)
	if note != "" {
		fmt.Fprintln(out, note)
	}
	gpu := newStackGPU(env, load, flag)
	gpu.coding = results.NewestCoding
	reload := make(chan []string, 1)
	var mu sync.Mutex
	gpu.started = func() {
		mu.Lock()
		defer mu.Unlock()
		// The first start makes the key opencode sends, and a change of model
		// another model: opencode needs both in its environment.
		if next, _ := gpuEnviron(ctx, env, load, flag); !slices.Equal(next, environ) {
			environ = next
			select {
			case reload <- next:
			case <-ctx.Done():
			}
		}
	}
	return run(ctx, app.Options{
		Version:         version.Get().String(),
		Opencode:        path,
		OpencodeVersion: v.String(),
		Environ:         environ,
		Reload:          reload,
		GPU:             gpu,
		Stack:           gpu,
		PickFolder:      win.PickFolder,
		OpenURL:         env.frontier.browser,
		UseProfile:      profile,
		Dir:             dir,
		Open:            win.Open,
		Logger:          slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Out:             out,
	})
}

// gpuEnviron is env's environment with the stack's key and model for one
// opencode process, when the stack is deployed or has no GPU. opencode starts
// even without AWS: any failure leaves the plain environment, with a line
// saying why. The key never goes to Out.
func gpuEnviron(ctx context.Context, env cloudEnv, load catalogLoader, flag string) ([]string, string) {
	plain := env.environ()
	r, err := env.loadStack(flag)
	if err != nil {
		return plain, "" // no stack at all: nothing to open the GPU's model with
	}
	_, isUp, derr := tf.Deployed(r.dir)
	if derr != nil {
		isUp = false
	}
	if !isUp && !r.stack.NoGPU() {
		return plain, ""
	}
	warn := func(err error) ([]string, string) {
		return plain, fmt.Sprintf("The app opens without your GPU's model: %v", err)
	}
	kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	clients, err := env.awsClients(kctx, r.stack.Region)
	if err != nil {
		return warn(err)
	}
	key, err := awsx.ReadAPIKey(kctx, clients.SSM, r.name)
	if err != nil {
		return warn(err)
	}
	// opencode's names are <provider>/<model>, and the gateway's own names start
	// with vramless/ too, as in runUp.
	model, planModel := "", ""
	if r.stack.NoGPU() {
		model = "vramless/" + hybridServedName(r.stack.Fallback)
	} else {
		m, err := findModel(load, r.stack.Model)
		if err != nil {
			return warn(err)
		}
		model = "vramless/" + servedName(m)
		if r.stack.Hybrid != config.HybridOff {
			planModel = "vramless/" + hybridServedName(r.stack.Hybrid)
		}
	}
	environ, err := opencodeEnviron(plain, key, model, planModel)
	if err != nil {
		return environ, "warning: " + err.Error() // it holds the key; only the model isn't selected
	}
	return environ, ""
}
