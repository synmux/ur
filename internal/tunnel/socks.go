package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"syscall"

	"github.com/synmux/ur/internal/socks5"
)

const (
	defaultSOCKSPort = "1080"
	// MaximumDatagram is how much URnetwork carries in one UDP datagram, without
	// the address that SOCKS puts before it. It drops larger ones.
	MaximumDatagram = 4 << 10
)

// emptyDatagram has no address in it, so the proxy drops it.
var emptyDatagram = make([]byte, 4)

// SOCKS opens connections to websites through a SOCKS 5 proxy, and carries UDP.
// Its zero value is not usable; call NewSOCKS.
//
// The connection to the proxy isn't encrypted, because URnetwork's isn't. Others
// on the same network can read which websites it is for, and the proxy's token.
type SOCKS struct {
	upstream
	token    string
	password string
}

// NewSOCKS reads the socks5h:// URL of a proxy. The URL is a secret, so errors
// leave it out.
func NewSOCKS(proxyURL string, options ...Option) (*SOCKS, error) {
	parsedURL, err := url.Parse(proxyURL)
	if err != nil || parsedURL.Hostname() == "" || parsedURL.User.Username() == "" {
		return nil, errUnreadableProxy
	}
	if parsedURL.Scheme != "socks5h" && parsedURL.Scheme != "socks5" {
		return nil, errors.New("URnetwork sent a proxy address that isn't for SOCKS")
	}
	password, _ := parsedURL.User.Password()
	created := &SOCKS{token: parsedURL.User.Username(), password: password}
	created.upstream, err = newUpstream(parsedURL, defaultSOCKSPort, []string{created.token}, options)
	if err != nil {
		return nil, err
	}
	return created, nil
}

// DialContext opens a connection to a website, given as a host and port.
func (proxy *SOCKS) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := CheckAddress(address)
	if err != nil {
		return nil, err
	}
	target := socks5.Address{Host: host, Port: port}
	connection, _, err := proxy.command(ctx, network, func(net.Conn) (socks5.Command, socks5.Address, error) {
		return socks5.Connect, target, nil
	}, func(reply socks5.Reply) error { return explainReply(target, reply) })
	return connection, err
}

// command signs in to the proxy and asks for something. It returns the
// connection that this leaves, and the address that came with the answer.
func (proxy *SOCKS) command(
	ctx context.Context, network string,
	prepare func(net.Conn) (socks5.Command, socks5.Address, error), explain func(socks5.Reply) error,
) (net.Conn, socks5.Address, error) {
	limited, cancel := context.WithTimeout(ctx, proxy.timeout)
	defer cancel()
	connection, err := proxy.dial(limited, network, proxy.address)
	if err != nil {
		return nil, socks5.Address{}, proxy.failure(ctx, limited, "couldn't connect to the proxy", err)
	}
	stop := context.AfterFunc(limited, func() { _ = connection.Close() })
	reply, relay, err := proxy.exchange(connection, prepare)
	if stop() && err == nil && reply == socks5.Succeeded {
		return connection, relay, nil
	}
	_ = connection.Close()
	var described *Error
	switch {
	case errors.As(err, &described):
		return nil, socks5.Address{}, described
	case err != nil:
		return nil, socks5.Address{}, proxy.failure(ctx, limited, "the proxy didn't answer properly", err)
	case reply == socks5.Succeeded:
		return nil, socks5.Address{}, proxy.failure(ctx, limited, "the proxy didn't answer properly", context.Cause(limited))
	}
	return nil, socks5.Address{}, explain(reply)
}

// exchange reads nothing after the proxy's answer, because some servers, such
// as the ones for mail, speak first.
func (proxy *SOCKS) exchange(
	connection net.Conn, prepare func(net.Conn) (socks5.Command, socks5.Address, error),
) (socks5.Reply, socks5.Address, error) {
	if err := socks5.WriteMethods(connection, socks5.Password); err != nil {
		return 0, socks5.Address{}, err
	}
	method, err := socks5.ReadMethod(connection)
	if err != nil {
		return 0, socks5.Address{}, err
	}
	if method != socks5.Password {
		return 0, socks5.Address{}, errors.New("it asked for an unknown way to sign in")
	}
	if err := socks5.WriteSignIn(connection, proxy.token, proxy.password); err != nil {
		return 0, socks5.Address{}, err
	}
	signedIn, err := socks5.ReadSignInResult(connection)
	if err != nil {
		return 0, socks5.Address{}, err
	}
	if !signedIn {
		return 0, socks5.Address{}, &Error{
			Failure: ProxyGone,
			message: "URnetwork refused the proxy. It was removed, or your plan doesn't include SOCKS any more",
		}
	}
	command, address, err := prepare(connection)
	if err != nil {
		return 0, socks5.Address{}, err
	}
	if err := socks5.WriteCommand(connection, command, address); err != nil {
		return 0, socks5.Address{}, err
	}
	reply, relay, err := socks5.ReadReply(connection)
	if command == socks5.Connect && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		// URnetwork hangs up after 30 seconds without a website.
		err = outOfTime(address.Host, address.Port)
	}
	return reply, relay, err
}

// explainReply says why the proxy didn't connect to a website. SOCKS has less to
// say about that than HTTP.
func explainReply(target socks5.Address, reply socks5.Reply) error {
	switch reply {
	case socks5.ConnectionRefused:
		return refused(target.String())
	case socks5.NetworkUnreachable:
		return noExit()
	case socks5.HostUnreachable:
		return &Error{Failure: Unreachable, message: fmt.Sprintf(
			"URnetwork couldn't reach %s. Check the address, or try again in a minute", target,
		)}
	}
	return &Error{message: fmt.Sprintf("URnetwork couldn't connect to %s (SOCKS answer %d)", target, reply)}
}

// Associate opens a relay for UDP. Each Write on it sends one datagram, and each
// Read receives one, with the website's address in front as in
// socks5.AppendDatagram. It works until it is closed or the proxy ends it.
func (proxy *SOCKS) Associate(ctx context.Context) (net.Conn, error) {
	var packets *net.UDPConn
	control, relay, err := proxy.command(ctx, "tcp", func(connection net.Conn) (socks5.Command, socks5.Address, error) {
		// The proxy takes datagrams only from the address that asked.
		local, isTCP := connection.LocalAddr().(*net.TCPAddr)
		if !isTCP {
			return 0, socks5.Address{}, errors.New("the connection has no address of its own")
		}
		var err error
		packets, err = net.ListenUDP("udp", &net.UDPAddr{IP: local.IP, Zone: local.Zone})
		if err != nil {
			return 0, socks5.Address{}, &Error{message: "couldn't open a port for UDP: " + err.Error(), cause: err}
		}
		// Of several relays that wait for their first datagram, the proxy
		// gives it to the one that asked for its port.
		return socks5.Associate, socks5.Address{Port: portOf(packets.LocalAddr())}, nil
	}, func(reply socks5.Reply) error {
		if reply == socks5.CommandNotSupported {
			return &Error{message: "URnetwork's proxy doesn't carry UDP"}
		}
		return &Error{message: fmt.Sprintf("URnetwork's proxy couldn't carry UDP (SOCKS answer %d)", reply)}
	})
	if err != nil {
		if packets != nil {
			_ = packets.Close()
		}
		return nil, err
	}
	created := &association{UDPConn: packets, control: control, relay: relayAddress(relay, control.RemoteAddr())}
	// Another relay could ask for a first datagram soon, so this one claims its
	// address now. This also shows whether datagrams can go there at all.
	if _, err := packets.WriteToUDPAddrPort(emptyDatagram, created.relay); err != nil || relay.Port == 0 {
		_ = created.Close()
		return nil, &Error{message: "couldn't send a UDP datagram to the proxy", cause: err}
	}
	go func() {
		// The relay lasts as long as this connection, which stays silent.
		_, _ = io.Copy(io.Discard, control)
		_ = created.Close()
	}()
	return created, nil
}

func portOf(address net.Addr) uint16 {
	if udpAddress, isUDP := address.(*net.UDPAddr); isUDP {
		return udpAddress.AddrPort().Port()
	}
	return 0
}

// relayAddress returns where the proxy listens for datagrams. An address that
// only the proxy's own network knows means the one that ur connected to.
func relayAddress(answered socks5.Address, connected net.Addr) netip.AddrPort {
	address, err := netip.ParseAddr(answered.Host)
	if err != nil || isLocal(address) {
		if proxyAddress, isTCP := connected.(*net.TCPAddr); isTCP {
			address = proxyAddress.AddrPort().Addr()
		}
	}
	return netip.AddrPortFrom(address.Unmap(), answered.Port)
}

// association is a relay for UDP and the connection that keeps it open.
type association struct {
	*net.UDPConn
	control net.Conn
	relay   netip.AddrPort
}

// Read receives a datagram and drops the ones that don't come from the proxy.
func (relay *association) Read(buffer []byte) (int, error) {
	for {
		length, source, err := relay.ReadFromUDPAddrPort(buffer)
		if IsUnwantedDatagram(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if netip.AddrPortFrom(source.Addr().Unmap(), source.Port()) == relay.relay {
			return length, nil
		}
	}
}

// Write sends a datagram. It refuses the same addresses as DialContext.
func (relay *association) Write(datagram []byte) (int, error) {
	address, contents, err := socks5.ParseDatagram(datagram)
	if err != nil {
		return 0, fmt.Errorf("couldn't read a UDP datagram: %w", err)
	}
	if _, _, err := CheckAddress(address.String()); err != nil {
		return 0, err
	}
	if len(contents) > MaximumDatagram {
		return 0, fmt.Errorf("a UDP datagram for %s is larger than URnetwork carries", address)
	}
	length, err := relay.WriteToUDPAddrPort(datagram, relay.relay)
	if err != nil && !errors.Is(err, net.ErrClosed) {
		err = &Error{message: "couldn't send a UDP datagram to the proxy", cause: err}
	}
	return length, err
}

// IsUnwantedDatagram reports whether an error of a UDP socket is only about an
// earlier datagram that nobody received. Windows gives it, with this number, to
// the next one who reads.
func IsUnwantedDatagram(err error) bool {
	const connectionReset = syscall.Errno(10054)
	return errors.Is(err, connectionReset)
}

func (relay *association) RemoteAddr() net.Addr { return net.UDPAddrFromAddrPort(relay.relay) }

func (relay *association) Close() error {
	return errors.Join(relay.control.Close(), relay.UDPConn.Close())
}
