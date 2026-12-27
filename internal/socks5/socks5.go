// Package socks5 reads and writes the messages of SOCKS 5, the protocol of
// RFC 1928, with the sign-in of RFC 1929. It opens no connections.
package socks5

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
)

const (
	// Version is the first byte of everything except the sign-in.
	Version = 5
	// signInVersion is the first byte of the sign-in and of its answer.
	signInVersion = 1
	signInWorked  = 0
	// longestText is as much as fits where one byte gives the length.
	longestText = 255
	// datagramPrefix is the reserved bytes and the fragment number.
	datagramPrefix = 3
	fragmentIndex  = 2
	portBytes      = 2
)

// Method is a way to sign in.
type Method byte

// The methods that ur knows.
const (
	NoSignIn     Method = 0
	Password     Method = 2
	NoneSuitable Method = 0xff
)

// Command is what a program asks a proxy for.
type Command byte

// The commands of RFC 1928.
const (
	Connect   Command = 1
	Bind      Command = 2
	Associate Command = 3 // a relay for UDP
)

// Reply is a proxy's answer to a command.
type Reply byte

// The replies of RFC 1928 that ur uses.
const (
	Succeeded           Reply = 0
	GeneralFailure      Reply = 1
	NotAllowed          Reply = 2
	NetworkUnreachable  Reply = 3
	HostUnreachable     Reply = 4
	ConnectionRefused   Reply = 5
	CommandNotSupported Reply = 7
	AddressNotSupported Reply = 8
)

// The kinds of address on the wire.
const (
	kindIPv4 = 1
	kindName = 3
	kindIPv6 = 4
)

var (
	errVersion  = errors.New("that isn't SOCKS 5")
	errFragment = errors.New("the datagram is one part of a larger one")

	// ErrAddressKind is an address that is neither an IP address nor a name.
	ErrAddressKind = errors.New("that kind of address isn't part of SOCKS 5")
)

// Address is a host and port. The host is a name or an IP address.
type Address struct {
	Host string
	Port uint16
}

func (address Address) String() string {
	return net.JoinHostPort(address.Host, strconv.Itoa(int(address.Port)))
}

// appendTo writes the address. An empty host becomes 0.0.0.0, which stands for
// no address.
func (address Address) appendTo(message []byte) ([]byte, error) {
	parsed, err := netip.ParseAddr(address.Host)
	switch {
	case address.Host == "":
		message = append(append(message, kindIPv4), netip.IPv4Unspecified().AsSlice()...)
	case err != nil:
		if len(address.Host) > longestText {
			return nil, fmt.Errorf("the name %.40q... is too long", address.Host)
		}
		message = append(append(message, kindName, byte(len(address.Host))), address.Host...)
	case parsed.Unmap().Is4():
		message = append(append(message, kindIPv4), parsed.Unmap().AsSlice()...)
	default:
		message = append(append(message, kindIPv6), parsed.AsSlice()...)
	}
	return binary.BigEndian.AppendUint16(message, address.Port), nil
}

func readAddress(reader io.Reader) (Address, error) {
	kind, err := readByte(reader)
	if err != nil {
		return Address{}, err
	}
	var length int
	switch kind {
	case kindIPv4:
		length = net.IPv4len
	case kindIPv6:
		length = net.IPv6len
	case kindName:
		nameLength, err := readByte(reader)
		if err != nil {
			return Address{}, err
		}
		length = int(nameLength)
	default:
		return Address{}, ErrAddressKind
	}
	contents := make([]byte, length+portBytes)
	if _, err := io.ReadFull(reader, contents); err != nil {
		return Address{}, err
	}
	address := Address{Host: string(contents[:length]), Port: binary.BigEndian.Uint16(contents[length:])}
	if parsed, isIP := netip.AddrFromSlice(contents[:length]); isIP && kind != kindName {
		address.Host = parsed.String()
	}
	return address, nil
}

// WriteMethods starts a connection to a proxy with the ways to sign in that the
// program can use.
func WriteMethods(writer io.Writer, methods ...Method) error {
	message := []byte{Version, byte(len(methods))}
	for _, method := range methods {
		message = append(message, byte(method))
	}
	_, err := writer.Write(message)
	return err
}

// ReadMethods reads what WriteMethods sends.
func ReadMethods(reader io.Reader) ([]Method, error) {
	if err := readVersion(reader, Version); err != nil {
		return nil, err
	}
	offered, err := readText(reader)
	if err != nil {
		return nil, err
	}
	methods := make([]Method, 0, len(offered))
	for _, method := range []byte(offered) {
		methods = append(methods, Method(method))
	}
	return methods, nil
}

// WriteMethod sends the way to sign in that the proxy chose.
func WriteMethod(writer io.Writer, method Method) error {
	_, err := writer.Write([]byte{Version, byte(method)})
	return err
}

// ReadMethod reads what WriteMethod sends.
func ReadMethod(reader io.Reader) (Method, error) {
	if err := readVersion(reader, Version); err != nil {
		return NoneSuitable, err
	}
	method, err := readByte(reader)
	return Method(method), err
}

// WriteSignIn sends a user name and password. Its errors don't repeat them.
func WriteSignIn(writer io.Writer, user, password string) error {
	if len(user) > longestText || len(password) > longestText {
		return errors.New("the user name or password is too long for SOCKS")
	}
	message := append([]byte{signInVersion, byte(len(user))}, user...)
	message = append(append(message, byte(len(password))), password...)
	_, err := writer.Write(message)
	return err
}

// ReadSignIn reads what WriteSignIn sends.
func ReadSignIn(reader io.Reader) (user, password string, err error) {
	if err := readVersion(reader, signInVersion); err != nil {
		return "", "", err
	}
	if user, err = readText(reader); err != nil {
		return "", "", err
	}
	password, err = readText(reader)
	return user, password, err
}

// WriteSignInResult tells a program whether it is signed in.
func WriteSignInResult(writer io.Writer, worked bool) error {
	result := byte(signInWorked)
	if !worked {
		result = 1
	}
	_, err := writer.Write([]byte{signInVersion, result})
	return err
}

// ReadSignInResult reads what WriteSignInResult sends.
func ReadSignInResult(reader io.Reader) (worked bool, err error) {
	if err := readVersion(reader, signInVersion); err != nil {
		return false, err
	}
	result, err := readByte(reader)
	return err == nil && result == signInWorked, err
}

// WriteCommand asks a proxy for something.
func WriteCommand(writer io.Writer, command Command, address Address) error {
	return writeMessage(writer, byte(command), address)
}

// ReadCommand reads what WriteCommand sends.
func ReadCommand(reader io.Reader) (Command, Address, error) {
	command, address, err := readMessage(reader)
	return Command(command), address, err
}

// WriteReply answers a command. The address is where the proxy listens for the
// program, or empty when that means nothing.
func WriteReply(writer io.Writer, reply Reply, address Address) error {
	return writeMessage(writer, byte(reply), address)
}

// ReadReply reads what WriteReply sends, and nothing after it.
func ReadReply(reader io.Reader) (Reply, Address, error) {
	reply, address, err := readMessage(reader)
	return Reply(reply), address, err
}

func writeMessage(writer io.Writer, code byte, address Address) error {
	message, err := address.appendTo([]byte{Version, code, 0})
	if err != nil {
		return err
	}
	_, err = writer.Write(message)
	return err
}

func readMessage(reader io.Reader) (code byte, address Address, err error) {
	if err := readVersion(reader, Version); err != nil {
		return 0, Address{}, err
	}
	var codeAndReserved [2]byte
	if _, err := io.ReadFull(reader, codeAndReserved[:]); err != nil {
		return 0, Address{}, err
	}
	address, err = readAddress(reader)
	return codeAndReserved[0], address, err
}

// AppendDatagram appends contents with the address in front of them, the way
// that a relay for UDP sends and expects them.
func AppendDatagram(datagram []byte, address Address, contents []byte) ([]byte, error) {
	datagram, err := address.appendTo(append(datagram, make([]byte, datagramPrefix)...))
	if err != nil {
		return nil, err
	}
	return append(datagram, contents...), nil
}

// ParseDatagram reads what AppendDatagram makes. The contents are part of the
// datagram, not a copy.
func ParseDatagram(datagram []byte) (address Address, contents []byte, err error) {
	if len(datagram) < datagramPrefix {
		return Address{}, nil, io.ErrUnexpectedEOF
	}
	if datagram[fragmentIndex] != 0 {
		return Address{}, nil, errFragment
	}
	reader := bytes.NewReader(datagram[datagramPrefix:])
	if address, err = readAddress(reader); err != nil {
		return Address{}, nil, err
	}
	return address, datagram[len(datagram)-reader.Len():], nil
}

func readVersion(reader io.Reader, want byte) error {
	version, err := readByte(reader)
	if err == nil && version != want {
		return errVersion
	}
	return err
}

// readText reads bytes that have their number in front of them.
func readText(reader io.Reader) (string, error) {
	length, err := readByte(reader)
	if err != nil {
		return "", err
	}
	contents := make([]byte, length)
	_, err = io.ReadFull(reader, contents)
	return string(contents), err
}

func readByte(reader io.Reader) (byte, error) {
	var single [1]byte
	_, err := io.ReadFull(reader, single[:])
	return single[0], err
}
