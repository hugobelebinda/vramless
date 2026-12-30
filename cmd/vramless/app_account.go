package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awslogin"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/openrouter"
	"github.com/momoElbn/vramless/internal/version"
)

// awsFiles are the AWS CLI's files in the person's home.
func awsFiles() awslogin.Files {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return awslogin.Files{Home: home, Getenv: os.Getenv}
}

func awsProfile() string {
	if p := os.Getenv("AWS_PROFILE"); p != "" {
		return p
	}
	return "default"
}

// newSignIn is the app's sign-in to AWS. done is called when there is one.
func newSignIn(open func(string) error, profile, done func(string)) app.SignIn {
	if open == nil {
		return nil // no browser here
	}
	return &awslogin.Flow{
		Client: awslogin.Client{Open: open, Files: awsFiles()}, Profile: awsProfile,
		Done: func(name string) {
			profile(name)
			done(name)
		},
	}
}

// signedOut is why the credentials don't work, as the window says it, or nil
// when they do or when AWS can't be reached.
func (g *stackGPU) signedOut(ctx context.Context) error {
	clients, err := g.env.awsClients(ctx, config.Regions[0])
	if err == nil {
		_, err = awsx.Account(ctx, clients.STS)
	}
	var offline *net.OpError
	if err == nil || ctx.Err() != nil || errors.As(err, &offline) {
		return nil
	}
	slog.Warn("the AWS credentials don't work", slog.String("error", err.Error()))
	if awsFiles().Style(awsProfile()) == awslogin.StyleNone {
		return app.Needs{What: "aws", Text: "Connect your AWS account first"}
	}
	return app.Needs{What: "aws", Text: "Your AWS sign-in has ended"}
}

// orSignIn returns what to do about err: signing in, when that is why.
func (g *stackGPU) orSignIn(ctx context.Context, err error) error {
	if out := g.signedOut(ctx); out != nil {
		return out
	}
	return err
}

// ConnectOpenRouter has the person authorize Vramless at OpenRouter and stores
// the key in SSM, as `vramless init --provider openrouter` does.
func (g *stackGPU) ConnectOpenRouter(ctx context.Context) error {
	r, err := g.env.loadStack(g.flag)
	if err != nil {
		return err
	}
	if out := g.signedOut(ctx); out != nil {
		return out // the key would have no place to go
	}
	if g.env.frontier.browser == nil {
		return errors.New("there is no browser to connect OpenRouter in")
	}
	or := g.env.frontier.openRouter
	key, err := or.Connect(ctx, openrouter.ConnectOptions{
		Label: "vramless-" + r.name, Open: g.env.frontier.browser,
		PasteCode: func(context.Context) (string, error) { return "", errors.New("the browser didn't open") },
	})
	if err != nil {
		return err
	}
	if _, err := or.Key(ctx, key); err != nil {
		return fmt.Errorf("check the OpenRouter key: %w", err)
	}
	clients, err := g.env.awsClients(ctx, r.stack.Region)
	if err != nil {
		return err
	}
	if err := awsx.PutSecret(ctx, clients.SSM, awsx.OpenRouterKeyParam(r.name), "Vramless: the stack's OpenRouter key", r.name, version.Get().Version, key); err != nil {
		return err
	}
	if g.env.services(r.home).Installed(r.name) {
		_ = g.keepGateway(ctx, true) // it reads the key when it starts; the next Start tries again
	}
	return nil
}

// Remove runs `vramless down --remove`, or --purge with weights, in the
// background. The status says "stopping" until it ends.
func (g *stackGPU) Remove(ctx context.Context, weights bool) error {
	r, err := g.env.loadStack(g.flag)
	if err != nil {
		return err
	}
	if r.stack.IsTeam() {
		return errors.New("this GPU is your team's: `vramless down --remove` deletes it for everyone")
	}
	if out := g.signedOut(ctx); out != nil {
		return out
	}
	how := "--remove"
	if weights {
		how = "--purge"
	}
	ended, err := g.down("--stack", r.name, how, "--yes")
	if err != nil {
		return err
	}
	go func() {
		err := <-ended
		g.mu.Lock()
		g.stopping = false
		if err != nil {
			g.failure = err.Error()
		}
		g.mu.Unlock()
		// The scores were read for a stack that kept its region.
		_ = os.Remove(filepath.Join(filepath.Dir(g.log), "app-scores.json"))
	}()
	return nil
}
