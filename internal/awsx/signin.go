package awsx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// SignedOut reports whether err means that the credentials don't work: AWS
// refuses them, or the SDK couldn't get any, as after an IAM Identity Center
// session has ended. A permission that is missing, a network that is down, a
// wrong clock and a failure on AWS's side are not that.
func SignedOut(err error) bool {
	if err == nil {
		return false
	}
	if keysRefused(err) {
		return true
	}
	// What the SDK says when it can't get credentials has no type to look for.
	text := err.Error()
	if !strings.Contains(text, "get credentials: ") || errors.Is(err, context.Canceled) {
		return false
	}
	if strings.Contains(text, "no EC2 IMDS role found") {
		return true // there are none: the last place it looked isn't on this network
	}
	var offline net.Error
	if errors.As(err, &offline) {
		return false
	}
	var answer *smithyhttp.ResponseError
	if errors.As(err, &answer) {
		return answer.HTTPStatusCode() != http.StatusTooManyRequests && answer.HTTPStatusCode() < http.StatusInternalServerError
	}
	return true
}

// keysRefused reports whether AWS took the keys for expired or unknown ones.
func keysRefused(err error) bool {
	return hasCode(err, "ExpiredToken", "ExpiredTokenException", "InvalidClientTokenId", "UnrecognizedClientException", "InvalidAccessKeyId", "AuthFailure")
}

// Watch returns the clients with begin called before every call to AWS, and
// what begin returns called after it, with the call's error or nil. The caller
// gets the error that returns. Calls overlap: one that began earlier can end
// later. Fakes are returned as they are.
//
// When AWS refuses the keys, the call is made once more with new ones. The SDK
// alone would go on with the refused ones for a minute or more after it failed
// to renew them: as when a computer wakes before its network does, or when the
// person has just signed in again.
func (c *Clients) Watch(begin func() func(error) error) *Clients {
	if c.cfg.Credentials == nil {
		return c
	}
	cfg := c.cfg.Copy()
	keys, _ := cfg.Credentials.(*aws.CredentialsCache)
	cfg.APIOptions = append(cfg.APIOptions, func(s *middleware.Stack) error {
		return s.Initialize.Add(middleware.InitializeMiddlewareFunc("vramlessWatch",
			func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
				see := begin()
				out, meta, err := next.HandleInitialize(ctx, in)
				if keys != nil && keysRefused(err) {
					keys.Invalidate()
					out, meta, err = next.HandleInitialize(ctx, in)
				}
				return out, meta, see(err)
			}), middleware.Before)
	})
	return fromConfig(cfg)
}
