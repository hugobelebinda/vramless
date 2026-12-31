package main

import (
	"context"
	"crypto/sha1" //nolint:gosec // G505: the name AWS's tools give the token's file
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/momoElbn/vramless/internal/awslogin"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/backend"
)

// ssoAWS is as much of AWS as a gateway with its GPU off asks for, behind a
// profile that signs in with IAM Identity Center. The calls go through the
// real SDK, so that the test sees the errors it really gives.
type ssoAWS struct {
	home string

	mu      sync.Mutex
	ends    time.Time // of the session
	desired string    // the last DesiredCapacity asked for
	group   int       // looks at the group
}

const ssoPortal = "https://example.awsapps.com/start"

func newSSOAWS(t *testing.T, home string) *ssoAWS {
	t.Helper()
	a := &ssoAWS{home: home}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK"} {
		t.Setenv(name, "")
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, ".aws", "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, ".aws", "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "work")
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_ENDPOINT_URL_SSO", srv.URL) // the general one leaves the portal at AWS
	a.write(t, "config", "[profile work]\nsso_start_url = "+ssoPortal+"\nsso_region = ca-central-1\nsso_account_id = 111122223333\nsso_role_name = Admin\n")
	return a
}

func (a *ssoAWS) write(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(a.home, ".aws", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// signIn writes a session that ends at the given time, as `aws sso login` does.
// AWS takes a new session only once its file is written, and refuses one that
// has ended before: a call never works while the file still says the opposite.
func (a *ssoAWS) signIn(t *testing.T, end time.Time) {
	t.Helper()
	ends := func() {
		a.mu.Lock()
		a.ends = end
		a.mu.Unlock()
	}
	if time.Now().After(end) {
		ends()
	} else {
		defer ends()
	}
	sum := sha1.Sum([]byte(ssoPortal)) //nolint:gosec // G401: see the import
	a.write(t, "sso/cache/"+hex.EncodeToString(sum[:])+".json",
		fmt.Sprintf(`{"startUrl":%q,"region":"ca-central-1","accessToken":"token","expiresAt":%q}`, ssoPortal, end.UTC().Format(time.RFC3339)))
}

func (a *ssoAWS) looks() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.group
}

func (a *ssoAWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	a.mu.Lock()
	ended := time.Now().After(a.ends)
	a.mu.Unlock()
	switch asked := string(body); {
	case ended && strings.HasPrefix(r.URL.Path, "/federation/credentials"):
		w.Header().Set("X-Amzn-ErrorType", "UnauthorizedException")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"Session token not found or invalid"}`)
	case ended && r.Header.Get("X-Amz-Target") != "":
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"__type":"ExpiredTokenException","message":"The security token included in the request is expired"}`)
	case ended:
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<ErrorResponse><Error><Type>Sender</Type><Code>ExpiredToken</Code><Message>The security token included in the request is expired</Message></Error><RequestId>1</RequestId></ErrorResponse>`)
	case strings.HasPrefix(r.URL.Path, "/federation/credentials"):
		// The keys would last an hour more than the session.
		_, _ = fmt.Fprintf(w, `{"roleCredentials":{"accessKeyId":"AKID%d","secretAccessKey":"test","sessionToken":"test","expiration":%d}}`, time.Now().UnixNano(), time.Now().Add(time.Hour).UnixMilli())
	case strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".GetParameter"):
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = io.WriteString(w, `{"Parameter":{"Name":"key","Type":"SecureString","Value":"k"}}`)
	case strings.Contains(asked, "Action=DescribeAutoScalingGroups"):
		a.mu.Lock()
		a.group++
		a.mu.Unlock()
		_, _ = io.WriteString(w, `<DescribeAutoScalingGroupsResponse xmlns="http://autoscaling.amazonaws.com/doc/2011-01-01/"><DescribeAutoScalingGroupsResult><AutoScalingGroups><member><AutoScalingGroupName>vramless-dev-gpu</AutoScalingGroupName><MinSize>0</MinSize><MaxSize>1</MaxSize><DesiredCapacity>0</DesiredCapacity></member></AutoScalingGroups></DescribeAutoScalingGroupsResult></DescribeAutoScalingGroupsResponse>`)
	case strings.Contains(asked, "Action=SetDesiredCapacity"):
		a.mu.Lock()
		a.desired = asked
		a.mu.Unlock()
		_, _ = io.WriteString(w, `<SetDesiredCapacityResponse xmlns="http://autoscaling.amazonaws.com/doc/2011-01-01/"/>`)
	case strings.Contains(asked, "Action=GetCallerIdentity"):
		_, _ = io.WriteString(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Account>111122223333</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// Issue #11: the gateway of a person whose session ends says so once, tells
// the client what to do, and goes on by itself after `aws sso login`. This one
// starts signed out, as after a restart of the computer.
func TestServeSaysThatTheSignInEnded(t *testing.T) {
	h := newHarness(t)
	writeConfig(t, h.home, "stacks: {dev: {model: dev-tiny, cold_policy: error, fallback: off}}\n")
	cloud := newSSOAWS(t, h.home)
	h.env.aws = awsx.Load
	cloud.signIn(t, time.Now().Add(-time.Hour))

	addrs := make(chan string, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log := filepath.Join(h.home, "gateway.log")
	done := make(chan error, 1)
	go func() {
		cmd := newServeCmd(h.load, localListen(addrs), h.env)
		cmd.SetArgs([]string{"--log-file", log})
		done <- cmd.ExecuteContext(ctx)
	}()
	next := func() string {
		select {
		case addr := <-addrs:
			return "http://" + addr
		case err := <-done:
			t.Fatalf("serve ended: %v", err)
		case <-time.After(10 * time.Second):
			b, _ := os.ReadFile(log)
			t.Fatalf("the gateway doesn't listen:\n%s", b)
		}
		return ""
	}
	chat := func(base string) string {
		return fetch(t, "k", http.MethodPost, base+"/v1/chat/completions", `{"model":"dev-tiny"}`)
	}
	const says = "your AWS sign-in has ended: sign in again in the Vramless app, or run `aws sso login --profile work`"

	base := next()
	if body := chat(base); !strings.Contains(body, `"message":"`+says+`"`) || !strings.Contains(body, `"aws_sign_in"`) {
		t.Errorf("a request to a gateway that started signed out: %s", body)
	}
	if body := fetch(t, "", http.MethodGet, base+"/healthz", ""); !strings.Contains(body, `"stack":"dev"`) || !strings.Contains(body, `"aws_sign_in"`) {
		t.Errorf("healthz: %s", body)
	}

	// The person signs in: the same process serves the stack.
	cloud.signIn(t, time.Now().Add(time.Hour))
	base = next()
	if body := chat(base); !strings.Contains(body, "the GPU is off; it is being started") {
		t.Errorf("a request once signed in: %s", body)
	}
	cloud.mu.Lock()
	if !strings.Contains(cloud.desired, "DesiredCapacity=1") {
		t.Errorf("the GPU wasn't woken: %q", cloud.desired)
	}
	cloud.mu.Unlock()

	// It ends again while the gateway runs, and comes back.
	cloud.signIn(t, time.Now().Add(-time.Hour))
	wait(t, "a request to say why", func() bool { return strings.Contains(chat(base), `"message":"the GPU can't be started: `+says+`"`) })
	cloud.signIn(t, time.Now().Add(time.Hour))
	wait(t, "the gateway to go on", func() bool { return strings.Contains(chat(base), "the GPU is ") })
	seen := cloud.looks()
	wait(t, "the gateway to look at the group", func() bool { return cloud.looks() > seen })

	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for line := range strings.Lines(string(b)) {
		if !strings.Contains(line, `"msg":"request"`) {
			kept = append(kept, line)
		}
	}
	lines := strings.Join(kept, "")
	if n := strings.Count(lines, `"level":"ERROR","msg":"`+says); n != 2 {
		t.Errorf("logged %d times that the sign-in ended, want once each time:\n%s", n, lines)
	}
	if n := strings.Count(lines, "the AWS sign-in works again"); n != 2 {
		t.Errorf("logged %d times that it works again, want 2:\n%s", n, lines)
	}
	for _, noise := range []string{"check the GPU", "wake the GPU", "look up the account"} {
		if strings.Contains(lines, noise) {
			t.Errorf("the log also has %q:\n%s", noise, lines)
		}
	}
}

func TestSignInWatchLeavesOtherErrorsAlone(t *testing.T) {
	var out strings.Builder
	w := &signInWatch{logger: slog.New(slog.NewTextHandler(&out, nil)), why: func() string { return "sign in" }}
	denied := &smithy.GenericAPIError{Code: "AccessDenied", Message: "no"}
	if err := w.begin()(denied); !errors.Is(err, denied) || backend.NeedsSignIn(err) != nil || out.Len() != 0 {
		t.Errorf("see = %v, log %q", err, out.String())
	}
	if w.begin()(nil) != nil || out.Len() != 0 {
		t.Errorf("a call that worked was logged: %q", out.String())
	}
}

// Calls overlap. One that began before the person signed in, and is refused
// after another has worked, must not log that the sign-in ended again; nor the
// other way around.
func TestSignInWatchLeavesOutOldCalls(t *testing.T) {
	var out strings.Builder
	w := &signInWatch{logger: slog.New(slog.NewTextHandler(&out, nil)), why: func() string { return "sign in" }}
	refused := &smithy.GenericAPIError{Code: "ExpiredToken"}
	logged := func(want string) {
		t.Helper()
		got := ""
		for line := range strings.Lines(out.String()) {
			if strings.Contains(line, "works again") {
				got += "+"
			} else {
				got += "-"
			}
		}
		if got != want {
			t.Errorf("logged %q, want %q:\n%s", got, want, out.String())
		}
	}

	working, first := w.begin(), w.begin()
	_ = first(refused)
	logged("-")
	_ = working(nil)
	logged("-")

	late := w.begin()
	_ = w.begin()(nil)
	logged("-+")
	if err := late(refused); backend.NeedsSignIn(err) == nil {
		t.Errorf("the caller of a refused call isn't told why: %v", err)
	}
	logged("-+")

	_ = w.begin()(refused)
	logged("-+-")
}

func TestSignInFixFollowsTheProfile(t *testing.T) {
	home := isolate(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_ACCESS_KEY", "")
	a := &ssoAWS{home: home}
	a.write(t, "config", "[default]\nlogin_session = arn\n[profile work]\nsso_session = s\nsso_account_id = 1\nsso_role_name = r\n[profile keys]\nregion = us-east-1\n")
	a.write(t, "credentials", "[keys]\naws_access_key_id = a\naws_secret_access_key = b\n")
	files := awslogin.Files{Home: home, Getenv: func(string) string { return "" }}
	for profile, want := range map[string]string{
		"default": "or run `aws login`", "work": "or run `aws sso login --profile work`",
		"keys": `the credentials of your profile "keys"`, "gone": "aws configure sso --profile gone",
	} {
		if got := signInFix(files, profile); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q in it", profile, got, want)
		}
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "a")
	if got := signInFix(files, "work"); !strings.Contains(got, "AWS_ACCESS_KEY_ID") {
		t.Errorf("keys in the environment: %q", got)
	}
}
