package mux

import (
	"context"
	"errors"
	"net"
	"net/http/httputil"
	"sync"
	"time"

	"github.com/synmux/ur/internal/websites"
)

const (
	// handshakeTimeout is how long a program can take to say what it wants.
	handshakeTimeout = 30 * time.Second
	// The waits after a connection that couldn't be accepted.
	firstAcceptDelay   = 10 * time.Millisecond
	longestAcceptDelay = time.Second
)

// errNoRoom is for every reason not to accept a connection. All of them are that this
// computer, or this program, has too much open.
var errNoRoom = errors.New("too many connections are open on this computer for ur to take another one. Close some programs")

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

// open makes a connection through the place whose turn it is. It starts again when
// that place goes out of use in the meantime.
func (server *Server) open(
	ctx context.Context, target string, connect func(context.Context, websites.Dialer) (net.Conn, error),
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
		release := context.AfterFunc(chosen.ready, cancel)
		connected, err := connect(connecting, chosen.dialer)
		release()
		cancel()
		if err == nil {
			live.update(func(description *ConnectionStatus) { description.Open = true })
			return &trackedConnection{
				Conn: connected, target: target, live: live, route: chosen.route,
				release: context.AfterFunc(chosen.lifetime, func() { _ = connected.Close() }),
			}, nil
		}
		if ctx.Err() == nil && chosen.ready.Err() != nil && server.rotation.running.Err() == nil {
			continue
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
	if _, _, err := websites.CheckAddress(address); err != nil {
		return nil, server.report(ctx, "", err) // it would be the same from every place
	}
	return server.open(ctx, address, func(ctx context.Context, dialer websites.Dialer) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", address)
	})
}

// accept returns the next connection. While this computer has no room for it, that
// waits, because there can be some again at any time. An error means that the listener
// or the context has ended.
func (server *Server) accept(ctx context.Context, listener net.Listener) (net.Conn, error) {
	for delay := firstAcceptDelay; ; delay = min(delay*2, longestAcceptDelay) {
		connection, err := listener.Accept()
		if err == nil || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
			return connection, err
		}
		server.monitor.fail("", errNoRoom)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// acceptAll serves each connection in a goroutine of its own, and returns after
// the last one.
func (server *Server) acceptAll(ctx context.Context, listeners []net.Listener, serve func(context.Context, net.Conn)) error {
	var working sync.WaitGroup
	defer working.Wait()
	for _, listener := range listeners {
		working.Go(func() {
			for {
				connection, err := server.accept(ctx, listener)
				if err != nil {
					return
				}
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
