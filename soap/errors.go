package soap

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http/httptrace"
	"sync/atomic"
)

// Fault is a <soap:Fault>. Error only shows the code: String and Detail are text of
// the server and may have private data.
type Fault struct {
	Code, String string
	Detail       string // the XML inside <detail>
}

func (f *Fault) Error() string { return "soap: fault code=" + f.Code }

// TransportError means that there was no complete response. Sent is false only if the
// server never received the request; otherwise it may have executed it.
type TransportError struct {
	Sent bool
	Err  error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("soap: no complete response (sent=%t): %v", e.Sent, e.Err)
}
func (e *TransportError) Unwrap() error { return e.Err }

// HTTPError is a response that is neither 2xx nor a fault.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string {
	return fmt.Sprintf("soap: http status %d without a fault", e.Status)
}

// DecodeError is a 2xx response that could not be read: the server may have executed
// the operation. The cause may quote the response, so Error leaves it out.
type DecodeError struct{ Err error }

func (e *DecodeError) Error() string { return "soap: unreadable response" }
func (e *DecodeError) Unwrap() error { return e.Err }

// connTrace follows whether a request got a connection.
type connTrace struct{ asked, got atomic.Bool }

func (t *connTrace) hooks() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GetConn: func(string) { t.asked.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { t.got.Store(true) },
	}
}

// sent reports whether the server may have received the request that failed with err.
func (t *connTrace) sent(err error) bool {
	if t.got.Load() || t.asked.Load() {
		return t.got.Load()
	}
	// The transport does not support httptrace.
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	return !errors.As(err, &dns) && !errors.As(err, &cert) && (!errors.As(err, &op) || op.Op != "dial")
}
