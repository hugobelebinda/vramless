package awslogin

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/signin"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
)

// The calls the package makes; the tests answer them themselves.
type signinAPI interface {
	CreateOAuth2Token(context.Context, *signin.CreateOAuth2TokenInput, ...func(*signin.Options)) (*signin.CreateOAuth2TokenOutput, error)
}

type oidcAPI interface {
	RegisterClient(context.Context, *ssooidc.RegisterClientInput, ...func(*ssooidc.Options)) (*ssooidc.RegisterClientOutput, error)
	StartDeviceAuthorization(context.Context, *ssooidc.StartDeviceAuthorizationInput, ...func(*ssooidc.Options)) (*ssooidc.StartDeviceAuthorizationOutput, error)
	CreateToken(context.Context, *ssooidc.CreateTokenInput, ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error)
}

type ssoAPI interface {
	sso.ListAccountsAPIClient
	sso.ListAccountRolesAPIClient
}

type apis struct {
	console func() signinAPI
	tokens  func(region string) oidcAPI
	portal  func(region string) ssoAPI
}

// None of these calls is signed: there are no credentials yet.
func plain(region string) aws.Config {
	return aws.Config{Region: region, Credentials: aws.AnonymousCredentials{}}
}

func (a apis) signin() signinAPI {
	if a.console != nil {
		return a.console()
	}
	return signin.NewFromConfig(plain(signinRegion))
}

func (a apis) oidc(region string) oidcAPI {
	if a.tokens != nil {
		return a.tokens(region)
	}
	return ssooidc.NewFromConfig(plain(region))
}

func (a apis) sso(region string) ssoAPI {
	if a.portal != nil {
		return a.portal(region)
	}
	return sso.NewFromConfig(plain(region))
}
