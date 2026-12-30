package awslogin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/signin"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
)

const session = "arn:aws:sts::111122223333:assumed-role/dev/me"

func testFiles(t *testing.T) Files {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_LOGIN_CACHE_DIRECTORY"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, ".aws", "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, ".aws", "credentials"))
	return Files{Home: home, Getenv: os.Getenv}
}

// browse comes back to the app as the browser does, with the state of the page.
func browse(t *testing.T, check func(url.Values)) func(string) error {
	return func(address string) error {
		u, err := url.Parse(address)
		if err != nil {
			return err
		}
		q := u.Query()
		if check != nil {
			check(q)
		}
		back := q.Get("redirect_uri") + "?" + url.Values{"code": {"the-code"}, "state": {q.Get("state")}}.Encode()
		go func() {
			resp, err := http.Get(back) //nolint:noctx,gosec // the test's own listener
			if err != nil {
				t.Errorf("come back: %v", err)
				return
			}
			defer resp.Body.Close()
			if body, _ := io.ReadAll(resp.Body); !strings.Contains(string(body), "You're signed in") {
				t.Errorf("the page says %q", body)
			}
		}()
		return nil
	}
}

func fakeConsole(t *testing.T, inspect func(r *http.Request, body map[string]string)) apis {
	t.Helper()
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + session + `","aws_home_region":"ca-central-1"}`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]string{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("body: %v", err)
		}
		inspect(r, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"accessToken":{"accessKeyId":"AKIATEST","secretAccessKey":"secret","sessionToken":"session"},"tokenType":"aws_sigv4","expiresIn":900,"refreshToken":"refresh","idToken":"e30.`+claims+`.sig"}`)
	}))
	t.Cleanup(srv.Close)
	return apis{console: func() signinAPI {
		return signin.NewFromConfig(plain(signinRegion), func(o *signin.Options) { o.BaseEndpoint = aws.String(srv.URL) })
	}}
}

func TestConsoleSignInWorksWithTheSDK(t *testing.T) {
	files := testFiles(t)
	var verifier, proofHeader, target string
	c := Client{Files: files, apis: fakeConsole(t, func(r *http.Request, body map[string]string) {
		verifier, proofHeader, target = body["codeVerifier"], r.Header.Get("DPoP"), "http://"+r.Host+r.URL.Path
		if body["code"] != "the-code" || body["grantType"] != "authorization_code" || body["clientId"] != consoleClient {
			t.Errorf("asked for %v", body)
		}
	})}
	var challenge, prompt string
	c.Open = browse(t, func(q url.Values) { challenge, prompt = q.Get("code_challenge"), q.Get("prompt") })
	if err := c.Console(t.Context(), "default", true); err != nil {
		t.Fatal(err)
	}
	if prompt != "create" || challenge == "" || verifier == "" || challenge == verifier {
		t.Errorf("prompt %q, challenge %q, verifier %q", prompt, challenge, verifier)
	}
	parts := strings.Split(proofHeader, ".")
	if len(parts) != 3 {
		t.Fatalf("DPoP: %q", proofHeader)
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if !strings.Contains(string(claims), `"htu":"`+target+`"`) {
		t.Errorf("the proof is for %s, not %s", claims, target)
	}

	// The Go SDK, which Vramless and Terraform use, takes the credentials.
	cfg, err := awsconfig.LoadDefaultConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	creds, err := cfg.Credentials.Retrieve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if creds.AccessKeyID != "AKIATEST" || creds.SessionToken != "session" || creds.AccountID != "111122223333" || cfg.Region != "ca-central-1" {
		t.Errorf("the SDK read %s of account %s in %s", creds.AccessKeyID, creds.AccountID, cfg.Region)
	}
	if runtime.GOOS != "windows" {
		tokens, _ := filepath.Glob(filepath.Join(files.Home, ".aws", "login", "cache", "*.json"))
		if len(tokens) != 1 {
			t.Fatalf("tokens: %v", tokens)
		}
		if info, err := os.Stat(tokens[0]); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the credentials' file is %v, %v", info.Mode(), err)
		}
	}
	if files.Style("default") != StyleConsole {
		t.Errorf("style %q", files.Style("default"))
	}
}

func TestAnotherPageCannotAnswer(t *testing.T) {
	cb, err := listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer cb.close()
	resp, err := http.Get(cb.url() + "?code=stolen&state=guess") //nolint:noctx // the test's own listener
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || len(cb.codes) != 0 {
		t.Errorf("status %d, %d answers", resp.StatusCode, len(cb.codes))
	}
	// AWS's own words are shown as text.
	resp, err = http.Get(cb.url() + "?error=access_denied&error_description=" + url.QueryEscape("<b>no</b>") + "&state=" + cb.state) //nolint:noctx // as above
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, _ := io.ReadAll(resp.Body); strings.Contains(string(body), "<b>") {
		t.Errorf("the page holds AWS's text as it is: %s", body)
	}
	if a := <-cb.codes; a.err == nil {
		t.Error("no error")
	}
}

type fakeOIDC struct {
	region string
	asked  *atomic.Int32
}

func (f fakeOIDC) RegisterClient(_ context.Context, in *ssooidc.RegisterClientInput, _ ...func(*ssooidc.Options)) (*ssooidc.RegisterClientOutput, error) {
	return &ssooidc.RegisterClientOutput{ClientId: aws.String("client"), ClientSecret: aws.String("shh"), ClientSecretExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
}

func (f fakeOIDC) StartDeviceAuthorization(context.Context, *ssooidc.StartDeviceAuthorizationInput, ...func(*ssooidc.Options)) (*ssooidc.StartDeviceAuthorizationOutput, error) {
	f.asked.Add(1)
	if f.region != "ca-central-1" {
		return nil, &oidctypes.InvalidRequestException{}
	}
	return &ssooidc.StartDeviceAuthorizationOutput{}, nil
}

func (f fakeOIDC) CreateToken(context.Context, *ssooidc.CreateTokenInput, ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error) {
	return &ssooidc.CreateTokenOutput{AccessToken: aws.String("token"), RefreshToken: aws.String("refresh"), ExpiresIn: 3600}, nil
}

type fakeSSO struct{ roles []string }

func (f fakeSSO) ListAccounts(context.Context, *sso.ListAccountsInput, ...func(*sso.Options)) (*sso.ListAccountsOutput, error) {
	return &sso.ListAccountsOutput{AccountList: []ssotypes.AccountInfo{{AccountId: aws.String("111122223333"), AccountName: aws.String("Work")}}}, nil
}

func (f fakeSSO) ListAccountRoles(context.Context, *sso.ListAccountRolesInput, ...func(*sso.Options)) (*sso.ListAccountRolesOutput, error) {
	out := &sso.ListAccountRolesOutput{}
	for _, r := range f.roles {
		out.RoleList = append(out.RoleList, ssotypes.RoleInfo{RoleName: aws.String(r)})
	}
	return out, nil
}

func waitFor(t *testing.T, f *Flow, state string) Status {
	t.Helper()
	for range 200 {
		if s := f.Status(); s.State == state {
			return s
		} else if s.State == "failed" {
			t.Fatalf("failed: %s", s.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("still %+v, want %s", f.Status(), state)
	return Status{}
}

func TestCompanySignIn(t *testing.T) {
	files := testFiles(t)
	// The person's default profile has access keys: it stays as it is.
	if err := os.MkdirAll(filepath.Join(files.Home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.credentials(), []byte("[default]\naws_access_key_id = AKIAOLD\naws_secret_access_key = x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	profile, done := "", ""
	f := &Flow{Profile: func() string { return profile }, Done: func(p string) { done = p }, Client: Client{Files: files, Open: browse(t, nil), apis: apis{
		tokens: func(region string) oidcAPI { return fakeOIDC{region, &asked} },
		portal: func(string) ssoAPI { return fakeSSO{[]string{"Viewer", "Admin"}} },
	}}}
	if err := f.Start(Request{How: "company", Address: "nope.example.com"}); err == nil {
		t.Error("an address elsewhere was accepted")
	}
	if err := f.Start(Request{How: "company", Address: "acme"}); err != nil {
		t.Fatal(err)
	}
	s := waitFor(t, f, "choose")
	if len(s.Roles) != 2 || s.Roles[0] != (Role{"111122223333", "Work", "Admin"}) {
		t.Errorf("roles %+v", s.Roles)
	}
	if err := f.Choose("999999999999", "Admin"); err == nil {
		t.Error("another account was accepted")
	}
	if err := f.Choose("111122223333", "Admin"); err != nil {
		t.Fatal(err)
	}
	if s := f.Status(); s.State != "done" || s.Profile != "vramless" || done != "vramless" {
		t.Errorf("%+v, done with %q", s, done)
	}
	shared, err := awsconfig.LoadSharedConfigProfile(t.Context(), "vramless", func(o *awsconfig.LoadSharedConfigOptions) {
		o.ConfigFiles, o.CredentialsFiles = []string{files.config()}, []string{files.credentials()}
	})
	if err != nil {
		t.Fatal(err)
	}
	if shared.SSOSession == nil || shared.SSOSession.SSOStartURL != "https://acme.awsapps.com/start" || shared.SSOSession.SSORegion != "ca-central-1" || shared.SSOAccountID != "111122223333" || shared.SSORoleName != "Admin" {
		t.Errorf("the SDK read %+v", shared)
	}

	// Signing in again uses the same portal, without another choice.
	profile = "vramless"
	asked.Store(0)
	if err := f.Start(Request{How: "again"}); err != nil {
		t.Fatal(err)
	}
	if s := waitFor(t, f, "done"); s.Profile != "vramless" || asked.Load() != 0 {
		t.Errorf("%+v, asked %d regions", s, asked.Load())
	}
	profile = "default"
	if err := f.Start(Request{How: "again"}); err == nil {
		t.Error("access keys have nothing to renew")
	}
}

func TestCancelledSignInChangesNothing(t *testing.T) {
	files := testFiles(t)
	opened := make(chan string, 1)
	f := &Flow{Profile: func() string { return "" }, Client: Client{Files: files, Open: func(u string) error { opened <- u; return nil }}}
	if err := f.Start(Request{How: "console"}); err != nil {
		t.Fatal(err)
	}
	page := <-opened
	if s := f.Status(); s.State != "browser" || s.URL != page {
		t.Errorf("%+v", s)
	}
	f.Cancel()
	time.Sleep(50 * time.Millisecond)
	if s := f.Status(); s.State != "idle" {
		t.Errorf("%+v", s)
	}
	if _, err := os.Stat(files.config()); !os.IsNotExist(err) {
		t.Errorf("the config is there: %v", err)
	}
}

func TestPortalURL(t *testing.T) {
	for in, want := range map[string]string{
		"acme":                                  "https://acme.awsapps.com/start",
		" d-9067.awsapps.com ":                  "https://d-9067.awsapps.com/start",
		"https://acme.awsapps.com/start/#/?t=1": "https://acme.awsapps.com/start",
		"https://ssoins-1.portal.us-east-1.app.aws": "https://ssoins-1.portal.us-east-1.app.aws",
		"":                           "",
		"http://acme.awsapps.com":    "",
		"https://awsapps.com.evil.x": "",
		"https://a@acme.awsapps.com": "",
	} {
		if got, err := PortalURL(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
}

func TestSetKeepsTheRestOfTheFile(t *testing.T) {
	files := testFiles(t)
	if err := os.MkdirAll(filepath.Join(files.Home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := "# mine\r\n[default]\r\nregion = us-west-2 \r\nlogin_session = old\r\ns3 =\r\n  region = x\r\n\r\n[profile \"my work\"]\r\noutput=json"
	if err := os.WriteFile(files.config(), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := files.set("default", []setting{{"login_session", "new"}, {"output", "json"}}); err != nil {
		t.Fatal(err)
	}
	if err := files.set("profile vramless", []setting{{"region", "ca-central-1"}}); err != nil {
		t.Fatal(err)
	}
	want := "# mine\r\n[default]\r\nregion = us-west-2 \r\nlogin_session = new\r\ns3 =\r\n  region = x\r\noutput = json\r\n\r\n[profile \"my work\"]\r\noutput=json\r\n\r\n[profile vramless]\r\nregion = ca-central-1\r\n"
	if got, _ := os.ReadFile(files.config()); string(got) != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	if got := strings.Join(files.Profiles(), ","); got != "default,my work,vramless" {
		t.Errorf("profiles %s", got)
	}
}
