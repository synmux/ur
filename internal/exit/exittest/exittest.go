// Package exittest is a stand-in for the connection to URnetwork, for tests only.
package exittest

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// startingPeople is how many people are at a place at first.
const startingPeople = 2

// Network is a stand-in for URnetwork with some websites behind it.
type Network struct {
	sites *websitetest.Network

	mutex       sync.Mutex
	devices     []*Device
	isEmpty     bool
	trouble     error
	isClosed    bool
	pings       Pings
	pingTrouble error
	pingDevices []*PingDevice
}

// New returns a network whose places all have people at once.
func New(sites *websitetest.Network) *Network { return &Network{sites: sites} }

// Open connects to a place.
func (network *Network) Open(secret string, destination exit.Destination) (exit.Device, error) {
	name, country := location.BestAvailable, "Iceland"
	if place := destination.Place; place != nil {
		name, country = location.Label(*place), place.Country
	}
	device := NewDevice(network.sites, name)
	device.Secret, device.IsResidentialOnly, device.country = secret, destination.ResidentialOnly, country
	network.mutex.Lock()
	defer network.mutex.Unlock()
	if network.isEmpty {
		device.SetTrouble(network.trouble)
	} else {
		device.Join(startingPeople)
	}
	network.devices = append(network.devices, device)
	return device, nil
}

// Close ends every connection.
func (network *Network) Close() {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.isClosed = true
}

// IsClosed reports whether somebody has closed the network.
func (network *Network) IsClosed() bool {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	return network.isClosed
}

// StartEmpty makes the places that are opened from now on have nobody, and says what
// the reason seems to be.
func (network *Network) StartEmpty(trouble error) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.isEmpty, network.trouble = true, trouble
}

// Devices returns everything that was opened, in order.
func (network *Network) Devices() []*Device {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	return slices.Clone(network.devices)
}

// Device is a stand-in for a connection that comes out in one place.
type Device struct {
	// Name is what a websitetest.Connection has as the user.
	Name string
	// Secret and IsResidentialOnly are what the device was opened with.
	Secret            string
	IsResidentialOnly bool

	sites   *websitetest.Network
	country string

	mutex   sync.Mutex
	people  []exit.Person
	avoided map[string]bool
	trouble error
	// joined counts everybody who has ever been there.
	joined     int
	hasNoMore  bool
	reconnects int
}

// NewDevice returns a device where nobody is yet.
func NewDevice(sites *websitetest.Network, name string) *Device {
	return &Device{Name: name, sites: sites, avoided: map[string]bool{}}
}

// Join makes some new people appear.
func (device *Device) Join(count int) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.joinLocked(count)
}

func (device *Device) joinLocked(count int) {
	for range count {
		device.joined++
		device.people = append(device.people, exit.Person{ID: fmt.Sprintf("%s %d", device.Name, device.joined), Country: device.country})
	}
}

// Return makes somebody come back, unless ur avoids them.
func (device *Device) Return(person exit.Person) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	if !device.avoided[person.ID] {
		device.people = append(device.people, person)
	}
}

// Leave makes everybody go, and says what the reason seems to be.
func (device *Device) Leave(trouble error) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.people, device.trouble = nil, trouble
}

// SetTrouble changes what is in the way, whoever is there.
func (device *Device) SetTrouble(trouble error) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.trouble = trouble
}

// RunOut makes nobody take the place of the people that are avoided.
func (device *Device) RunOut() {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.hasNoMore = true
}

// Reconnects counts how often the device started over.
func (device *Device) Reconnects() int {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	return device.reconnects
}

// DialContext reaches the stand-in websites. Without anybody there, it waits.
func (device *Device) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if len(device.People()) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return device.sites.Dial(ctx, device.Name, network, address)
}

// People returns those who are there.
func (device *Device) People() []exit.Person {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	return slices.Clone(device.people)
}

// Trouble returns what is in the way.
func (device *Device) Trouble() error {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	return device.trouble
}

// Avoid replaces some people with others.
func (device *Device) Avoid(people []exit.Person) {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	for _, person := range people {
		device.avoided[person.ID] = true
	}
	before := len(device.people)
	device.people = slices.DeleteFunc(device.people, func(person exit.Person) bool { return device.avoided[person.ID] })
	if !device.hasNoMore {
		device.joinLocked(before - len(device.people))
	}
}

// Reconnect lets anybody come back.
func (device *Device) Reconnect() {
	device.mutex.Lock()
	defer device.mutex.Unlock()
	device.reconnects++
	clear(device.avoided)
	device.people = nil
	device.joinLocked(startingPeople)
}
