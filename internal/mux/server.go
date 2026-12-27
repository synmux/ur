package mux

import (
	"context"
	"errors"
	"net"
	"net/http/httputil"
	"sync"
	"time"

	"github.com/synmux/ur/internal/tunnel"
)

const (
	// handshakeTimeout is how long a program can take to say what it wants.
	handshakeTimeout = 30 * time.Second
	// The waits after a connection that couldn't be accepted, such as because
	// too many files are open.
	firstAcceptDelay   = 10 * time.Millisecond
	longestAcceptDelay = time.Second
)

// Server is a proxy for the programs on this computer. Its zero value is not
// usable; call NewSOCKS or NewHTTP.
type Server struct {
	rotation *Rotation
	monitor  *Monitor
	serve    func(ctx context.Context, listeners []net.Listener) error
	// These are only for HTTP. working is what to wait for at the end.
	forwarder *httputil.ReverseProxy
	working   sync.WaitGroup
}

// Serve accepts connections until the context ends. Then it closes the listeners
// and every connection, and returns when that is done. Call it only once.
func (server *Server) Serve(ctx context.Context, listeners []net.Listener) error {
	return server.serve(ctx, listeners)
}

// reportedError is a problem that the monitor knows about.
type reportedError struct{ cause error }

func (reported *reportedError) Error() string { return reported.cause.Error() }

func (reported *reportedError) Unwrap() error { return reported.cause }

// open makes a connection through the proxy whose turn it is. It starts again
// with another one when that is replaced or gone.
func (server *Server) open(
	ctx context.Context, target string, connect func(context.Context, tunnel.Dialer) (net.Conn, error),
) (*trackedConnection, error) {
	live := server.monitor.start(target)
	for {
		chosen, err := server.rotation.next(ctx)
		if err != nil {
			live.finish()
			return nil, server.report(ctx, "", err)
		}
		live.update(func(description *ConnectionStatus) { description.Place = chosen.name })
		connecting, cancel := context.WithCancel(ctx)
		release := context.AfterFunc(chosen.lifetime, cancel)
		connected, err := connect(connecting, chosen.dialer)
		release()
		cancel()
		if err == nil {
			live.update(func(description *ConnectionStatus) { description.Open = true })
			return &trackedConnection{
				Conn: connected, target: target, live: live, exit: chosen,
				release: context.AfterFunc(chosen.lifetime, func() { _ = connected.Close() }),
			}, nil
		}
		var failed *tunnel.Error
		switch {
		case ctx.Err() == nil && chosen.lifetime.Err() != nil && server.rotation.running.Err() == nil:
			continue // with the proxy that replaces it
		case ctx.Err() == nil && errors.As(err, &failed) && failed.Failure == tunnel.ProxyGone:
			server.monitor.fail(chosen.name, err)
			server.rotation.drop(chosen, err)
			continue // with another place
		}
		live.finish()
		return nil, server.report(ctx, chosen.name, err)
	}
}

// report tells the monitor about a problem, unless nobody waits for the
// connection any more.
func (server *Server) report(ctx context.Context, place string, problem error) error {
	if ctx.Err() == nil && server.rotation.running.Err() == nil {
		server.monitor.fail(place, problem)
	}
	return &reportedError{cause: problem}
}

// dial opens a connection to a website.
func (server *Server) dial(ctx context.Context, address string) (*trackedConnection, error) {
	if _, _, err := tunnel.CheckAddress(address); err != nil {
		return nil, server.report(ctx, "", err) // it would be the same from every place
	}
	return server.open(ctx, address, func(ctx context.Context, dialer tunnel.Dialer) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", address)
	})
}

// acceptAll serves each connection in a goroutine of its own, and returns after
// the last one.
func (server *Server) acceptAll(ctx context.Context, listeners []net.Listener, serve func(context.Context, net.Conn)) error {
	var working sync.WaitGroup
	defer working.Wait()
	for _, listener := range listeners {
		working.Go(func() {
			delay := firstAcceptDelay
			for {
				connection, err := listener.Accept()
				switch {
				case ctx.Err() != nil:
					if err == nil {
						_ = connection.Close()
					}
					return
				case err != nil:
					server.monitor.fail("", err)
					select {
					case <-time.After(delay):
					case <-ctx.Done():
					}
					delay = min(delay*2, longestAcceptDelay)
					continue
				}
				delay = firstAcceptDelay
				working.Go(func() {
					defer func() { _ = connection.Close() }()
					stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
					defer stop()
					serve(ctx, connection)
				})
			}
		})
	}
	<-ctx.Done()
	closeAll(listeners)
	return nil
}

func closeAll(listeners []net.Listener) {
	for _, listener := range listeners {
		_ = listener.Close()
	}
}
