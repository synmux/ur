package socks5_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/synmux/ur/internal/socks5"
)

func TestMessagesOnTheWire(test *testing.T) {
	cases := map[string]struct {
		address socks5.Address
		want    string
	}{
		"IPv4 address":            {socks5.Address{Host: "93.184.215.14", Port: 443}, "\x05\x01\x00\x01\x5d\xb8\xd7\x0e\x01\xbb"},
		"IPv4 address in an IPv6": {socks5.Address{Host: "::ffff:93.184.215.14", Port: 443}, "\x05\x01\x00\x01\x5d\xb8\xd7\x0e\x01\xbb"},
		"IPv6 address":            {socks5.Address{Host: "2606:2800::1", Port: 80}, "\x05\x01\x00\x04\x26\x06\x28\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x50"},
		"name":                    {socks5.Address{Host: "a.example", Port: 8080}, "\x05\x01\x00\x03\x09a.example\x1f\x90"},
		"nothing":                 {socks5.Address{}, "\x05\x01\x00\x01\x00\x00\x00\x00\x00\x00"},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			var written bytes.Buffer
			if err := socks5.WriteCommand(&written, socks5.Connect, testCase.address); err != nil || written.String() != testCase.want {
				test.Errorf("wrote %q, %v, want %q", written.String(), err, testCase.want)
			}
		})
	}
	longName := socks5.Address{Host: strings.Repeat("a", 256)}
	if err := socks5.WriteCommand(&bytes.Buffer{}, socks5.Connect, longName); err == nil {
		test.Error("a name of 256 bytes was sent, although its length doesn't fit")
	}
}

func TestReadingLeavesTheRest(test *testing.T) {
	stream := bytes.NewBuffer(nil)
	address := socks5.Address{Host: "site.example", Port: 443}
	for _, err := range []error{
		socks5.WriteMethods(stream, socks5.NoSignIn, socks5.Password),
		socks5.WriteMethod(stream, socks5.Password),
		socks5.WriteSignIn(stream, "user", "secret"),
		socks5.WriteSignInResult(stream, true),
		socks5.WriteSignInResult(stream, false),
		socks5.WriteCommand(stream, socks5.Associate, address),
		socks5.WriteReply(stream, socks5.HostUnreachable, socks5.Address{Host: "2606:2800::1", Port: 1}),
	} {
		if err != nil {
			test.Fatal(err)
		}
	}
	stream.WriteString("rest")
	if methods, err := socks5.ReadMethods(stream); err != nil || !slices.Equal(methods, []socks5.Method{socks5.NoSignIn, socks5.Password}) {
		test.Errorf("methods = %v, %v", methods, err)
	}
	if method, err := socks5.ReadMethod(stream); err != nil || method != socks5.Password {
		test.Errorf("method = %v, %v", method, err)
	}
	if user, password, err := socks5.ReadSignIn(stream); err != nil || user != "user" || password != "secret" {
		test.Errorf("sign-in = %q, %q, %v", user, password, err)
	}
	if worked, err := socks5.ReadSignInResult(stream); err != nil || !worked {
		test.Errorf("the first sign-in worked = %v, %v", worked, err)
	}
	if worked, err := socks5.ReadSignInResult(stream); err != nil || worked {
		test.Errorf("the second sign-in worked = %v, %v", worked, err)
	}
	if command, received, err := socks5.ReadCommand(stream); err != nil || command != socks5.Associate || received != address {
		test.Errorf("command = %v, %v, %v", command, received, err)
	}
	reply, received, err := socks5.ReadReply(stream)
	if err != nil || reply != socks5.HostUnreachable || received.String() != "[2606:2800::1]:1" {
		test.Errorf("reply = %v, %v, %v", reply, received, err)
	}
	if stream.String() != "rest" {
		test.Errorf("%q is left, want what came after the messages", stream.String())
	}
}

func TestOtherProtocols(test *testing.T) {
	if _, err := socks5.ReadMethods(strings.NewReader("\x04\x01\x00\x50")); err == nil {
		test.Error("SOCKS 4 was taken for SOCKS 5")
	}
	if _, _, err := socks5.ReadCommand(strings.NewReader("\x05\x01\x00\x09site")); !errors.Is(err, socks5.ErrAddressKind) {
		test.Errorf("error = %v, want ErrAddressKind", err)
	}
}

func TestDatagrams(test *testing.T) {
	for _, address := range []socks5.Address{{Host: "9.9.9.9", Port: 53}, {Host: "2620:fe::fe", Port: 53}, {Host: "dns.example", Port: 53}} {
		datagram, err := socks5.AppendDatagram(nil, address, []byte("question"))
		if err != nil {
			test.Fatal(err)
		}
		parsed, contents, err := socks5.ParseDatagram(datagram)
		if err != nil || parsed != address || string(contents) != "question" {
			test.Errorf("datagram for %v = %v, %q, %v", address, parsed, contents, err)
		}
		for length := range len(datagram) - len("question") {
			if _, _, err := socks5.ParseDatagram(datagram[:length]); err == nil {
				test.Errorf("%d bytes of the header for %v were taken for all of it", length, address)
			}
		}
		datagram[2] = 1
		if _, _, err := socks5.ParseDatagram(datagram); err == nil {
			test.Error("one part of a datagram was taken for a whole one")
		}
	}
}
