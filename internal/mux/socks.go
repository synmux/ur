package mux

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/synmux/ur/internal/socks5"
	"github.com/synmux/ur/internal/text"
	"github.com/synmux/ur/internal/websites"
)

const (
	socks4Version = 4
	// socks4Refusal is the answer that programs with SOCKS 4 understand.
	socks4Refusal = "\x00\x5b\x00\x00\x00\x00\x00\x00"
	// tlsHandshake is the first byte of an encrypted connection.
	tlsHandshake = 0x16
	// largestUDPPacket is the most that UDP can hold.
	largestUDPPacket = 64 << 10
)

var (
	errSOCKS4      = errors.New("a program used SOCKS 4. Set it to SOCKS 5")
	errHTTPToSOCKS = errors.New("a program used this SOCKS proxy as an HTTP proxy. Set it to SOCKS 5, or start `ur mux --http`")
	errTLSToProxy  = errors.New("a program tried to encrypt its connection to this proxy, which stays on this computer. Turn that off in the program")
	errNotSOCKS    = errors.New("a program sent something that isn't SOCKS 5")
	errNoSignIn    = errors.New("a program wants to sign in to this proxy in a way that ur doesn't know. It needs no sign-in")
	errBind        = errors.New("a program asked to receive connections from the Internet, which URnetwork doesn't offer")
	errOtherWish   = errors.New("a program asked for something that this proxy doesn't do")
	errRelayEnded  = errors.New("URnetwork stopped carrying UDP for a program")
	errOnlyTCP     = errors.New("this proxy only carries TCP")
	errNoLocalUDP  = errors.New("couldn't open a port for UDP on this computer")

	// mistakes are the errors of programs that are set up wrongly.
	mistakes = []error{errSOCKS4, errHTTPToSOCKS, errTLSToProxy, errNotSOCKS, errNoSignIn}

	longPast = time.Unix(1, 0)
)

// packetDialer is a way out that carries UDP. The connection works as
// exit.Exit.Associate describes.
type packetDialer interface {
	Associate(ctx context.Context) (net.Conn, error)
}

// NewSOCKS returns a SOCKS 5 proxy that needs no sign-in. It carries UDP when the
// places do.
func NewSOCKS(rotation *Rotation, monitor *Monitor) *Server {
	server := &Server{rotation: rotation, monitor: monitor}
	server.serve = func(ctx context.Context, listeners []net.Listener) error {
		return server.acceptAll(ctx, listeners, server.serveSOCKS)
	}
	return server
}

// socksClient is a program that speaks SOCKS.
type socksClient struct {
	clientConnection
	buffered *bufio.Reader
}

func (server *Server) serveSOCKS(ctx context.Context, connection net.Conn) {
	buffered := bufio.NewReader(connection)
	client := &socksClient{clientConnection: clientConnection{Conn: connection, reader: buffered}, buffered: buffered}
	_ = client.SetDeadline(time.Now().Add(handshakeTimeout))
	command, address, err := client.greet()
	if err != nil {
		if slices.Contains(mistakes, err) {
			server.monitor.fail("", err)
		}
		return
	}
	_ = client.SetDeadline(time.Time{})
	switch command {
	case socks5.Connect:
		server.connectSOCKS(ctx, client, address)
	case socks5.Associate:
		server.carryUDP(ctx, client, address)
	case socks5.Bind:
		server.monitor.fail("", errBind)
		client.reply(socks5.CommandNotSupported, socks5.Address{})
	default:
		server.monitor.fail("", errOtherWish)
		client.reply(socks5.CommandNotSupported, socks5.Address{})
	}
}

// greet deals with everything up to the program's command. It explains itself
// to programs that speak something else.
func (client *socksClient) greet() (socks5.Command, socks5.Address, error) {
	first, err := client.buffered.Peek(1)
	if err != nil {
		return 0, socks5.Address{}, err
	}
	switch {
	case first[0] == socks5.Version:
	case first[0] == socks4Version:
		_, _ = io.WriteString(client, socks4Refusal)
		return 0, socks5.Address{}, errSOCKS4
	case first[0] == tlsHandshake:
		return 0, socks5.Address{}, errTLSToProxy
	case first[0] >= 'A' && first[0] <= 'Z':
		const explanation = "This is a SOCKS 5 proxy, not an HTTP one. Set the proxy type to SOCKS 5, or start `ur mux --http`.\n"
		_, _ = fmt.Fprintf(client,
			"HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
			len(explanation), explanation)
		return 0, socks5.Address{}, errHTTPToSOCKS
	default:
		return 0, socks5.Address{}, errNotSOCKS
	}
	methods, err := socks5.ReadMethods(client)
	if err != nil {
		return 0, socks5.Address{}, err
	}
	switch {
	case slices.Contains(methods, socks5.NoSignIn):
		err = socks5.WriteMethod(client, socks5.NoSignIn)
	case slices.Contains(methods, socks5.Password):
		// Some programs insist on a user name and password. Any will do.
		if err = socks5.WriteMethod(client, socks5.Password); err == nil {
			_, _, err = socks5.ReadSignIn(client)
		}
		if err == nil {
			err = socks5.WriteSignInResult(client, true)
		}
	default:
		_ = socks5.WriteMethod(client, socks5.NoneSuitable)
		err = errNoSignIn
	}
	if err != nil {
		return 0, socks5.Address{}, err
	}
	command, address, err := socks5.ReadCommand(client)
	if errors.Is(err, socks5.ErrAddressKind) {
		client.reply(socks5.AddressNotSupported, socks5.Address{})
	}
	return command, address, err
}

func (client *socksClient) reply(reply socks5.Reply, address socks5.Address) {
	_ = socks5.WriteReply(client, reply, address) // a program that is gone is noticed elsewhere
}

// whileThere returns a context that ends when the program hangs up. Call the
// function before reading from the program again. A program that has already sent
// more isn't watched, because it can have finished sending and wait for an answer.
func (client *socksClient) whileThere(ctx context.Context) (context.Context, func()) {
	watching, cancel := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		if _, err := client.buffered.Peek(1); err != nil {
			cancel()
		}
	}()
	return watching, func() {
		_ = client.SetReadDeadline(longPast)
		<-watched
		_ = client.SetReadDeadline(time.Time{})
		cancel()
	}
}

func (server *Server) connectSOCKS(ctx context.Context, client *socksClient, address socks5.Address) {
	dialing, stopWatching := client.whileThere(ctx)
	website, err := server.dial(dialing, address.String())
	stopWatching()
	if err != nil {
		client.reply(replyFor(err), socks5.Address{})
		return
	}
	client.reply(socks5.Succeeded, socks5.Address{})
	relay(ctx, client, website)
}

// replyFor chooses what SOCKS has to say about a failure.
func replyFor(err error) socks5.Reply {
	var local *websites.LocalHostError
	var mail *websites.MailPortError
	if errors.As(err, &local) || errors.As(err, &mail) {
		return socks5.NotAllowed
	}
	if errors.Is(err, ErrNoPlaces) {
		return socks5.NetworkUnreachable
	}
	var failed *websites.Error
	if errors.As(err, &failed) {
		switch failed.Failure {
		case websites.Unreachable:
			return socks5.HostUnreachable
		case websites.Refused:
			return socks5.ConnectionRefused
		case websites.OtherFailure:
		}
	}
	return socks5.GeneralFailure
}

// announcedPort returns the port that a program says it will send UDP from, or 0
// if it doesn't say. Some programs give the address of a website instead.
func announcedPort(announced socks5.Address) uint16 {
	address, err := netip.ParseAddr(announced.Host)
	if err != nil || !address.IsUnspecified() && !address.Unmap().IsLoopback() {
		return 0
	}
	return announced.Port
}

// carryUDP relays datagrams for as long as the program keeps its connection
// open. All of them come out of one place.
func (server *Server) carryUDP(ctx context.Context, client *socksClient, announced socks5.Address) {
	local, isTCP := client.LocalAddr().(*net.TCPAddr)
	if !isTCP {
		client.reply(socks5.GeneralFailure, socks5.Address{})
		return
	}
	packets, err := net.ListenUDP("udp", &net.UDPAddr{IP: local.IP})
	if err != nil {
		server.monitor.fail("", errNoLocalUDP)
		client.reply(socks5.GeneralFailure, socks5.Address{})
		return
	}
	defer func() { _ = packets.Close() }()

	opening, stopWatching := client.whileThere(ctx)
	website, err := server.open(opening, "UDP", func(ctx context.Context, dialer websites.Dialer) (net.Conn, error) {
		carrier, carriesUDP := dialer.(packetDialer)
		if !carriesUDP {
			return nil, errOnlyTCP
		}
		return carrier.Associate(ctx)
	})
	stopWatching()
	if err != nil {
		reply := replyFor(err)
		if errors.Is(err, errOnlyTCP) {
			reply = socks5.CommandNotSupported
		}
		client.reply(reply, socks5.Address{})
		return
	}
	defer func() { _ = website.Close() }()
	port := packets.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	client.reply(socks5.Succeeded, socks5.Address{Host: local.IP.String(), Port: port})

	relayed := &datagramRelay{server: server, packets: packets, website: website, port: announcedPort(announced)}
	left, ended, sent := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(left)
		_, _ = io.Copy(io.Discard, client)
	}()
	go func() {
		defer close(ended)
		relayed.receive()
	}()
	go func() {
		defer close(sent)
		relayed.send()
	}()
	select {
	case <-left:
	case <-ended:
		if website.route.lifetime.Err() == nil {
			server.monitor.fail(website.route.name, errRelayEnded)
		}
	}
	_ = client.Close()
	_ = website.Close()
	_ = packets.Close()
	<-left
	<-ended
	<-sent
}

// isUnwantedDatagram reports whether an error of a UDP socket is only about an
// earlier datagram that nobody received. Windows gives it, with this number, to
// the next one who reads.
func isUnwantedDatagram(err error) bool {
	const connectionReset = syscall.Errno(10054)
	return errors.Is(err, connectionReset)
}

// datagramRelay carries the datagrams of one program.
type datagramRelay struct {
	server  *Server
	packets *net.UDPConn
	website *trackedConnection
	// port is where the program said that it sends from, or 0.
	port uint16
	// program is where the program sends from. It is nil before its first
	// proper datagram.
	program atomic.Pointer[netip.AddrPort]
}

// send passes on what the program sends.
func (relayed *datagramRelay) send() {
	buffer := make([]byte, largestUDPPacket)
	var latest socks5.Address
	for {
		length, source, err := relayed.packets.ReadFromUDPAddrPort(buffer)
		if isUnwantedDatagram(err) {
			continue
		}
		if err != nil {
			return
		}
		if relayed.port != 0 && source.Port() != relayed.port {
			continue
		}
		address, _, err := socks5.ParseDatagram(buffer[:length])
		if err != nil {
			continue // as RFC 1928 has it for parts of a datagram
		}
		// The first sender is the program, unless it sent rubbish, which can come from
		// anything on this computer. Nothing else has a say.
		if !relayed.program.CompareAndSwap(nil, &source) && *relayed.program.Load() != source {
			continue
		}
		if address != latest {
			latest = address
			target := text.Printable(address.String()) + " (UDP)"
			relayed.website.live.update(func(description *ConnectionStatus) { description.Target = target })
		}
		_, err = relayed.website.Write(buffer[:length])
		switch {
		case errors.Is(err, net.ErrClosed), errors.Is(err, errSuspended):
			return
		case err != nil:
			relayed.server.monitor.fail(relayed.website.route.name, err)
		}
	}
}

// receive passes on what comes back, until the relay ends.
func (relayed *datagramRelay) receive() {
	buffer := make([]byte, largestUDPPacket)
	for {
		length, err := relayed.website.Read(buffer)
		if err != nil {
			return
		}
		if program := relayed.program.Load(); program != nil {
			_, _ = relayed.packets.WriteToUDPAddrPort(buffer[:length], *program) // UDP makes no promises
		}
	}
}
