package mux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"slices"
	"strconv"
	"syscall"
	"time"
)

const (
	highestPort = 65535
	// firstFreePort is the lowest port that every user can listen on. Windows has no
	// such limit.
	firstFreePort = 1024
	// longestPortCheck is how long another program has to accept a connection.
	// On this computer that takes no time.
	longestPortCheck = 200 * time.Millisecond
)

// loopbackHosts are the addresses that programs try for "localhost". Only this
// computer can reach them.
var loopbackHosts = []string{"127.0.0.1", "::1"}

// takenErrors say that another program has a port. The numbers are those of
// Windows, for a port that is in use and for one that is set aside.
var takenErrors = []error{syscall.EADDRINUSE, syscall.Errno(10048), syscall.Errno(10013)}

// Listen opens the first free port from the wanted one up. It returns the port,
// and a listener for each kind of IP address that this computer has.
func Listen(ctx context.Context, wanted int) ([]net.Listener, int, error) {
	for port := wanted; port <= highestPort; port++ {
		listeners, err := listenOn(ctx, port)
		switch {
		case ctx.Err() != nil:
			closeAll(listeners)
			return nil, 0, ctx.Err()
		case err == nil:
			return listeners, port, nil
		case !isTaken(err):
			return nil, 0, explainPort(port, err)
		}
	}
	return nil, 0, fmt.Errorf("every port from %d up is taken", wanted)
}

// explainPort says why ur can't use a port that isn't taken.
func explainPort(port int, problem error) error {
	if errors.Is(problem, fs.ErrPermission) && port < firstFreePort {
		return fmt.Errorf("couldn't listen on port %d, because this computer keeps the ports below %d for administrators. "+
			"Choose a higher one, such as `--port 1080`", port, firstFreePort)
	}
	return fmt.Errorf("couldn't listen on port %d: %w", port, problem)
}

func isTaken(err error) bool {
	return slices.ContainsFunc(takenErrors, func(taken error) bool { return errors.Is(err, taken) })
}

// listenOn opens one port, or fails with one of takenErrors.
func listenOn(ctx context.Context, port int) ([]net.Listener, error) {
	var listeners []net.Listener
	for _, host := range loopbackHosts {
		address := net.JoinHostPort(host, strconv.Itoa(port))
		// macOS lets a program take 127.0.0.1 away from another one that listens
		// on every address, so a free port isn't enough.
		if isAnswered(ctx, address) {
			closeAll(listeners)
			return nil, syscall.EADDRINUSE
		}
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
		switch {
		case err == nil:
			listeners = append(listeners, listener)
		case len(listeners) > 0 && !isTaken(err):
			// This computer has no IPv6, for which systems have various errors.
			// The proxy works without it, whatever the reason is.
		default:
			closeAll(listeners)
			return nil, err
		}
	}
	return listeners, nil
}

// isAnswered reports whether a program accepts connections at an address of this
// computer.
func isAnswered(ctx context.Context, address string) bool {
	connection, err := (&net.Dialer{Timeout: longestPortCheck}).DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}
