package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/api"
	"github.com/momoElbn/vramless/internal/awslogin"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/backend"
	"github.com/momoElbn/vramless/internal/version"
)

// signInRecheck is how often a gateway that started signed out tries again.
const signInRecheck = 2 * time.Second

// signInWatch follows whether the gateway's AWS credentials work (D81). Every
// call to AWS goes through begin, so that a sign-in that has ended is logged
// once, with what fixes it, and once more when it works again.
type signInWatch struct {
	logger *slog.Logger
	why    func() string // what happened and what fixes it

	mu      sync.Mutex
	ended   bool
	changes int // how many times ended changed
}

// begin is called when a call to AWS begins, and what it returns when the call
// ends. That gives the call's error back, as a *backend.SignInError when the
// credentials are why.
func (w *signInWatch) begin() func(error) error {
	w.mu.Lock()
	began := w.changes
	w.mu.Unlock()
	return func(err error) error {
		if err == nil {
			if w.learn(began, false) {
				w.logger.Info("the AWS sign-in works again")
			}
			return nil
		}
		if !awsx.SignedOut(err) {
			return err
		}
		out := &backend.SignInError{Msg: w.why(), Err: err}
		if w.learn(began, true) {
			w.logger.Error(out.Msg, slog.String("error", err.Error()))
		}
		return out
	}
}

// learn takes what a call found and reports whether that is new. A call that
// began before the last change says nothing about now: one that AWS refused
// can end just after the person has signed in and another call has worked.
func (w *signInWatch) learn(began int, ended bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if began != w.changes || ended == w.ended {
		return false
	}
	w.ended = ended
	w.changes++
	return true
}

// signInFix says that the AWS sign-in has ended and how to sign in again, for
// where the profile's credentials come from.
func signInFix(files awslogin.Files, profile string) string {
	if os.Getenv("AWS_ACCESS_KEY_ID") != "" || os.Getenv("AWS_ACCESS_KEY") != "" {
		return "AWS refuses the keys set in the gateway's environment (AWS_ACCESS_KEY_ID)"
	}
	flag := ""
	if profile != "default" {
		flag = " --profile " + profile
	}
	const ended = "your AWS sign-in has ended: sign in again in the Vramless app, or run "
	switch files.Style(profile) {
	case awslogin.StyleCompany:
		return ended + "`aws sso login" + flag + "`"
	case awslogin.StyleConsole:
		return ended + "`aws login" + flag + "`"
	case awslogin.StyleOther:
		return fmt.Sprintf("AWS refuses the credentials of your profile %q: renew them", profile)
	}
	return fmt.Sprintf("the profile %q has no AWS sign-in: connect your AWS account in the Vramless app, or run `aws configure sso%s`", profile, flag)
}

// awaitSignIn reads the stack's API key. A gateway that starts signed out, as
// after a restart of the computer, can't know the key: it listens and answers
// every request with why, until the key can be read.
func awaitSignIn(ctx context.Context, clients *awsx.Clients, stack string, listen func() (net.Listener, error)) (string, error) {
	key, err := awsx.ReadAPIKey(ctx, clients.SSM, stack)
	out := backend.NeedsSignIn(err)
	if out == nil {
		return key, err
	}
	ln, err := listen()
	if err != nil {
		return "", fmt.Errorf("gateway: %w", err)
	}
	srv := &http.Server{Handler: api.SignedOut(out, stack, version.Get().Version), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	defer srv.Close()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case err := <-served:
			return "", fmt.Errorf("gateway: %w", err)
		case <-time.After(signInRecheck):
		}
		key, err := awsx.ReadAPIKey(ctx, clients.SSM, stack)
		var offline net.Error
		if backend.NeedsSignIn(err) == nil && !errors.As(err, &offline) {
			return key, err
		}
	}
}
