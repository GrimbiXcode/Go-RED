package opcua

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"

	"github.com/gopcua/opcua/ua"
)

// ErrNotConnected means that there is no connection at the moment.
var ErrNotConnected = errors.New("not connected to the server")

// ErrUncertain goes with the error of a write or a call whose answer never
// came.
var ErrUncertain = errors.New("no answer; the server may have carried it out all the same")

// setupError is one that stays until somebody changes something.
type setupError struct{ error }

func (e setupError) Unwrap() error { return e.error }

// Lasting reports whether err comes again until somebody changes something,
// unlike a server that is not there at the moment.
func Lasting(err error) bool {
	var s setupError
	return errors.As(err, &s)
}

// texts say what status codes mean for whoever set up the flow.
var texts = map[ua.StatusCode]string{
	ua.StatusBadNodeIDUnknown:                  "the server has no node with this ID",
	ua.StatusBadNodeIDInvalid:                  "the server does not take this node ID",
	ua.StatusBadNotReadable:                    "the value cannot be read",
	ua.StatusBadNotWritable:                    "the value cannot be written",
	ua.StatusBadUserAccessDenied:               "the login may not do that",
	ua.StatusBadTypeMismatch:                   "the value does not have the right type",
	ua.StatusBadOutOfRange:                     "the value is out of range",
	ua.StatusBadWriteNotSupported:              "the server cannot write this value",
	ua.StatusBadMethodInvalid:                  "the object has no such method",
	ua.StatusBadNotExecutable:                  "the method cannot be called now",
	ua.StatusBadNoCommunication:                "the server has no connection to the device",
	ua.StatusBadWaitingForInitialData:          "the server has no value yet",
	ua.StatusBadIdentityTokenRejected:          "the server refuses the login",
	ua.StatusBadIdentityTokenInvalid:           "the server refuses the login",
	ua.StatusBadTooManySessions:                "the server has too many connections",
	ua.StatusBadServiceUnsupported:             "the server cannot do that",
	ua.StatusBadTimeout:                        "no answer",
	ua.StatusBadServerNotConnected:             ErrNotConnected.Error(),
	ua.StatusBadSecurityChecksFailed:           notTrusted,
	ua.StatusBadCertificateUntrusted:           notTrusted,
	ua.StatusBadCertificateURIInvalid:          "the server refuses the certificate: it has another application URI",
	ua.StatusBadCertificateUseNotAllowed:       "the server refuses the certificate: it is not made for this use",
	ua.StatusBadCertificateTimeInvalid:         "the server refuses the certificate: it is not valid now; compare the clocks",
	ua.StatusBadSecurityPolicyRejected:         "the server refuses the security policy",
	ua.StatusBadSecurityModeRejected:           "the server refuses connections with this security",
	ua.StatusBadSecurityModeInsufficient:       "the server wants a connection with more security",
	ua.StatusBadMonitoredItemFilterUnsupported: "the server cannot watch this value like that",
}

const notTrusted = "the server does not trust Go-RED yet: accept the certificate of Go-RED there"

func explain(code ua.StatusCode) string {
	name := Status(code).Name()
	if text, ok := texts[code]; ok {
		return text + " (" + name + ")"
	}
	return name
}

// refused are the answers to a connection that will not change by themselves.
var refused = map[ua.StatusCode]bool{
	ua.StatusBadIdentityTokenRejected: true, ua.StatusBadIdentityTokenInvalid: true, ua.StatusBadUserAccessDenied: true,
	ua.StatusBadSecurityChecksFailed: true, ua.StatusBadCertificateUntrusted: true, ua.StatusBadCertificateURIInvalid: true,
	ua.StatusBadCertificateUseNotAllowed: true, ua.StatusBadCertificateTimeInvalid: true, ua.StatusBadSecurityPolicyRejected: true,
	ua.StatusBadSecurityModeRejected: true, ua.StatusBadSecurityModeInsufficient: true,
}

// tidy turns an error of the library into one for people. One of the
// connection is ErrNotConnected.
func tidy(err error) error {
	var code ua.StatusCode
	switch {
	case err == nil:
		return nil
	case errors.As(err, &code):
		switch code {
		case ua.StatusBadServerNotConnected, ua.StatusBadSessionIDInvalid, ua.StatusBadSessionNotActivated, ua.StatusBadSessionClosed,
			ua.StatusBadSecureChannelClosed, ua.StatusBadSecureChannelIDInvalid, ua.StatusBadConnectionClosed:
			return ErrNotConnected
		}
		return Status(code)
	case errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return ErrNotConnected
	case errors.Is(err, context.DeadlineExceeded):
		return Status(ua.StatusBadTimeout)
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op != "dial" && op.Timeout() {
		return Status(ua.StatusBadTimeout)
	}
	return err
}

// unanswered reports whether a request with this error may have been carried
// out.
func unanswered(err error) bool {
	var code ua.StatusCode
	if errors.As(err, &code) {
		return code == ua.StatusBadTimeout || code == ua.StatusBadConnectionClosed || code == ua.StatusBadSecureChannelClosed
	}
	return !errors.Is(err, context.Canceled)
}
