package awsx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func TestSignedOut(t *testing.T) {
	code := func(c string) error {
		return fmt.Errorf("operation error: %w", &smithy.GenericAPIError{Code: c})
	}
	fetching := func(err error) error { return fmt.Errorf("get identity: get credentials: %w", err) }
	answer := func(status int) error {
		return &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}}, Err: errors.New("no")}
	}
	offline := &net.OpError{Op: "dial", Err: errors.New("no route")}
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"nothing":                  {nil, false},
		"an expired token":         {code("ExpiredToken"), true},
		"a deleted key":            {code("InvalidClientTokenId"), true},
		"a deleted key, EC2":       {code("AuthFailure"), true},
		"a missing permission":     {code("AccessDenied"), false},
		"throttling":               {code("Throttling"), false},
		"a wrong clock":            {code("SignatureDoesNotMatch"), false},
		"an expired session":       {fetching(errors.New("the SSO session has expired or is invalid")), true},
		"a session AWS ended":      {fetching(answer(401)), true},
		"no credentials":           {fetching(fmt.Errorf("no EC2 IMDS role found, %w", offline)), true},
		"offline":                  {offline, false},
		"offline, for credentials": {fetching(offline), false},
		"the portal is down":       {fetching(answer(503)), false},
		"the portal is busy":       {fetching(answer(429)), false},
		"stopped":                  {fetching(context.Canceled), false},
	} {
		if got := SignedOut(c.err); got != c.want {
			t.Errorf("%s: SignedOut = %v, want %v", name, got, c.want)
		}
	}
}

// Keys that AWS refuses are renewed and the call made once more; see hears
// only how that ended.
func TestWatchRenewsRefusedKeys(t *testing.T) {
	good := "NEW"
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if !strings.Contains(r.Header.Get("Authorization"), "Credential="+good+"/") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"__type":"ExpiredTokenException","message":"expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"Parameter":{"Value":"k"}}`))
	}))
	defer srv.Close()
	source := []string{"OLD", "NEW"}
	cfg := aws.Config{Region: "ca-central-1", BaseEndpoint: aws.String(srv.URL),
		Credentials: aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			key := source[0]
			if len(source) > 1 {
				source = source[1:]
			}
			return aws.Credentials{AccessKeyID: key, SecretAccessKey: "s"}, nil
		}))}
	var seen []error
	c := fromConfig(cfg).Watch(func() func(error) error {
		return func(err error) error { seen = append(seen, err); return err }
	})
	if key, err := ReadAPIKey(t.Context(), c.SSM, "dev"); key != "k" || err != nil {
		t.Fatalf("ReadAPIKey = %q, %v", key, err)
	}
	if len(seen) != 1 || seen[0] != nil || calls != 2 {
		t.Errorf("see got %v after %d calls, want one nil after 2", seen, calls)
	}

	good = "NONE" // refused for good: tried once more, not for ever
	calls = 0
	if _, err := ReadAPIKey(t.Context(), c.SSM, "dev"); !SignedOut(err) || calls != 2 || len(seen) != 2 {
		t.Errorf("err = %v after %d calls, see called %d times", err, calls, len(seen))
	}
}
