package registry

import "errors"

// TrackingKeys are the message properties by which a node recognises a
// message it sent when another one has finished it. They mean nothing once the
// message was stored for later.
var TrackingKeys = []string{"_queue", "_retry", "_mqtt"}

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// Permanent marks an error that is the message's fault: the same message will
// fail again, however often it is sent. A buffer gives such a message up
// instead of repeating it while the others wait. Not permanent is what the
// user can repair without touching the message, such as a wrong password or a
// missing table.
func Permanent(err error) error {
	if err == nil || IsPermanent(err) {
		return err
	}
	return permanentError{err}
}

// IsPermanent reports whether err is marked by Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}
