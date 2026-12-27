package mux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/tunnel"
)

const (
	// connected is the answer to a CONNECT that worked.
	connected = "HTTP/1.1 200 Connection established\r\n\r\n"
	flushNow  = -1
)

var errSOCKSToHTTP = errors.New("a program used this HTTP proxy as a SOCKS proxy. Set it to HTTP, or start `ur mux` without --http")

// programKey is where the context of a forwarded request has the one that ends
// when the program gives up.
type programKey struct{}

// NewHTTP returns an HTTP proxy that needs no sign-in.
func NewHTTP(rotation *Rotation, monitor *Monitor) *Server {
	server := &Server{rotation: rotation, monitor: monitor}
	server.forwarder = &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			// ReverseProxy tidies the query of a website of one's own. This is
			// someone else's.
			request.Out.URL.RawQuery = request.In.URL.RawQuery
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				// A Transport goes on dialling when the request ends, in case
				// another request can use the connection. None can here.
				if program, isKnown := ctx.Value(programKey{}).(context.Context); isKnown {
					ctx = program
				}
				return server.dial(ctx, address)
			},
			// The next request has a turn of its own.
			DisableKeepAlives:  true,
			DisableCompression: true,
		},
		FlushInterval: flushNow,
		ErrorLog:      silentLog(),
		ErrorHandler:  server.answerFailure,
	}
	server.serve = server.serveHTTP
	return server
}

func silentLog() *log.Logger { return log.New(io.Discard, "", 0) }

func (server *Server) serveHTTP(ctx context.Context, listeners []net.Listener) error {
	defer server.working.Wait()
	ctx, cancel := context.WithCancel(ctx)
	httpServer := &http.Server{
		// working counts each request, and each connection that httpServer has. So
		// it covers a request that takes over its connection.
		Handler: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			server.working.Add(1)
			defer server.working.Done()
			server.answerHTTP(response, request)
		}),
		ReadHeaderTimeout: handshakeTimeout,
		ErrorLog:          silentLog(),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				server.working.Add(1)
			case http.StateClosed, http.StateHijacked:
				server.working.Done()
			case http.StateActive, http.StateIdle:
			}
		},
	}
	var serving sync.WaitGroup
	defer serving.Wait()
	ended := make(chan error, len(listeners))
	for _, listener := range listeners {
		serving.Go(func() { ended <- httpServer.Serve(&mistakeListener{Listener: listener, monitor: server.monitor}) })
	}
	defer func() { _ = httpServer.Close() }()
	defer cancel() // which ends the connections that httpServer has handed over
	select {
	case <-ctx.Done():
		return nil
	case err := <-ended:
		return err
	}
}

// mistakeListener notices programs that don't speak HTTP.
type mistakeListener struct {
	net.Listener
	monitor *Monitor
}

// Accept returns the next connection.
func (listener *mistakeListener) Accept() (net.Conn, error) {
	connection, err := listener.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &checkedConnection{Conn: connection, monitor: listener.monitor}, nil
}

// checkedConnection looks at the first byte that a program sends.
type checkedConnection struct {
	net.Conn
	monitor *Monitor
	once    sync.Once
}

func (checked *checkedConnection) Read(buffer []byte) (int, error) {
	count, err := checked.Conn.Read(buffer)
	if count == 0 {
		return count, err
	}
	checked.once.Do(func() {
		var mistake error
		switch buffer[0] {
		case socks4Version, socks5.Version:
			mistake = errSOCKSToHTTP
		case tlsHandshake:
			mistake = errTLSToProxy
		default:
			return
		}
		checked.monitor.fail("", mistake)
		count, err = 0, io.EOF
	})
	return count, err
}

// NetConn returns the connection inside, as tls.Conn does.
func (checked *checkedConnection) NetConn() net.Conn { return checked.Conn }

func (server *Server) answerHTTP(response http.ResponseWriter, request *http.Request) {
	switch {
	case request.Method == http.MethodConnect:
		server.connectHTTP(response, request)
	case request.URL.Scheme == "http" && request.URL.Host != "":
		program := request.Context()
		server.forwarder.ServeHTTP(response, request.WithContext(context.WithValue(program, programKey{}, program)))
	case request.URL.Host == "":
		http.Error(response, "This is a proxy, not a website. Set it as the HTTP proxy of a program.", http.StatusBadRequest)
	default:
		http.Error(response, "This proxy needs a CONNECT request for anything but http:// addresses.", http.StatusBadRequest)
	}
}

func (server *Server) connectHTTP(response http.ResponseWriter, request *http.Request) {
	website, err := server.dial(request.Context(), request.Host)
	if err != nil {
		server.answerFailure(response, request, err)
		return
	}
	connection, buffers, err := http.NewResponseController(response).Hijack()
	if err != nil {
		_ = website.Close()
		return
	}
	stop := context.AfterFunc(request.Context(), func() { _ = connection.Close() })
	defer stop()
	// The program can have sent something before the answer.
	early, _ := buffers.Peek(buffers.Reader.Buffered())
	client := &clientConnection{Conn: connection, reader: io.MultiReader(bytes.NewReader(bytes.Clone(early)), connection)}
	_ = client.SetDeadline(time.Time{})
	_, _ = io.WriteString(client, connected) // a program that is gone is noticed below
	relay(client, website)
}

// answerFailure tells a program why there is no answer from a website.
func (server *Server) answerFailure(response http.ResponseWriter, request *http.Request, err error) {
	var reported *reportedError
	if !errors.As(err, &reported) {
		// Such as an answer that isn't HTTP. The error itself can have the
		// address of the hosted proxy in it.
		err = server.report(request.Context(), "", errors.New(request.Host+" gave no proper answer"))
	}
	var local *tunnel.LocalHostError
	var mail *tunnel.MailPortError
	statusCode := http.StatusBadGateway
	switch {
	case errors.As(err, &local), errors.As(err, &mail):
		statusCode = http.StatusForbidden
	case errors.Is(err, ErrNoProxies):
		statusCode = http.StatusServiceUnavailable
	}
	http.Error(response, "ur: "+strings.TrimRight(err.Error(), ".")+".", statusCode)
}
