package exit

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"

	"github.com/synmux/ur/internal/api"
)

const (
	pingTimeToLive = 64
	// pingPayload is as much as other programs send, because some servers drop smaller
	// pings.
	pingPayload = 32
	// longestSend is how long a ping can wait for its turn.
	longestSend = time.Second
	icmpNumber  = 1 // of ICMP among the protocols on top of IP
)

// pingSource is where pings seem to come from inside this program. The person who
// passes them on puts their own address there.
var pingSource = netip.MustParseAddr("169.254.9.9")

// OpenPings starts to connect for pings only. The SDK's own device can't carry them,
// because it leaves them turned off, so this goes one layer deeper.
func (network *sdkNetwork) OpenPings(access api.DeviceAccess, place *api.Location) (PingDevice, error) {
	spec, err := providerSpecFor(place)
	if err != nil {
		return nil, err
	}
	deviceID, err := connect.ParseId(access.ClientID)
	if err != nil {
		return nil, fmt.Errorf("URnetwork sent a device ID that ur can't read: %w", err)
	}
	generator := connect.NewApiMultiClientGeneratorWithDefaults(
		network.running, []*connect.ProviderSpec{spec}, connect.NewClientStrategyWithDefaults(network.running),
		[]connect.Id{deviceID}, network.apiURL, access.Secret, network.platformURL,
		deviceDescription, deviceSpec, network.version, &deviceID,
	)
	device := &sdkPingDevice{source: connect.SourceId(deviceID)}
	// It drops every answer until somebody listens.
	device.client = connect.NewRemoteUserNatMultiClient(network.running, generator, nil, protocol.ProvideMode_Public, pingSettings())
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.closers = append(network.closers, device.client)
	return device, nil
}

// pingSettings are what a connection for pings starts with.
func pingSettings() *connect.MultiClientSettings {
	settings := connect.DefaultMultiClientSettings()
	settings.EnableIcmp = true
	// Otherwise, some of URnetwork's rules can send a packet out by this computer's own
	// connection.
	settings.NeverRouteLocally = true
	return settings
}

// providerSpecFor describes a place the way that the lower layer of the SDK wants it.
func providerSpecFor(place *api.Location) (*connect.ProviderSpec, error) {
	if place == nil {
		return &connect.ProviderSpec{BestAvailable: true}, nil
	}
	identifier, err := connect.ParseId(place.ID)
	if err != nil {
		return nil, fmt.Errorf("URnetwork sent a location ID that ur can't read: %w", err)
	}
	return &connect.ProviderSpec{LocationId: &identifier}, nil
}

// sdkPingDevice is a PingDevice on the lower layer of URnetwork's SDK.
type sdkPingDevice struct {
	client *connect.RemoteUserNatMultiClient
	source connect.TransferPath
}

// Listen sets what to call with every answer.
func (device *sdkPingDevice) Listen(answered func(Ping)) {
	device.client.SetReceivePacketCallback(func(_ connect.TransferPath, _ protocol.ProvideMode, _ *connect.IpPath, packet []byte) {
		if ping, isAnswer := parsePingAnswer(packet); isAnswer {
			answered(ping)
		}
	})
}

// Send sends a ping through anybody who may be able to carry it.
func (device *sdkPingDevice) Send(ping Ping) {
	contents, err := pingPacket(ping)
	if err != nil {
		return
	}
	packet := connect.MessagePoolCopy(contents)
	if !device.client.SendPacket(device.source, protocol.ProvideMode_Network, packet, longestSend) {
		connect.MessagePoolReturn(packet)
	}
}

// People returns those who can be asked now.
func (device *sdkPingDevice) People() []Person {
	var people []Person
	for _, current := range device.client.Exits() {
		person := Person{ID: current.ProviderClientId.String()}
		if !current.Done && !slices.Contains(people, person) {
			people = append(people, person)
		}
	}
	return people
}

// Avoid stops using some people.
func (device *sdkPingDevice) Avoid(people []Person) {
	for _, person := range people {
		if identifier, err := connect.ParseId(person.ID); err == nil {
			device.client.RemoveProvider(identifier)
		}
	}
}

// pingPacket builds a whole IPv4 packet with a ping in it.
func pingPacket(ping Ping) ([]byte, error) {
	if !ping.Address.Is4() {
		return nil, fmt.Errorf("%s isn't an IPv4 address", ping.Address)
	}
	message := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{
		ID: int(ping.Flow), Seq: int(ping.Sequence), Data: make([]byte, pingPayload),
	}}
	contents, err := message.Marshal(nil) // with its checksum
	if err != nil {
		return nil, err
	}
	// ipv4.Header writes some fields the way that the system's own sockets want them,
	// which differs between systems.
	header := make([]byte, ipv4.HeaderLen, ipv4.HeaderLen+len(contents))
	header[0] = ipv4.Version<<4 | ipv4.HeaderLen/4
	binary.BigEndian.PutUint16(header[2:], uint16(ipv4.HeaderLen+len(contents)))
	header[8], header[9] = pingTimeToLive, icmpNumber
	copy(header[12:], pingSource.AsSlice())
	copy(header[16:], ping.Address.AsSlice())
	binary.BigEndian.PutUint16(header[10:], checksum(header))
	return append(header, contents...), nil
}

// parsePingAnswer reads a packet that may be the answer to a ping.
func parsePingAnswer(packet []byte) (ping Ping, isAnswer bool) {
	if len(packet) < ipv4.HeaderLen || packet[0]>>4 != ipv4.Version || packet[9] != icmpNumber {
		return Ping{}, false
	}
	headerLength := int(packet[0]&0xf) * 4
	if headerLength < ipv4.HeaderLen || len(packet) < headerLength {
		return Ping{}, false
	}
	message, err := icmp.ParseMessage(icmpNumber, packet[headerLength:])
	if err != nil || message.Type != ipv4.ICMPTypeEchoReply {
		return Ping{}, false
	}
	echo, isEcho := message.Body.(*icmp.Echo)
	if !isEcho {
		return Ping{}, false
	}
	return Ping{
		Address: netip.AddrFrom4([4]byte(packet[12:16])), Flow: uint16(echo.ID), Sequence: uint16(echo.Seq),
	}, true
}

// checksum is the one of an IPv4 header, whose own field for it is still zero.
func checksum(header []byte) uint16 {
	total := uint32(0)
	for position := 0; position < len(header); position += 2 {
		total += uint32(binary.BigEndian.Uint16(header[position:]))
	}
	for total > 0xffff {
		total = total>>16 + total&0xffff
	}
	return ^uint16(total)
}
