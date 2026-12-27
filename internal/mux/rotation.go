// Package mux runs a SOCKS or HTTP proxy on this computer, and sends each
// connection on through one of several hosted proxies.
package mux

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"

	"github.com/synmux/ur/internal/tunnel"
)

// ErrNoProxies means that no place has a proxy, and that none is on its way.
var ErrNoProxies = errors.New("none of the locations has a working proxy")

// PlaceState says whether connections can use a place.
type PlaceState int

// The states of a place.
const (
	// Changing means that the place gets a proxy soon. It is the first state.
	Changing PlaceState = iota
	// Ready means that connections can use the place.
	Ready
	// Failed means that the place has no proxy, and gets none by itself.
	Failed
)

// PlaceStatus describes a place at one moment.
type PlaceStatus struct {
	Name  string
	State PlaceState
	// Problem says why a place failed.
	Problem error
}

// exit is a hosted proxy that connections can use until its context ends.
type exit struct {
	name     string
	dialer   tunnel.Dialer
	lifetime context.Context
	end      context.CancelFunc
}

type place struct {
	name string
	// exit is nil when the place has no proxy, and then problem says why.
	// Without a problem, it is getting one.
	exit    *exit
	problem error
}

func (current *place) state() PlaceState {
	switch {
	case current.exit != nil:
		return Ready
	case current.problem != nil:
		return Failed
	}
	return Changing
}

// Rotation hands out places in a random order. Every place gets its turn before
// one gets another. Its zero value is not usable; call NewRotation.
type Rotation struct {
	running context.Context

	mutex  sync.Mutex
	places []*place
	// round holds the places that still get a turn before the next shuffle.
	round []int
	// changed is closed, and replaced, when a place changes its state.
	changed chan struct{}
}

// NewRotation returns places that wait for their proxies. The end of the context
// ends every connection.
func NewRotation(ctx context.Context, names []string) *Rotation {
	rotation := &Rotation{running: ctx, changed: make(chan struct{})}
	for _, name := range names {
		rotation.places = append(rotation.places, &place{name: name})
	}
	return rotation
}

// Use gives a place its proxy.
func (rotation *Rotation) Use(index int, dialer tunnel.Dialer) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	lifetime, end := context.WithCancel(rotation.running)
	changing := rotation.places[index]
	rotation.changeLocked(changing, &exit{name: changing.name, dialer: dialer, lifetime: lifetime, end: end}, nil)
}

// Fail takes a place out of use, with the reason.
func (rotation *Rotation) Fail(index int, problem error) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	rotation.changeLocked(rotation.places[index], nil, problem)
}

// Suspend ends every connection, and returns what the places were like just
// before. New connections wait until a place gets a proxy again.
func (rotation *Rotation) Suspend() []PlaceStatus {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	before := rotation.statusLocked()
	for _, suspended := range rotation.places {
		rotation.changeLocked(suspended, nil, nil)
	}
	return before
}

// Status describes the places in their first order.
func (rotation *Rotation) Status() []PlaceStatus {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	return rotation.statusLocked()
}

func (rotation *Rotation) statusLocked() []PlaceStatus {
	statuses := make([]PlaceStatus, 0, len(rotation.places))
	for _, listed := range rotation.places {
		statuses = append(statuses, PlaceStatus{Name: listed.name, State: listed.state(), Problem: listed.problem})
	}
	return statuses
}

func (rotation *Rotation) changeLocked(changing *place, next *exit, problem error) {
	if changing.exit != nil {
		changing.exit.end()
	}
	changing.exit, changing.problem = next, problem
	close(rotation.changed)
	rotation.changed = make(chan struct{})
}

// drop takes a proxy out of use if its place still has it.
func (rotation *Rotation) drop(unusable *exit, problem error) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	for _, candidate := range rotation.places {
		if candidate.exit == unusable {
			rotation.changeLocked(candidate, nil, problem)
		}
	}
}

// next returns the proxy whose turn it is, and waits for one while the places
// are changing.
func (rotation *Rotation) next(ctx context.Context) (*exit, error) {
	for {
		chosen, changed, err := rotation.choose()
		if chosen != nil || err != nil {
			return chosen, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-rotation.running.Done():
			return nil, rotation.running.Err()
		}
	}
}

// choose returns the proxy whose turn it is, or a channel that says when to try
// again.
func (rotation *Rotation) choose() (*exit, <-chan struct{}, error) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	ready, changing := 0, 0
	for _, counted := range rotation.places {
		switch counted.state() {
		case Ready:
			ready++
		case Changing:
			changing++
		case Failed:
		}
	}
	switch {
	case ready == 0 && changing == 0:
		return nil, nil, ErrNoProxies
	case ready == 0:
		return nil, rotation.changed, nil
	}
	for {
		if len(rotation.round) == 0 {
			rotation.round = rand.Perm(len(rotation.places))
		}
		candidate := rotation.places[rotation.round[0]]
		rotation.round = rotation.round[1:]
		if candidate.exit != nil {
			return candidate.exit, nil, nil
		}
	}
}
