package websitetest

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const (
	// NamedUDPServerIP is the address of every server for UDP that has a name.
	NamedUDPServerIP = "203.0.113.9"
	// largestDatagram is the most that UDP can hold.
	largestDatagram = 64 << 10
)

// errRefused is how URnetwork's SDK puts it.
var errRefused = errors.New("connection was refused")

// Dial opens a connection to a website or a server for UDP, as URnetwork's SDK
// does. The user names the one who asks. Failures look like those of the SDK too.
func (network *Network) Dial(ctx context.Context, user, kind, address string) (net.Conn, error) {
	network.mutex.Lock()
	network.connections = append(network.connections, Connection{User: user, Kind: kind, Address: address})
	isSilent := network.silent[address]
	made, isRefused := network.refused[address]
	if made > 0 {
		isRefused = false
		network.refused[address]--
	}
	siteAddress, isSite := network.sites[address]
	greeting := network.greetings[address]
	answer, isUDPServer := network.answers[address]
	network.mutex.Unlock()
	isUDP := strings.HasPrefix(kind, "udp")
	switch {
	case isSilent:
		<-ctx.Done()
		return nil, ctx.Err()
	case isRefused:
		return nil, &net.OpError{Op: "connect", Net: kind, Err: errRefused}
	case isUDP && isUDPServer:
		return network.dialUDPServer(address, answer)
	case isUDP || !isSite:
		host, _, _ := net.SplitHostPort(address)
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	site, err := (&net.Dialer{}).DialContext(ctx, "tcp", siteAddress)
	if err != nil {
		return nil, err
	}
	return &greetedConnection{Conn: site, reader: io.MultiReader(strings.NewReader(greeting), site)}, nil
}

// Ignore makes Dial wait forever for a host and port.
func (network *Network) Ignore(address string) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.silent[address] = true
}

// Refuse makes Dial find nothing at a host and port.
func (network *Network) Refuse(address string) { network.RefuseAfter(address, 0) }

// RefuseAfter makes Dial find nothing at a host and port after some connections.
func (network *Network) RefuseAfter(address string, connections int) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refused[address] = connections
}

// AddUDPServer puts a server for UDP at a host and port, with what it sends back
// for each datagram.
func (network *Network) AddUDPServer(address string, answer func([]byte) []byte) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.answers[address] = answer
}

// greetedConnection starts with what the website says first.
type greetedConnection struct {
	net.Conn
	reader io.Reader
}

func (greeted *greetedConnection) Read(buffer []byte) (int, error) {
	return greeted.reader.Read(buffer)
}

// NetConn returns the connection inside, as tls.Conn does.
func (greeted *greetedConnection) NetConn() net.Conn { return greeted.Conn }

// udpConnection seems to lead to the address that the client asked for.
type udpConnection struct {
	net.Conn
	remote net.Addr
}

func (connection *udpConnection) RemoteAddr() net.Addr { return connection.remote }

// serverAddress is where a server for UDP says that it is. One with a name is at an
// address that is reserved for examples.
func serverAddress(address string) net.Addr {
	if parsed, err := netip.ParseAddrPort(address); err == nil {
		return net.UDPAddrFromAddrPort(parsed)
	}
	_, typedPort, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(typedPort)
	return &net.UDPAddr{IP: net.ParseIP(NamedUDPServerIP), Port: port}
}

func (network *Network) dialUDPServer(address string, answer func([]byte) []byte) (net.Conn, error) {
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	network.test.Cleanup(func() { _ = server.Close() })
	go func() {
		buffer := make([]byte, largestDatagram)
		for {
			length, source, err := server.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			_, _ = server.WriteToUDPAddrPort(answer(buffer[:length]), source)
		}
	}()
	client, err := net.Dial("udp", server.LocalAddr().String())
	if err != nil {
		return nil, err
	}
	return &udpConnection{Conn: client, remote: serverAddress(address)}, nil
}
