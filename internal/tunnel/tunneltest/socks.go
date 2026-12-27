package tunneltest

import (
	"io"
	"net"

	"github.com/synmux/ur/internal/socks5"
)

// serveSOCKS is a SOCKS proxy that wants a user name, like URnetwork's.
func (network *Network) serveSOCKS(client net.Conn) {
	network.mutex.Lock()
	isSilent, refusesSignIns, refusesUDP := network.isSilent, network.refusesSignIns, network.refusesUDP
	network.mutex.Unlock()
	if isSilent {
		_, _ = io.Copy(io.Discard, client)
		return
	}
	if _, err := socks5.ReadMethods(client); err != nil {
		return
	}
	_ = socks5.WriteMethod(client, socks5.Password)
	user, _, err := socks5.ReadSignIn(client)
	if err != nil {
		return
	}
	_ = socks5.WriteSignInResult(client, !refusesSignIns)
	if refusesSignIns {
		return
	}
	command, address, err := socks5.ReadCommand(client)
	if err != nil {
		return
	}
	network.mutex.Lock()
	network.tunnels = append(network.tunnels, Tunnel{User: user, Address: address.String()})
	refused, isRefused := network.refusals[address.String()]
	siteAddress, isKnown := network.sites[address.String()]
	greeting := network.greetings[address.String()]
	network.mutex.Unlock()
	switch {
	case command == socks5.Associate && refusesUDP:
		_ = socks5.WriteReply(client, socks5.CommandNotSupported, socks5.Address{})
	case command == socks5.Associate:
		network.serveUDP(client)
	case isRefused && refused.hangsUp:
	case isRefused:
		_ = socks5.WriteReply(client, refused.reply, socks5.Address{})
	case !isKnown:
		_ = socks5.WriteReply(client, socks5.HostUnreachable, socks5.Address{})
	default:
		site, err := net.Dial("tcp", siteAddress)
		if err != nil {
			_ = socks5.WriteReply(client, socks5.ConnectionRefused, socks5.Address{})
			return
		}
		_ = socks5.WriteReply(client, socks5.Succeeded, socks5.Address{Host: "10.0.0.2", Port: 40000})
		_, _ = io.WriteString(client, greeting)
		relay(client, client, site)
	}
}

// serveUDP answers datagrams for as long as the client's connection is open.
func (network *Network) serveUDP(client net.Conn) {
	packets, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer func() { _ = packets.Close() }()
	go func() {
		buffer := make([]byte, 64<<10)
		for {
			length, source, err := packets.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			address, contents, err := socks5.ParseDatagram(buffer[:length])
			if err != nil {
				continue
			}
			network.mutex.Lock()
			network.tunnels = append(network.tunnels, Tunnel{Address: "udp " + address.String()})
			answer := network.answers[address.String()]
			network.mutex.Unlock()
			if answer == nil {
				continue
			}
			if datagram, err := socks5.AppendDatagram(nil, address, answer(contents)); err == nil {
				_, _ = packets.WriteToUDPAddrPort(datagram, source)
			}
		}
	}()
	relay := socks5.Address{
		Host: "10.0.0.2", Port: packets.LocalAddr().(*net.UDPAddr).AddrPort().Port(), // the address inside its own network
	}
	network.mutex.Lock()
	if network.relayAddress != nil {
		relay = *network.relayAddress
	}
	network.mutex.Unlock()
	_ = socks5.WriteReply(client, socks5.Succeeded, relay)
	_, _ = io.Copy(io.Discard, client)
}
