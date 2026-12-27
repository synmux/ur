// Package tunneltest is a stand-in for a hosted proxy and the websites behind
// it, for tests only.
package tunneltest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synmux/ur/internal/socks5"
)

const (
	// SOCKSPort is the port of a proxy's address that Dial takes for SOCKS.
	// Every other one is for HTTPS.
	SOCKSPort = "1080"

	encryptedPort = "443"
	plainPort     = "80"
)

// Network is a running stand-in. Whatever address a client asks Dial for, it
// reaches the proxy.
type Network struct {
	test      testing.TB
	authority *x509.Certificate
	key       *ecdsa.PrivateKey
	proxy     *httptest.Server
	socks     net.Listener

	mutex          sync.Mutex
	sites          map[string]string
	greetings      map[string]string
	answers        map[string]func([]byte) []byte
	refusals       map[string]refusal
	tunnels        []Tunnel
	dialError      error
	isSilent       bool
	refusesSignIns bool
	refusesUDP     bool
	relayAddress   *socks5.Address
}

// Tunnel is a request for a connection that the proxy received.
type Tunnel struct {
	// Proxy is the host name that the client used for the HTTPS proxy.
	Proxy string
	// User is the user name that the client gave the SOCKS proxy.
	User string
	// Authorization is the Proxy-Authorization header.
	Authorization string
	// UserAgent is the User-Agent header, which should be empty.
	UserAgent string
	// Address is the host and port to connect to.
	Address string
}

type refusal struct {
	statusCode int
	message    string
	isEndless  bool
	hangsUp    bool
	reply      socks5.Reply
}

// New starts a proxy without websites. It stops when the test ends.
func New(test testing.TB) *Network {
	test.Helper()
	network := &Network{
		test: test, sites: map[string]string{}, greetings: map[string]string{},
		answers: map[string]func([]byte) []byte{}, refusals: map[string]refusal{},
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
	network.proxy = network.start(http.HandlerFunc(network.serveProxy), &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return network.certificateFor(hello.ServerName), nil
		},
	})
	network.socks = network.listen(network.serveSOCKS)
	return network
}

// RootCAs is what a client must trust to use the proxy and its websites.
func (network *Network) RootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(network.parse(network.sign(network.authority)))
	return pool
}

// Dial connects to the proxy, whatever the host.
func (network *Network) Dial(ctx context.Context, kind, address string) (net.Conn, error) {
	network.mutex.Lock()
	err := network.dialError
	network.mutex.Unlock()
	if err != nil {
		return nil, err
	}
	proxy := network.proxy.Listener
	if _, port, _ := net.SplitHostPort(address); port == SOCKSPort {
		proxy = network.socks
	}
	return (&net.Dialer{}).DialContext(ctx, kind, proxy.Addr().String())
}

// FailDial makes every connection to the proxy fail.
func (network *Network) FailDial(err error) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.dialError = err
}

// IgnoreClients makes the proxy accept connections and never answer.
func (network *Network) IgnoreClients() {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.isSilent = true
}

// AddSite puts a website at https://host/ and http://host/.
func (network *Network) AddSite(host string, handler http.HandlerFunc) {
	network.AddSiteWithCertificateFor(host, host, handler)
	network.addSite(net.JoinHostPort(host, plainPort), handler, nil)
}

// AddSiteWithCertificateFor puts a website at https://host/ that shows the
// certificate of another one.
func (network *Network) AddSiteWithCertificateFor(host, certificateHost string, handler http.HandlerFunc) {
	network.addSite(net.JoinHostPort(host, encryptedPort), handler, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{*network.certificateFor(certificateHost)},
	})
}

// AddUnencryptedSite puts a website at an address where people expect an
// encrypted one.
func (network *Network) AddUnencryptedSite(host string, handler http.HandlerFunc) {
	network.addSite(net.JoinHostPort(host, encryptedPort), handler, nil)
}

// AddServer puts a server that isn't a website at a host and port. Its greeting
// reaches the client together with the HTTPS proxy's answer.
func (network *Network) AddServer(address, greeting string, serve func(net.Conn)) {
	server := network.listen(serve)
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.sites[address] = server.Addr().String()
	network.greetings[address] = greeting
}

// AddUDPServer puts a server for UDP at a host and port, with what it sends back
// for each datagram.
func (network *Network) AddUDPServer(address string, answer func([]byte) []byte) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.answers[address] = answer
}

// RefuseOverSOCKS makes the SOCKS proxy refuse connections to a host and port.
func (network *Network) RefuseOverSOCKS(address string, reply socks5.Reply) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusals[address] = refusal{reply: reply}
}

// HangUp makes the SOCKS proxy end connections to a host and port without a
// reply.
func (network *Network) HangUp(address string) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusals[address] = refusal{hangsUp: true}
}

// RefuseSignIns makes the SOCKS proxy refuse everyone.
func (network *Network) RefuseSignIns() {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusesSignIns = true
}

// RefuseUDP makes the SOCKS proxy carry only TCP.
func (network *Network) RefuseUDP() {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusesUDP = true
}

// SetRelayAddress makes the SOCKS proxy give a wrong address for UDP.
func (network *Network) SetRelayAddress(address socks5.Address) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.relayAddress = &address
}

// Refuse makes the proxy refuse connections to a host and port.
func (network *Network) Refuse(address string, statusCode int, message string) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusals[address] = refusal{statusCode: statusCode, message: message}
}

// RefuseEndlessly is Refuse with a message that is repeated and never ends.
func (network *Network) RefuseEndlessly(address string, statusCode int, message string) {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	network.refusals[address] = refusal{statusCode: statusCode, message: message, isEndless: true}
}

// Tunnels returns the requests for a connection, in order.
func (network *Network) Tunnels() []Tunnel {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	return append([]Tunnel(nil), network.tunnels...)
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

func (network *Network) serveProxy(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodConnect {
		http.Error(response, "the client sent a request to the proxy itself", http.StatusTeapot)
		return
	}
	network.mutex.Lock()
	network.tunnels = append(network.tunnels, Tunnel{
		Proxy:         request.TLS.ServerName,
		Authorization: request.Header.Get("Proxy-Authorization"),
		UserAgent:     request.Header.Get("User-Agent"),
		Address:       request.Host,
	})
	isSilent := network.isSilent
	refused, isRefused := network.refusals[request.Host]
	siteAddress, isKnown := network.sites[request.Host]
	greeting := network.greetings[request.Host]
	network.mutex.Unlock()
	if isSilent {
		<-request.Context().Done()
		return
	}
	if isRefused && refused.isEndless {
		response.WriteHeader(refused.statusCode)
		for request.Context().Err() == nil {
			if _, err := io.WriteString(response, refused.message); err != nil {
				return
			}
		}
		return
	}
	if isRefused {
		http.Error(response, refused.message, refused.statusCode)
		return
	}
	if !isKnown {
		host, _, _ := strings.Cut(request.Host, ":")
		http.Error(response, fmt.Sprintf("lookup %s: no such host", host), http.StatusBadGateway)
		return
	}
	site, err := net.Dial("tcp", siteAddress)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadGateway)
		return
	}
	client, buffered, err := http.NewResponseController(response).Hijack()
	if err != nil {
		panic(err)
	}
	// The real proxy answers in HTTP/1.0 too.
	_, _ = io.WriteString(client, "HTTP/1.0 200 Connection established\r\n\r\n"+greeting)
	relay(client, buffered, site)
}

// relay copies between a client and a site until both have nothing more to send.
func relay(client net.Conn, fromClient io.Reader, site net.Conn) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(site, fromClient)
		closeWrite(site)
	}()
	_, _ = io.Copy(client, site)
	closeWrite(client)
	<-done
	_ = client.Close()
	_ = site.Close()
}

func closeWrite(connection net.Conn) {
	if half, canClose := connection.(interface{ CloseWrite() error }); canClose {
		_ = half.CloseWrite()
	}
}

// certificateFor makes a certificate for a host name.
func (network *Network) certificateFor(host string) *tls.Certificate {
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "Stand-in"},
		DNSNames:     []string{host},
		NotBefore:    network.authority.NotBefore,
		NotAfter:     network.authority.NotAfter,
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
