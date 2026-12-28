package check

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/synmux/ur/internal/exit"
)

// ErrLostPing is the failure of a single ping that nobody answered.
var ErrLostPing = fmt.Errorf("no answer within %d seconds", int(exit.UsualPingPace.LongestAnswer.Seconds()))

// RunPings pings a target several times. The exit finds its address, and the pinger has to
// be at the same place. If nobody there carries pings, that is the obstacle in the
// report. The only error is that of the context.
func RunPings(ctx context.Context, target Target, through *exit.Exit, pinger *exit.Pinger) (Report, error) {
	address, problem := lookUp(ctx, target, through)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if problem != nil {
		return Report{Tries: []Try{{Problem: problem}}}, nil
	}
	times, err := pinger.Ping(ctx, address, Tries)
	switch {
	case ctx.Err() != nil:
		return Report{}, ctx.Err()
	case errors.Is(err, exit.ErrNoPings):
		return Report{Obstacle: err}, nil
	case err != nil: // such as for a name that leads to a local network
		return Report{Tries: []Try{{Problem: err}}}, nil
	}
	var report Report
	for _, took := range times {
		if took == 0 {
			report.Tries = append(report.Tries, Try{Problem: ErrLostPing})
			continue
		}
		report.Tries = append(report.Tries, Try{Answer: took})
	}
	return report, nil
}

// lookUp finds the address of a target. As in Run, a single failure proves nothing.
func lookUp(ctx context.Context, target Target, through *exit.Exit) (address netip.Addr, err error) {
	for range enoughFailures {
		limited, cancel := context.WithTimeout(ctx, longestTry)
		address, err = through.Lookup(limited, target.host)
		cancel()
		if err == nil || ctx.Err() != nil {
			return address, err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = ErrNoAnswer
		}
	}
	return address, err
}
