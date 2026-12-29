package awslogin

import (
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // G505: the name AWS's tools give the file, not a protection
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
)

// Portal is a company's IAM Identity Center.
type Portal struct {
	Session string // the sso-session's name; empty in a profile of the old kind
	URL     string // https://<name>.awsapps.com/start
	Region  string // where it is; found when empty
}

// Role is what a person may be in one of the company's accounts.
type Role struct {
	Account string `json:"account"`
	Name    string `json:"name"` // the account's
	Role    string `json:"role"`
}

// Company is a sign-in with a company's portal.
type Company struct {
	Portal
	token string // never logged
}

// ssoToken is ~/.aws/sso/cache/<sha1 of the session's name>.json, as the AWS
// CLI writes it and every SDK reads it.
type ssoToken struct {
	StartURL              string `json:"startUrl"`
	Region                string `json:"region"`
	AccessToken           string `json:"accessToken"`
	ExpiresAt             string `json:"expiresAt"`
	ClientID              string `json:"clientId"`
	ClientSecret          string `json:"clientSecret"`
	RegistrationExpiresAt string `json:"registrationExpiresAt"`
	RefreshToken          string `json:"refreshToken,omitempty"`
}

const ssoScope = "sso:account:access"

// portalRegions are where a company may have its Identity Center: the regions
// an AWS account has without asking for them.
var portalRegions = []string{
	"us-east-1", "us-east-2", "us-west-1", "us-west-2", "ca-central-1", "sa-east-1", "eu-west-1", "eu-west-2", "eu-west-3", "eu-central-1", "eu-north-1",
	"ap-northeast-1", "ap-northeast-2", "ap-northeast-3", "ap-southeast-1", "ap-southeast-2", "ap-south-1",
}

// PortalURL checks what the person typed, and completes it: a company's name,
// "acme.awsapps.com", or the whole address.
func PortalURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s != "" && !strings.ContainsAny(s, "./:") {
		s += ".awsapps.com"
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	ours := err == nil && (strings.HasSuffix(u.Hostname(), ".awsapps.com") || strings.HasSuffix(u.Hostname(), ".app.aws"))
	if !ours || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return "", errors.New("the address looks like https://your-company.awsapps.com/start")
	}
	if strings.HasSuffix(u.Hostname(), ".awsapps.com") {
		return "https://" + u.Hostname() + "/start", nil // the page the person is on may have more behind it
	}
	return "https://" + u.Hostname() + strings.TrimRight(u.Path, "/"), nil
}

// Company signs in with the portal in the browser and keeps the sign-in for
// every tool that knows the portal's session.
func (c *Client) Company(ctx context.Context, p Portal) (*Company, error) {
	reg, err := c.register(ctx, &p)
	if err != nil {
		return nil, err
	}
	pkce, err := newProof()
	if err != nil {
		return nil, err
	}
	cb, err := listen(ctx)
	if err != nil {
		return nil, err
	}
	defer cb.close()
	code, err := c.wait(ctx, cb, "https://oidc."+p.Region+".amazonaws.com/authorize?"+query(
		"response_type", "code", "client_id", aws.ToString(reg.ClientId), "state", cb.state, "scopes", ssoScope,
		"redirect_uri", cb.url(), "code_challenge_method", "S256", "code_challenge", pkce.challenge))
	if err != nil {
		return nil, err
	}
	out, err := c.apis.oidc(p.Region).CreateToken(ctx, &ssooidc.CreateTokenInput{
		ClientId: reg.ClientId, ClientSecret: reg.ClientSecret, GrantType: aws.String("authorization_code"),
		Code: aws.String(code), CodeVerifier: aws.String(pkce.verifier), RedirectUri: aws.String(cb.url()),
	})
	if err != nil {
		return nil, fmt.Errorf("sign in with your company: %w", err)
	}
	if p.Session == "" {
		p.Session = sessionName(p.URL)
	}
	token := ssoToken{
		StartURL: p.URL, Region: p.Region, AccessToken: aws.ToString(out.AccessToken),
		ExpiresAt: stamp(time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)),
		ClientID:  aws.ToString(reg.ClientId), ClientSecret: aws.ToString(reg.ClientSecret),
		RegistrationExpiresAt: stamp(time.Unix(reg.ClientSecretExpiresAt, 0)), RefreshToken: aws.ToString(out.RefreshToken),
	}
	sum := sha1.Sum([]byte(p.Session)) //nolint:gosec // G401: see the import
	if err := c.Files.saveToken("sso", hex.EncodeToString(sum[:]), token); err != nil {
		return nil, err
	}
	return &Company{Portal: p, token: token.AccessToken}, nil
}

// register names this program to the portal, and finds the portal's region
// when it isn't known: AWS starts a sign-in only where the portal is.
func (c *Client) register(ctx context.Context, p *Portal) (*ssooidc.RegisterClientOutput, error) {
	in := func(region string) (*ssooidc.RegisterClientOutput, error) {
		return c.apis.oidc(region).RegisterClient(ctx, &ssooidc.RegisterClientInput{
			ClientName: aws.String("Vramless"), ClientType: aws.String("public"), Scopes: []string{ssoScope}, IssuerUrl: aws.String(p.URL),
			GrantTypes: []string{"authorization_code", "refresh_token"}, RedirectUris: []string{"http://127.0.0.1" + callbackPath},
		})
	}
	if p.Region != "" {
		out, err := in(p.Region)
		if err != nil {
			return nil, fmt.Errorf("reach your company's sign-in: %w", err)
		}
		return out, nil
	}
	region, err := c.findPortal(ctx, p.URL)
	if err != nil {
		return nil, err
	}
	p.Region = region
	return in(region)
}

// findPortal asks every region at once: only the portal's own takes the address.
func (c *Client) findPortal(ctx context.Context, address string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		region string
		err    error
	}
	results := make(chan result, len(portalRegions))
	for _, region := range portalRegions {
		go func() {
			results <- result{region, c.hasPortal(ctx, region, address)}
		}()
	}
	var problem error
	for range portalRegions {
		r := <-results
		var elsewhere *oidctypes.InvalidRequestException
		switch {
		case r.err == nil:
			return r.region, nil
		case !errors.As(r.err, &elsewhere) && problem == nil:
			problem = r.err
		}
	}
	if problem != nil {
		return "", fmt.Errorf("reach your company's sign-in: %w", problem)
	}
	return "", fmt.Errorf("AWS knows no company sign-in at %s", address)
}

func (c *Client) hasPortal(ctx context.Context, region, address string) error {
	api := c.apis.oidc(region)
	reg, err := api.RegisterClient(ctx, &ssooidc.RegisterClientInput{ClientName: aws.String("Vramless"), ClientType: aws.String("public")})
	if err != nil {
		return err
	}
	_, err = api.StartDeviceAuthorization(ctx, &ssooidc.StartDeviceAuthorizationInput{ClientId: reg.ClientId, ClientSecret: reg.ClientSecret, StartUrl: aws.String(address)})
	return err
}

// sessionName is a new session's name: the company's part of the address.
func sessionName(address string) string {
	host := strings.TrimPrefix(address, "https://")
	name, _, _ := strings.Cut(host, ".")
	return "vramless-" + name
}

// Roles are the accounts and roles the person may use.
func (c *Client) Roles(ctx context.Context, s *Company) ([]Role, error) {
	api := c.apis.sso(s.Region)
	var accounts []ssotypes.AccountInfo
	for pages := sso.NewListAccountsPaginator(api, &sso.ListAccountsInput{AccessToken: aws.String(s.token)}); pages.HasMorePages(); {
		out, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list your AWS accounts: %w", err)
		}
		accounts = append(accounts, out.AccountList...)
	}
	var roles []Role
	for _, a := range accounts {
		for pages := sso.NewListAccountRolesPaginator(api, &sso.ListAccountRolesInput{AccessToken: aws.String(s.token), AccountId: a.AccountId}); pages.HasMorePages(); {
			out, err := pages.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("list your AWS roles: %w", err)
			}
			for _, r := range out.RoleList {
				roles = append(roles, Role{Account: aws.ToString(a.AccountId), Name: cmp.Or(aws.ToString(a.AccountName), aws.ToString(a.AccountId)), Role: aws.ToString(r.RoleName)})
			}
		}
	}
	if len(roles) == 0 {
		return nil, errors.New("your company gives you no AWS account yet: ask your administrator")
	}
	slices.SortFunc(roles, func(a, b Role) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Role, b.Role)) })
	return roles, nil
}

// Use saves the role in the profile.
func (c *Client) Use(profile string, s *Company, r Role) error {
	if err := c.Files.Free(profile, StyleCompany); err != nil {
		return err
	}
	if err := c.Files.set("sso-session "+s.Session, []setting{{"sso_start_url", s.URL}, {"sso_region", s.Region}, {"sso_registration_scopes", ssoScope}}); err != nil {
		return err
	}
	return c.Files.set(profileSection(profile), []setting{{"sso_session", s.Session}, {"sso_account_id", r.Account}, {"sso_role_name", r.Role}})
}
