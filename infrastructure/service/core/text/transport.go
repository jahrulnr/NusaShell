package coretext

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

type dialContextFunc func(context.Context, string, string) (net.Conn, error)

type transportPhaseError struct {
	phase   requestPhase
	timeout bool
	err     error
}

func (e *transportPhaseError) Error() string { return e.err.Error() }
func (e *transportPhaseError) Unwrap() error { return e.err }

// NewHTTPClient builds the shared default client for the text adapters.
// ConnectTimeout independently bounds DNS/TCP dialing and TLS negotiation;
// HeaderTimeout starts after the request body is written. There is no total
// request timeout because streaming reasoning may make progress for minutes.
func NewHTTPClient(connectTimeout, headerTimeout time.Duration) *http.Client {
	return &http.Client{Transport: newTransport(connectTimeout, headerTimeout, nil)}
}

// NewModelClient is NewHTTPClient for calls to a model, which may run on
// this computer and then needs longer for its first word.
func NewModelClient(connectTimeout, headerTimeout time.Duration) *http.Client {
	remote := newTransport(connectTimeout, headerTimeout, nil)
	if headerTimeout <= 0 || headerTimeout >= localHeaderTimeout {
		return &http.Client{Transport: remote}
	}
	return &http.Client{Transport: byDistance{remote: remote, local: newTransport(connectTimeout, localHeaderTimeout, nil)}}
}

// localHeaderTimeout is how long a server on this computer may take before
// it answers. It loads the model first and then reads the whole prompt,
// which takes minutes on a processor and is work, not silence on a line.
const localHeaderTimeout = 15 * time.Minute

// byDistance sends a request to this computer through a more patient
// transport than one that crosses a network.
type byDistance struct{ remote, local *http.Transport }

func (t byDistance) RoundTrip(req *http.Request) (*http.Response, error) {
	if aggregate.EndpointOnThisMachine(req.URL.String()) {
		return t.local.RoundTrip(req)
	}
	return t.remote.RoundTrip(req)
}

func (t byDistance) CloseIdleConnections() {
	t.remote.CloseIdleConnections()
	t.local.CloseIdleConnections()
}

func newTransport(connectTimeout, headerTimeout time.Duration, dial dialContextFunc) *http.Transport {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			var dialCtx context.Context
			cancel := func() {}
			if connectTimeout <= 0 {
				dialCtx = ctx
			} else {
				dialCtx, cancel = context.WithTimeout(ctx, connectTimeout)
			}
			defer cancel()
			conn, err := dial(dialCtx, network, address)
			if err != nil {
				return nil, &transportPhaseError{
					phase:   phaseConnect,
					timeout: errors.Is(dialCtx.Err(), context.DeadlineExceeded),
					err:     err,
				}
			}
			return conn, err
		},
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: headerTimeout,
	}
}

type requestPhase uint32

const (
	phaseUnknown requestPhase = iota
	phaseConnect
	phaseTLS
	phaseRequest
	phaseHeaders
	phaseBody
)

// DoRequest adds transport-phase tracing to one HTTP request so a bounded
// network failure keeps its phase in the error code and telemetry row.
func DoRequest(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	var phase atomic.Uint32
	trace := &httptrace.ClientTrace{
		ConnectStart: func(_, _ string) { phase.Store(uint32(phaseConnect)) },
		ConnectDone: func(_, _ string, err error) {
			if err != nil {
				phase.Store(uint32(phaseConnect))
			} else {
				phase.Store(uint32(phaseRequest))
			}
		},
		TLSHandshakeStart: func() { phase.Store(uint32(phaseTLS)) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				phase.Store(uint32(phaseTLS))
			} else {
				phase.Store(uint32(phaseRequest))
			}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				phase.Store(uint32(phaseRequest))
			} else {
				phase.Store(uint32(phaseHeaders))
			}
		},
		GotFirstResponseByte: func() { phase.Store(uint32(phaseBody)) },
	}
	requestContext := httptrace.WithClientTrace(ctx, trace)
	resp, err := client.Do(req.WithContext(requestContext))
	if err == nil {
		return resp, nil
	}
	if ctx.Err() != nil {
		return nil, wire.ContextError(ctx)
	}
	kind, message := transportFailure(requestPhase(phase.Load()), err)
	return nil, apperror.NewCoded(http.StatusBadGateway, kind, message, err)
}

func transportFailure(phase requestPhase, err error) (kind, message string) {
	connectTimedOut := false
	if phaseErr, ok := errors.AsType[*transportPhaseError](err); ok {
		phase = phaseErr.phase
		connectTimedOut = phaseErr.timeout
	}
	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok {
		if dnsErr.IsNotFound {
			return "dns_not_found", "provider DNS name does not exist"
		}
		if dnsErr.IsTimeout {
			return "dns_timeout", "provider DNS lookup timed out"
		}
		return "dns_failure", "provider DNS lookup failed"
	}
	var netErr net.Error
	timedOut := connectTimedOut || (errors.As(err, &netErr) && netErr.Timeout())
	switch phase {
	case phaseConnect:
		if timedOut {
			return "connect_timeout", "provider connection timed out"
		}
		return "connect_failure", "provider connection failed"
	case phaseTLS:
		if timedOut {
			return "tls_timeout", "provider TLS handshake timed out"
		}
		return "tls_failure", "provider TLS handshake failed"
	case phaseHeaders:
		if timedOut {
			return "response_header_timeout", "provider response headers timed out"
		}
	}
	if timedOut {
		return "transport_timeout", "provider transport timed out"
	}
	return "transport_failure", "provider transport failed"
}
