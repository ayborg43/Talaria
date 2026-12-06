package tool

import "errors"

// A call that changes or sends something can fail in two ways. Either the service said no (it refused the
// sign-in, the recipient, the request) and nothing happened, or the answer never arrived (the connection
// dropped, the time ran out, the program was stopped) and nothing is known: the mail may be in the
// recipient's inbox, the post may be live. Doing it again after the second kind can do it twice.

// UncertainError is an error after which it is not known whether the call took effect.
type UncertainError struct{ Err error }

func (e *UncertainError) Error() string { return e.Err.Error() }
func (e *UncertainError) Unwrap() error { return e.Err }

// Uncertain marks err as one after which the call may nevertheless have taken effect. A tool returns it when
// the failure came after the request was sent and before the service answered; a refusal from the service is
// not uncertain and is returned as it is. A nil error stays nil.
func Uncertain(err error) error {
	if err == nil {
		return nil
	}
	var u *UncertainError
	if errors.As(err, &u) {
		return err
	}
	return &UncertainError{Err: err}
}

// IsUncertain reports whether err was marked by Uncertain.
func IsUncertain(err error) bool {
	var u *UncertainError
	return errors.As(err, &u)
}
