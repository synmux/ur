// Package mux runs a SOCKS or HTTP proxy on this computer, and sends each
// connection on through one of several places.
package mux

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"

	"github.com/synmux/ur/internal/websites"
)

// ErrNoPlaces means that connections can't use any place, and that this isn't
// about to change.
var ErrNoPlaces = errors.New("none of the locations works at the moment")

// PlaceState says whether connections can use a place.
type PlaceState int

// The states of a place.
const (
	// Changing means that connections can probably use the place soon. It is the
	// first state.
	Changing PlaceState = iota
	// Ready means that connections can use the place.
	Ready
	// Failed means that connections can't use the place, and that nobody knows for
	// how long.
	Failed
)

// PlaceStatus describes a place at one moment.
type PlaceStatus struct {
	Name  string
	State PlaceState
	// Problem says why a place failed.
	Problem error
}

// route is a way out that connections can use until its context ends.
type route struct {
	name     string
	dialer   websites.Dialer
	lifetime context.Context
	end      context.CancelFunc
}

// turn is what one new connection gets.
type turn struct {
	*route
	// ready ends when the place isn't ready any more. A connection that is still
	// being made then goes to another place.
	ready context.Context
}

type place struct {
	name string
	// route is what the place's connections use. A place that isn't ready can still
	// have one, for the connections that it has already.
	route    *route
	state    PlaceState
	problem  error
	ready    context.Context
	endReady context.CancelFunc
}

// Rotation hands out places in a random order. Every place gets its turn before
// one gets another. Its zero value is not usable; call NewRotation.
type Rotation struct {
	running context.Context

	mutex  sync.Mutex
	places []*place
	// round holds the places that still get a turn before the next shuffle.
	round []int
	// latest is the place that had the latest turn, or -1 before the first one.
	latest int
	// changed is closed, and replaced, whenever a place changes its state.
	changed chan struct{}
}

// NewRotation returns places that nobody can use yet. The end of the context ends
// every connection.
func NewRotation(ctx context.Context, names []string) *Rotation {
	rotation := &Rotation{running: ctx, latest: -1, changed: make(chan struct{})}
	for _, name := range names {
		rotation.places = append(rotation.places, &place{name: name, endReady: func() {}})
	}
	return rotation
}

// Use makes a place ready. The connections that it has already go on when they use
// the same dialer.
func (rotation *Rotation) Use(index int, dialer websites.Dialer) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	changing := rotation.places[index]
	if changing.route == nil || changing.route.dialer != dialer {
		rotation.suspendLocked(changing)
		lifetime, end := context.WithCancel(rotation.running)
		changing.route = &route{name: changing.name, dialer: dialer, lifetime: lifetime, end: end}
	}
	rotation.changeLocked(changing, Ready, nil)
}

// Pause keeps new connections away from a place until Use. The ones that it has
// already go on. Without a problem, they wait for the place when there is no other.
func (rotation *Rotation) Pause(index int, problem error) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	state := Changing
	if problem != nil {
		state = Failed
	}
	rotation.changeLocked(rotation.places[index], state, problem)
}

// Suspend ends every connection. New ones wait until a place is ready again.
func (rotation *Rotation) Suspend() {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	for _, suspended := range rotation.places {
		rotation.suspendLocked(suspended)
	}
}

func (rotation *Rotation) suspendLocked(suspended *place) {
	if suspended.route != nil {
		suspended.route.end()
		suspended.route = nil
	}
	rotation.changeLocked(suspended, Changing, nil)
}

// Status describes the places in their first order.
func (rotation *Rotation) Status() []PlaceStatus {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	statuses := make([]PlaceStatus, 0, len(rotation.places))
	for _, listed := range rotation.places {
		statuses = append(statuses, PlaceStatus{Name: listed.name, State: listed.state, Problem: listed.problem})
	}
	return statuses
}

func (rotation *Rotation) changeLocked(changing *place, state PlaceState, problem error) {
	changing.problem = problem
	if changing.state == state {
		return // nobody waits for another reason
	}
	changing.state = state
	changing.endReady()
	if state == Ready {
		changing.ready, changing.endReady = context.WithCancel(rotation.running)
	}
	close(rotation.changed)
	rotation.changed = make(chan struct{})
}

// next returns the place whose turn it is, and waits for one while the places are
// changing.
func (rotation *Rotation) next(ctx context.Context) (turn, error) {
	for {
		chosen, changed, err := rotation.choose()
		if changed == nil {
			return chosen, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return turn{}, ctx.Err()
		case <-rotation.running.Done():
			return turn{}, rotation.running.Err()
		}
	}
}

// choose returns the place whose turn it is, or a channel that says when to try
// again.
func (rotation *Rotation) choose() (chosen turn, changed <-chan struct{}, err error) {
	rotation.mutex.Lock()
	defer rotation.mutex.Unlock()
	ready, changing := 0, 0
	for _, counted := range rotation.places {
		switch counted.state {
		case Ready:
			ready++
		case Changing:
			changing++
		case Failed:
		}
	}
	switch {
	case ready == 0 && changing == 0:
		return turn{}, nil, ErrNoPlaces
	case ready == 0:
		return turn{}, rotation.changed, nil
	}
	for {
		if len(rotation.round) == 0 {
			rotation.round = rotation.shuffleLocked(ready > 1)
		}
		index := rotation.round[0]
		rotation.round = rotation.round[1:]
		if candidate := rotation.places[index]; candidate.state == Ready {
			rotation.latest = index
			return turn{route: candidate.route, ready: candidate.ready}, nil, nil
		}
	}
}

// shuffleLocked returns the places in a random order, for a new round. At least one
// has to be ready. If others are too, the one that had the latest turn isn't the first
// again, or two connections in a row would come out of the same place.
func (rotation *Rotation) shuffleLocked(hasOthers bool) []int {
	for {
		round := rand.Perm(len(rotation.places))
		first := slices.IndexFunc(round, func(index int) bool { return rotation.places[index].state == Ready })
		if !hasOthers || round[first] != rotation.latest {
			return round
		}
	}
}
