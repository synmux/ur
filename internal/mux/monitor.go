package mux

import (
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synmux/ur/internal/text"
)

// maximumFailures is how many different failures a Monitor remembers.
const maximumFailures = 50

var errSuspended = errors.New("the connection ended because its location is connecting again")

// Failure is something that went wrong, once or more often.
type Failure struct {
	// Place is where the connection would have come out, or empty.
	Place   string
	Message string
	Count   int
	Last    time.Time
}

// ConnectionStatus describes a live connection at one moment.
type ConnectionStatus struct {
	// Target is the host and port of the website.
	Target string
	// Place is where the connection comes out. It is empty before the
	// connection has its turn.
	Place   string
	Started time.Time
	// Open is false while the connection is being made.
	Open     bool
	Received int64
	Sent     int64
}

// Status is what a Monitor knows at one moment.
type Status struct {
	// Connections are the live ones, the oldest first.
	Connections []ConnectionStatus
	// Total counts every connection so far, and Received and Sent their data.
	Total    int
	Received int64
	Sent     int64
	// Failures are the latest ones, the newest last.
	Failures []Failure
}

// Monitor keeps track of connections and failures. Its zero value is not usable;
// call NewMonitor.
type Monitor struct {
	now      func() time.Time
	received atomic.Int64
	sent     atomic.Int64

	mutex       sync.Mutex
	connections []*connection
	total       int
	failures    []Failure
}

// NewMonitor returns a Monitor that has seen nothing yet.
func NewMonitor(now func() time.Time) *Monitor { return &Monitor{now: now} }

// Status returns what is going on.
func (monitor *Monitor) Status() Status {
	monitor.mutex.Lock()
	defer monitor.mutex.Unlock()
	status := Status{
		Total: monitor.total, Received: monitor.received.Load(), Sent: monitor.sent.Load(),
		Failures: slices.Clone(monitor.failures),
	}
	for _, live := range monitor.connections {
		described := live.description
		described.Received, described.Sent = live.received.Load(), live.sent.Load()
		status.Connections = append(status.Connections, described)
	}
	return status
}

// fail remembers a failure. The same one again only adds to its count.
func (monitor *Monitor) fail(place string, problem error) {
	monitor.mutex.Lock()
	defer monitor.mutex.Unlock()
	// Programs choose the names of websites, so the message can hold anything.
	failure := Failure{Place: place, Message: text.Printable(problem.Error()), Count: 1, Last: monitor.now()}
	monitor.failures = slices.DeleteFunc(monitor.failures, func(earlier Failure) bool {
		isSame := earlier.Place == failure.Place && earlier.Message == failure.Message
		if isSame {
			failure.Count += earlier.Count
		}
		return isSame
	})
	monitor.failures = append(monitor.failures, failure)
	if excess := len(monitor.failures) - maximumFailures; excess > 0 {
		monitor.failures = slices.Delete(monitor.failures, 0, excess)
	}
}

// connection is a live connection to a website.
type connection struct {
	monitor     *Monitor
	description ConnectionStatus // under the monitor's mutex, without the amounts of data
	received    atomic.Int64
	sent        atomic.Int64
}

func (monitor *Monitor) start(target string) *connection {
	started := &connection{
		monitor: monitor, description: ConnectionStatus{Target: text.Printable(target), Started: monitor.now()},
	}
	monitor.mutex.Lock()
	defer monitor.mutex.Unlock()
	monitor.connections = append(monitor.connections, started)
	monitor.total++
	return started
}

// update changes the description of a connection.
func (live *connection) update(change func(*ConnectionStatus)) {
	live.monitor.mutex.Lock()
	defer live.monitor.mutex.Unlock()
	change(&live.description)
}

func (live *connection) finish() {
	live.monitor.mutex.Lock()
	defer live.monitor.mutex.Unlock()
	live.monitor.connections = slices.DeleteFunc(live.monitor.connections, func(candidate *connection) bool {
		return candidate == live
	})
}

// trackedConnection counts what goes through a connection, and ends together
// with its route.
type trackedConnection struct {
	net.Conn
	target string
	live   *connection
	route  *route
	// release stops waiting for the end of the route.
	release func() bool
	// hasFinished is set when the program has nothing more to send.
	hasFinished atomic.Bool

	breakOnce sync.Once
	closeOnce sync.Once
	closeErr  error
}

func (tracked *trackedConnection) Read(buffer []byte) (int, error) {
	if tracked.hasFinished.Load() {
		tracked.limitSilence()
	}
	count, err := tracked.Conn.Read(buffer)
	tracked.live.received.Add(int64(count))
	tracked.live.monitor.received.Add(int64(count))
	switch {
	case err == nil, errors.Is(err, io.EOF):
		return count, err
	case tracked.route.lifetime.Err() != nil:
		return count, &reportedError{cause: errSuspended} // on purpose, so it is no failure
	case errors.Is(err, net.ErrClosed):
		return count, err
	}
	// The error itself is about addresses that say nothing to people.
	broken := errors.New("the connection to " + tracked.target + " broke off")
	if !tracked.hasFinished.Load() {
		tracked.breakOnce.Do(func() { tracked.live.monitor.fail(tracked.route.name, broken) })
	}
	return count, &reportedError{cause: broken}
}

func (tracked *trackedConnection) Write(contents []byte) (int, error) {
	count, err := tracked.Conn.Write(contents)
	tracked.live.sent.Add(int64(count))
	tracked.live.monitor.sent.Add(int64(count))
	if err != nil && tracked.route.lifetime.Err() != nil {
		return count, &reportedError{cause: errSuspended}
	}
	return count, err
}

// CloseWrite tells the website that nothing more comes. Most programs have gone by
// then, and many websites hang up on them without a proper end. That isn't a
// failure. A website that says nothing at all doesn't keep the connection forever.
func (tracked *trackedConnection) CloseWrite() error {
	tracked.hasFinished.Store(true)
	closeWrite(tracked.Conn)
	tracked.limitSilence() // for a Read that is waiting already
	return nil
}

// limitSilence gives the website some time for what it sends next.
func (tracked *trackedConnection) limitSilence() {
	_ = tracked.SetReadDeadline(time.Now().Add(longestSilence))
}

// NetConn returns the connection inside, as tls.Conn does.
func (tracked *trackedConnection) NetConn() net.Conn { return tracked.Conn }

func (tracked *trackedConnection) Close() error {
	tracked.closeOnce.Do(func() {
		tracked.release()
		tracked.live.finish()
		tracked.closeErr = tracked.Conn.Close()
	})
	return tracked.closeErr
}
