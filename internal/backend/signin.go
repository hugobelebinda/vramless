package backend

import "errors"

// SignInError means AWS can't be asked until the person signs in again: the
// credentials expired, were withdrawn, or were never there. The GPU can't be
// woken then and Bedrock can't answer. It is answered with 503, so that a
// client that tries again goes on once the person has signed in.
type SignInError struct {
	Msg string // what happened and what fixes it, for the person
	Err error  // what AWS or its SDK said
}

func (e *SignInError) Error() string { return e.Msg }
func (e *SignInError) Unwrap() error { return e.Err }

// NeedsSignIn returns the *SignInError in err, or nil.
func NeedsSignIn(err error) *SignInError {
	var s *SignInError
	if errors.As(err, &s) {
		return s
	}
	return nil
}
