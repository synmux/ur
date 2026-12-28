package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// catchingSignals is the key for what stops ur from catching signals. It is in the
// context, because the commands that need it only have that in common with Run.
type catchingSignals struct{}

// catchSignals returns a context that ends with the first signal that should end the
// command, and what stops that. Any more signals do nothing, because people press Ctrl-C
// several times.
func catchSignals(ctx context.Context) (context.Context, func()) {
	caught, end := context.WithCancel(ctx)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, endingSignals()...)
	go func() {
		select {
		case <-signals:
			end()
		case <-caught.Done():
		}
	}()
	stopCatching := func() { signal.Stop(signals) }
	return context.WithValue(caught, catchingSignals{}, stopCatching), func() {
		stopCatching()
		end()
	}
}

// stopCatchingSignals lets the next signal end ur at once. The command itself goes on.
func stopCatchingSignals(ctx context.Context) {
	if stop, isCatching := ctx.Value(catchingSignals{}).(func()); isCatching {
		stop()
	}
}

// endingSignals are the signals that end a command. It gets to clean up first, also
// when somebody closes the terminal, unless nohup keeps it running then.
func endingSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}
