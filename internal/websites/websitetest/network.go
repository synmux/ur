// Package websitetest is a stand-in for websites and servers for UDP, as somebody
// reaches them who goes through URnetwork, for tests only.
package websitetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	encryptedPort = "443"
	plainPort     = "80"
)

// Network is a running stand-in. Its maps are by host and port.
type Network struct {
	test      testing.TB
	authority *x509.Certificate
	key       *ecdsa.PrivateKey

	mutex       sync.Mutex
	sites       map[string]string
	greetings   map[string]string
	answers     map[string]func([]byte) []byte
	refused     map[string]int // how many connections are made before
	silent      map[string]bool
	connections []Connection
}

// Connection is what Dial was asked for.
type Connection struct {
	// User is who asked.
	User string
	// Kind is the kind of network, such as "tcp".
	Kind string
	// Address is the host and port to connect to.
	Address string
}

// New returns a network without websites. The ones that it gets stop when the test
// ends.
func New(test testing.TB) *Network {
	test.Helper()
	network := &Network{
		test: test, sites: map[string]string{}, greetings: map[string]string{},
		answers: map[string]func([]byte) []byte{}, refused: map[string]int{}, silent: map[string]bool{},
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		test.Fatal(err)
	}
	network.key = key
	network.authority = &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Stand-in authority"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	return network
}

// RootCAs is what a client must trust to use the websites.
func (network *Network) RootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(network.parse(network.sign(network.authority)))
	return pool
}

// AddSite puts a website at https://host/ and http://host/.
func (network *Network) AddSite(host string, handler http.HandlerFunc) {
	network.AddSiteWithCertificateFor(host, host, handler)
	network.addSite(net.JoinHostPort(host, plainPort), handler, nil)
}

// AddSiteWithCertificateFor puts a website at https://host/ that shows the
// certificate of another one.
func (network *Network) AddSiteWithCertificateFor(host, certificateHost string, handler http.HandlerFunc) {
	network.addEncryptedSite(host, network.certificateFor(certificateHost, network.authority.NotAfter), handler)
}

// AddSiteWithExpiredCertificate puts a website at https://host/ whose certificate
// ended a minute ago.
func (network *Network) AddSiteWithExpiredCertificate(host string, handler http.HandlerFunc) {
	network.addEncryptedSite(host, network.certificateFor(host, time.Now().Add(-time.Minute)), handler)
}

// AddUnencryptedSite puts a website at an address where people expect an
// encrypted one.
func (network *Network) AddUnencryptedSite(host string, handler http.HandlerFunc) {
	network.addSite(net.JoinHostPort(host, encryptedPort), handler, nil)
}

// AddServer puts a server that isn't a website at a host and port. It says its
// greeting first.
func (network *Network) AddServer(address, greeting string, serve func(net.Conn)) {
	server := network.listen(serve)
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.sites[address] = server.Addr().String()
	network.greetings[address] = greeting
}

// Connections returns what Dial was asked for, in order.
func (network *Network) Connections() []Connection {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	return slices.Clone(network.connections)
}

func (network *Network) addEncryptedSite(host string, certificate *tls.Certificate, handler http.HandlerFunc) {
	network.addSite(net.JoinHostPort(host, encryptedPort), handler, &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*certificate},
	})
}

func (network *Network) addSite(address string, handler http.Handler, config *tls.Config) {
	site := network.start(handler, config)
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.sites[address] = site.Listener.Addr().String()
}

func (network *Network) start(handler http.Handler, config *tls.Config) *httptest.Server {
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0) // failed handshakes are part of some tests
	if config == nil {
		server.Start()
	} else {
		server.TLS = config
		server.EnableHTTP2 = true
		server.StartTLS()
	}
	network.test.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server
}

// listen serves connections until the test ends.
func (network *Network) listen(serve func(net.Conn)) net.Listener {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		network.test.Fatal(err)
	}
	var serving sync.WaitGroup
	var mutex sync.Mutex
	var connections []net.Conn
	hasEnded := false
	serving.Go(func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			mutex.Lock()
			connections = append(connections, connection)
			if hasEnded { // just after this one was accepted
				_ = connection.Close()
			}
			mutex.Unlock()
			serving.Go(func() {
				defer func() { _ = connection.Close() }()
				serve(connection)
			})
		}
	})
	network.test.Cleanup(func() {
		_ = listener.Close()
		mutex.Lock()
		hasEnded = true
		for _, connection := range connections {
			_ = connection.Close()
		}
		mutex.Unlock()
		serving.Wait()
	})
	return listener
}

// certificateFor makes a certificate for a host name.
func (network *Network) certificateFor(host string, end time.Time) *tls.Certificate {
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "Stand-in"},
		DNSNames:     []string{host},
		NotBefore:    network.authority.NotBefore,
		NotAfter:     end,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	return &tls.Certificate{Certificate: [][]byte{network.sign(certificate)}, PrivateKey: network.key}
}

func (network *Network) sign(certificate *x509.Certificate) []byte {
	signed, err := x509.CreateCertificate(rand.Reader, certificate, network.authority, &network.key.PublicKey, network.key)
	if err != nil {
		panic(err)
	}
	return signed
}

func (network *Network) parse(signed []byte) *x509.Certificate {
	certificate, err := x509.ParseCertificate(signed)
	if err != nil {
		panic(err)
	}
	return certificate
}
