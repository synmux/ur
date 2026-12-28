package exit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/websites"
)

const (
	// flowIdleTimeout is how long a server for UDP can be silent before ur forgets
	// it. URnetwork itself waits longer.
	flowIdleTimeout = 2 * time.Minute
	// mostFlows is how many servers a program can talk to at once. The one that was
	// used least recently makes room for another.
	mostFlows = 256
	// flowQueueLength is how many datagrams wait on each side. More of them are
	// dropped, as in any network that is too slow.
	flowQueueLength = 64
	// largestDatagram is the most that UDP can hold.
	largestDatagram = 64 << 10
)

// association carries the UDP datagrams of one program, for any number of servers.
// Each server has a flow of its own.
type association struct {
	exit     *Exit
	running  context.Context
	end      context.CancelFunc
	received chan []byte
	working  sync.WaitGroup

	mutex sync.Mutex
	flows map[socks5.Address]*flow
	// failures are for the next datagram to the same server. There are never more
	// than mostFlows.
	failures map[socks5.Address]error
}

// flow is the way to one server for UDP.
type flow struct {
	address socks5.Address
	// waiting has what still has to be sent.
	waiting chan []byte
	// running ends together with the flow, which stays known for a moment longer.
	running context.Context
	end     context.CancelFunc
	// used is when a datagram last went either way. It is under the association's
	// mutex.
	used time.Time
}

// Associate opens a relay for UDP. Each Write on it sends one datagram, and each
// Read receives one, with the server's address in front as in
// socks5.AppendDatagram. It works until it is closed.
//
// Write returns before the datagram has left. So when a server can't be reached,
// the next Write to it says why.
func (exit *Exit) Associate(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	running, end := context.WithCancel(context.Background())
	return &association{
		exit: exit, running: running, end: end, received: make(chan []byte, flowQueueLength),
		flows: map[socks5.Address]*flow{}, failures: map[socks5.Address]error{},
	}, nil
}

// Read receives a datagram.
func (relay *association) Read(buffer []byte) (int, error) {
	select {
	case datagram := <-relay.received:
		return copy(buffer, datagram), nil
	case <-relay.running.Done():
		return 0, net.ErrClosed
	}
}

// Write sends a datagram. It refuses the same addresses as DialContext.
func (relay *association) Write(datagram []byte) (int, error) {
	address, contents, err := socks5.ParseDatagram(datagram)
	if err != nil {
		return 0, fmt.Errorf("couldn't read a UDP datagram: %w", err)
	}
	towards, err := relay.flowTo(address)
	if err != nil {
		return 0, err
	}
	select {
	case towards.waiting <- bytes.Clone(contents):
	default:
	}
	return len(datagram), nil
}

// flowTo returns the way to a server, which it opens if there is none.
func (relay *association) flowTo(address socks5.Address) (*flow, error) {
	relay.mutex.Lock()
	defer relay.mutex.Unlock()
	if relay.running.Err() != nil {
		return nil, net.ErrClosed
	}
	if failure, hasFailed := relay.failures[address]; hasFailed {
		delete(relay.failures, address)
		return nil, failure
	}
	now := time.Now()
	if known, isKnown := relay.flows[address]; isKnown && known.running.Err() == nil {
		known.used = now
		return known, nil
	}
	if _, _, err := websites.CheckAddress(address.String()); err != nil {
		return nil, err
	}
	delete(relay.flows, address) // which is ending, so no other one has to make room
	if len(relay.flows) >= mostFlows {
		relay.forgetOldestLocked()
	}
	running, end := context.WithCancel(relay.running)
	opened := &flow{address: address, waiting: make(chan []byte, flowQueueLength), running: running, end: end, used: now}
	relay.flows[address] = opened
	relay.working.Go(func() {
		defer relay.forget(opened)
		relay.carry(opened)
	})
	return opened, nil
}

func (relay *association) forgetOldestLocked() {
	var oldest *flow
	for _, candidate := range relay.flows {
		if oldest == nil || candidate.used.Before(oldest.used) {
			oldest = candidate
		}
	}
	oldest.end()
	delete(relay.flows, oldest.address)
}

// forget ends a flow, unless another one has taken its place.
func (relay *association) forget(ended *flow) {
	relay.mutex.Lock()
	defer relay.mutex.Unlock()
	ended.end()
	if relay.flows[ended.address] == ended {
		delete(relay.flows, ended.address)
	}
}

// fail ends a flow that can't reach its server, and keeps the reason for the next
// datagram. That happens in one step, or a datagram could still join the flow.
func (relay *association) fail(failed *flow, reason error) {
	relay.mutex.Lock()
	defer relay.mutex.Unlock()
	if failed.running.Err() != nil {
		return // nobody wants it any more, which is the reason
	}
	failed.end()
	if len(relay.failures) >= mostFlows {
		clear(relay.failures) // of servers that the program seems to have given up on
	}
	relay.failures[failed.address] = reason
}

// carry sends and receives datagrams until the flow has been silent for a while.
func (relay *association) carry(current *flow) {
	connection, err := relay.exit.dialUDP(current.running, current.address)
	if err != nil {
		relay.fail(current, err)
		return
	}
	stop := context.AfterFunc(current.running, func() { _ = connection.Close() })
	defer stop()
	defer func() { _ = connection.Close() }()
	relay.working.Go(func() {
		defer current.end() // without a way back, a flow is of no use
		relay.receive(connection, current)
	})
	silence := time.NewTimer(flowIdleTimeout)
	defer silence.Stop()
	for {
		select {
		case contents := <-current.waiting:
			if _, err := connection.Write(contents); errors.Is(err, net.ErrClosed) {
				current.end()
				return
			} // any other loss is up to the program
		case <-silence.C:
			left := relay.endIfSilent(current)
			if left <= 0 {
				return
			}
			silence.Reset(left)
		case <-current.running.Done():
			return
		}
	}
}

// endIfSilent ends a flow that nobody has used for long enough. Otherwise, it
// returns how much of that time is left.
func (relay *association) endIfSilent(current *flow) time.Duration {
	relay.mutex.Lock()
	defer relay.mutex.Unlock()
	left := flowIdleTimeout - time.Since(current.used)
	if left <= 0 {
		current.end() // now, or a datagram could still join it
	}
	return left
}

// receive passes on what comes back from a server.
func (relay *association) receive(connection net.Conn, current *flow) {
	source := sourceOf(connection, current.address)
	buffer := make([]byte, largestDatagram)
	for {
		length, err := connection.Read(buffer)
		if err != nil {
			return
		}
		relay.mutex.Lock()
		current.used = time.Now()
		relay.mutex.Unlock()
		datagram, err := socks5.AppendDatagram(nil, source, buffer[:length])
		if err != nil {
			return // which only a strange address could cause
		}
		select {
		case relay.received <- datagram:
		default:
		}
	}
}

// sourceOf returns the address that datagrams from a server come from. Programs
// expect an IP address there, also when they sent to a name.
func sourceOf(connection net.Conn, asked socks5.Address) socks5.Address {
	udpAddress, isUDP := connection.RemoteAddr().(*net.UDPAddr)
	if !isUDP {
		return asked
	}
	address := udpAddress.AddrPort()
	return socks5.Address{Host: address.Addr().Unmap().String(), Port: address.Port()}
}

// dialUDP opens the way to a server for UDP.
func (exit *Exit) dialUDP(ctx context.Context, server socks5.Address) (net.Conn, error) {
	if _, err := netip.ParseAddr(server.Host); err == nil {
		return exit.DialContext(ctx, "udp", server.String())
	}
	// Given a name and "udp", URnetwork's SDK sends the first datagram over IPv6 and
	// IPv4, and holds the others back until there is an answer. That would be the end
	// of a flow whose first datagram got lost.
	connection, err := exit.DialContext(ctx, "udp4", server.String())
	if isMissing(err) && ctx.Err() == nil {
		return exit.DialContext(ctx, "udp6", server.String())
	}
	return connection, err
}

// Close ends the relay and waits for its flows.
func (relay *association) Close() error {
	relay.mutex.Lock()
	relay.end()
	relay.mutex.Unlock()
	relay.working.Wait()
	return nil
}

// LocalAddr returns nothing useful, because each flow has an address of its own.
func (relay *association) LocalAddr() net.Addr { return &net.UDPAddr{} }

// RemoteAddr returns nothing useful either.
func (relay *association) RemoteAddr() net.Addr { return &net.UDPAddr{} }

// SetDeadline isn't possible. Close interrupts a Read, and Write never waits.
func (relay *association) SetDeadline(time.Time) error { return os.ErrNoDeadline }

// SetReadDeadline is SetDeadline.
func (relay *association) SetReadDeadline(time.Time) error { return os.ErrNoDeadline }

// SetWriteDeadline is SetDeadline.
func (relay *association) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }
