package exittest

import (
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/location"
)

// QuickPingPace is for tests that can't have a clock of their own.
var QuickPingPace = exit.PingPace{
	Interval: 5 * time.Millisecond, LongestAnswer: 100 * time.Millisecond, Company: time.Millisecond, Search: 200 * time.Millisecond,
}

// Pings says what becomes of pings.
type Pings struct {
	// PeopleWithout is how many people come first who don't carry any pings.
	PeopleWithout int
	// Silent are the addresses that don't answer pings.
	Silent []netip.Addr
	// Lost are the numbers of the pings in a series that nobody answers.
	Lost []uint16
	// Delay is how long an answer takes.
	Delay time.Duration
}

// PingDevice is a stand-in for a connection that only carries pings.
type PingDevice struct {
	// Name is the place, and Secret what the device was opened with.
	Name   string
	Secret string

	rules Pings

	mutex    sync.Mutex
	answered func(exit.Ping)
	people   []exit.Person
	carriers map[string]bool
	joined   int
	sent     []exit.Ping
}

// NewPingDevice returns a device where some people are.
func NewPingDevice(rules Pings) *PingDevice {
	device := &PingDevice{rules: rules, carriers: map[string]bool{}}
	device.joinLocked(startingPeople)
	return device
}

func (device *PingDevice) joinLocked(count int) {
	for range count {
		device.joined++
		person := exit.Person{ID: fmt.Sprintf("pinger %d", device.joined)}
		device.people = append(device.people, person)
		device.carriers[person.ID] = device.joined > device.rules.PeopleWithout
	}
}

// Listen sets what to call with every answer.
func (device *PingDevice) Listen(answered func(exit.Ping)) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.answered = answered
}

// Send sends a ping through everybody who is there.
func (device *PingDevice) Send(ping exit.Ping) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.sent = append(device.sent, ping)
	if slices.Contains(device.rules.Silent, ping.Address) || slices.Contains(device.rules.Lost, ping.Sequence) {
		return
	}
	for _, person := range device.people {
		if device.carriers[person.ID] {
			time.AfterFunc(device.rules.Delay, func() { device.answered(ping) })
		}
	}
}

// Sent returns every ping, in order.
func (device *PingDevice) Sent() []exit.Ping {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	return slices.Clone(device.sent)
}

// People returns those who are there.
func (device *PingDevice) People() []exit.Person {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	return slices.Clone(device.people)
}

// Avoid replaces some people with others.
func (device *PingDevice) Avoid(people []exit.Person) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	before := len(device.people)
	device.people = slices.DeleteFunc(device.people, func(person exit.Person) bool { return slices.Contains(people, person) })
	device.joinLocked(before - len(device.people))
}

// SetPings says what becomes of pings on the devices that are opened from now on. With
// a trouble, none can be opened.
func (network *Network) SetPings(rules Pings, trouble error) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.pings, network.pingTrouble = rules, trouble
}

// OpenPings connects to a place for pings.
func (network *Network) OpenPings(access api.DeviceAccess, place *api.Location) (exit.PingDevice, error) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	if network.pingTrouble != nil {
		return nil, network.pingTrouble
	}
	device := NewPingDevice(network.pings)
	device.Name, device.Secret = location.BestAvailable, access.Secret
	if place != nil {
		device.Name = location.Label(*place)
	}
	network.pingDevices = append(network.pingDevices, device)
	return device, nil
}

// PingDevices returns everything that was opened for pings, in order.
func (network *Network) PingDevices() []*PingDevice {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	return slices.Clone(network.pingDevices)
}
