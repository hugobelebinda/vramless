package awslogin

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/signin"
	"github.com/aws/aws-sdk-go-v2/service/signin/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// consoleClient is the name AWS gives to a tool on the same computer as the
// browser; `aws login` uses it too.
const consoleClient = "arn:aws:signin:::devtools/same-device"

// signinRegion is where the console sign-in happens. AWS accepts every account
// there, a new one included, wherever its resources are.
const signinRegion = "us-east-1"

// consoleToken is ~/.aws/login/cache/<sha256 of the session>.json, as the AWS
// CLI writes it and every SDK reads it.
type consoleToken struct {
	AccessToken  consoleKeys `json:"accessToken"`
	TokenType    string      `json:"tokenType"`
	ClientID     string      `json:"clientId"`
	RefreshToken string      `json:"refreshToken"`
	IDToken      string      `json:"idToken"`
	DPoPKey      string      `json:"dpopKey"`
	SignInRegion string      `json:"signInRegion"`
}

type consoleKeys struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
	AccountID       string `json:"accountId"`
	ExpiresAt       string `json:"expiresAt"`
}

// Console signs in with the person's AWS console sign-in and saves it in the
// profile. With create, AWS first shows how to open a new account.
func (c *Client) Console(ctx context.Context, profile string, create bool) error {
	if err := c.Files.Free(profile, StyleConsole); err != nil {
		return err
	}
	key, err := newKey()
	if err != nil {
		return err
	}
	pkce, err := newProof()
	if err != nil {
		return err
	}
	cb, err := listen(ctx)
	if err != nil {
		return err
	}
	defer cb.close()

	params := []string{
		"response_type", "code", "client_id", consoleClient, "state", cb.state, "scope", "openid",
		"redirect_uri", cb.url(), "code_challenge_method", "SHA-256", "code_challenge", pkce.challenge,
	}
	if create {
		params = append(params, "prompt", "create")
	}
	code, err := c.wait(ctx, cb, "https://"+signinRegion+".signin.aws.amazon.com/v1/authorize?"+query(params...))
	if err != nil {
		return err
	}
	out, err := c.apis.signin().CreateOAuth2Token(ctx, &signin.CreateOAuth2TokenInput{TokenInput: &types.CreateOAuth2TokenRequestBody{
		ClientId: aws.String(consoleClient), GrantType: aws.String("authorization_code"),
		Code: aws.String(code), CodeVerifier: aws.String(pkce.verifier), RedirectUri: aws.String(cb.url()),
	}}, withDPoP(key))
	if err != nil {
		var denied *types.AccessDeniedException
		if errors.As(err, &denied) && denied.Error_ == types.OAuth2ErrorCodeInsufficientPermissions {
			return errors.New("your AWS user isn't allowed to sign in from an app: ask your administrator for the policy SignInLocalDevelopmentAccess")
		}
		return fmt.Errorf("sign in to AWS: %w", err)
	}
	return c.saveConsole(profile, key, out.TokenOutput)
}

func (c *Client) saveConsole(profile string, key *ecdsa.PrivateKey, out *types.CreateOAuth2TokenResponseBody) error {
	if out == nil || out.AccessToken == nil || out.ExpiresIn == nil {
		return errors.New("sign in to AWS: the answer holds no credentials")
	}
	who, err := readIDToken(aws.ToString(out.IdToken))
	if err != nil {
		return err
	}
	session, err := arn.Parse(who.Session)
	if err != nil {
		return fmt.Errorf("read AWS's answer: %w", err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return fmt.Errorf("the sign-in's key: %w", err)
	}
	keys := out.AccessToken
	token := consoleToken{
		AccessToken: consoleKeys{
			AccessKeyID: aws.ToString(keys.AccessKeyId), SecretAccessKey: aws.ToString(keys.SecretAccessKey), SessionToken: aws.ToString(keys.SessionToken),
			AccountID: session.AccountID, ExpiresAt: stamp(time.Now().Add(time.Duration(*out.ExpiresIn) * time.Second)),
		},
		TokenType: aws.ToString(out.TokenType), ClientID: consoleClient, RefreshToken: aws.ToString(out.RefreshToken), IDToken: aws.ToString(out.IdToken),
		DPoPKey: string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), SignInRegion: signinRegion,
	}
	sum := sha256.Sum256([]byte(who.Session))
	if err := c.Files.saveToken("login", hex.EncodeToString(sum[:]), token); err != nil {
		return err
	}
	set := []setting{{"login_session", who.Session}}
	if who.HomeRegion != "" && c.Files.get(profile, "region") == "" {
		set = append(set, setting{"region", who.HomeRegion})
	}
	return c.Files.set(profileSection(profile), set)
}

// idToken is the part of AWS's identity token that is used: who signed in, and
// the region of a new account's own.
type idToken struct {
	Session    string `json:"sub"`
	HomeRegion string `json:"aws_home_region"`
}

// readIDToken reads the token's claims. Its signature isn't checked: it came
// from AWS over TLS, in answer to this program's own request.
func readIDToken(token string) (idToken, error) {
	var v idToken
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return v, errors.New("read AWS's answer: no identity in it")
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return v, fmt.Errorf("read AWS's answer: %w", err)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, fmt.Errorf("read AWS's answer: %w", err)
	}
	if v.Session == "" {
		return v, errors.New("read AWS's answer: no identity in it")
	}
	return v, nil
}

// newKey makes the key that the credentials are bound to. The Go SDK writes a
// coordinate without its leading zeros when it refreshes them, which AWS then
// refuses: a key that has one is made again.
func newKey() (*ecdsa.PrivateKey, error) {
	for {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("make the sign-in's key: %w", err)
		}
		point, err := key.PublicKey.Bytes() // 4, X, Y
		if err != nil {
			return nil, fmt.Errorf("make the sign-in's key: %w", err)
		}
		if point[1] != 0 && point[33] != 0 {
			return key, nil
		}
	}
}

// withDPoP proves with each request that this program holds the key (RFC 9449).
func withDPoP(key *ecdsa.PrivateKey) func(*signin.Options) {
	return signin.WithAPIOptions(func(stack *middleware.Stack) error {
		return stack.Finalize.Add(middleware.FinalizeMiddlewareFunc("vramlessDPoP",
			func(ctx context.Context, in middleware.FinalizeInput, next middleware.FinalizeHandler) (middleware.FinalizeOutput, middleware.Metadata, error) {
				req, ok := in.Request.(*smithyhttp.Request)
				if !ok {
					return middleware.FinalizeOutput{}, middleware.Metadata{}, fmt.Errorf("unexpected request %T", in.Request)
				}
				proof, err := dpop(key, req.URL.String(), time.Now())
				if err != nil {
					return middleware.FinalizeOutput{}, middleware.Metadata{}, err
				}
				req.Header.Set("DPoP", proof)
				return next.HandleFinalize(ctx, in)
			}), middleware.After)
	})
}

func dpop(key *ecdsa.PrivateKey, address string, now time.Time) (string, error) {
	point, err := key.PublicKey.Bytes()
	if err != nil {
		return "", fmt.Errorf("sign the request: %w", err)
	}
	id, err := newUUID()
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString
	head, err := json.Marshal(map[string]any{"typ": "dpop+jwt", "alg": "ES256",
		"jwk": map[string]string{"kty": "EC", "crv": "P-256", "x": b64(point[1:33]), "y": b64(point[33:])}})
	if err != nil {
		return "", fmt.Errorf("sign the request: %w", err)
	}
	body, err := json.Marshal(map[string]any{"jti": id, "htm": "POST", "htu": address, "iat": now.Unix()})
	if err != nil {
		return "", fmt.Errorf("sign the request: %w", err)
	}
	text := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign the request: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return text + "." + b64(sig), nil
}

// stamp is a time as the AWS CLI writes it.
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
