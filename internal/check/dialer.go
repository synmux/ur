package check

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/synmux/ur/internal/websites"
)

// timedDialer notes how long the first connection of a try takes.
type timedDialer struct {
	dialer websites.Dialer

	mutex sync.Mutex
	first time.Duration
}

// DialContext opens a connection to a website, given as a host and port.
func (timed *timedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	started := time.Now()
	connection, err := timed.dialer.DialContext(ctx, network, address)
	took := since(started)
	if err != nil {
		return nil, err
	}
	timed.mutex.Lock()
	defer timed.mutex.Unlock()
	if timed.first == 0 {
		timed.first = took
	}
	return connection, nil
}

func (timed *timedDialer) firstConnect() time.Duration {
	timed.mutex.Lock()
	defer timed.mutex.Unlock()
	return timed.first
}

// since returns how much time went by, which is never zero, because that stands for a
// time that wasn't measured. The clock of Windows can stand still for a moment.
func since(started time.Time) time.Duration { return max(time.Since(started), 1) }
