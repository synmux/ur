// Package fetchtest is a stand-in for a hosted proxy and the websites behind
// it, for tests only.
package fetchtest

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
)

const (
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

	mutex     sync.Mutex
	sites     map[string]string
	refusals  map[string]refusal
	tunnels   []Tunnel
	dialError error
	isSilent  bool
}

// Tunnel is a request for a connection that the proxy received.
type Tunnel struct {
	// Proxy is the host name that the client used for the proxy.
	Proxy string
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
}

// New starts a proxy without websites. It stops when the test ends.
func New(test testing.TB) *Network {
	test.Helper()
	network := &Network{test: test, sites: map[string]string{}, refusals: map[string]refusal{}}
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
	return network
}

// RootCAs is what a client must trust to use the proxy and its websites.
func (network *Network) RootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(network.parse(network.sign(network.authority)))
	return pool
}

// Dial connects to the proxy, whatever the address.
func (network *Network) Dial(ctx context.Context, kind, _ string) (net.Conn, error) {
	network.mutex.Lock()
	err := network.dialError
	network.mutex.Unlock()
	if err != nil {
		return nil, err
	}
	return (&net.Dialer{}).DialContext(ctx, kind, network.proxy.Listener.Addr().String())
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
	_, _ = io.WriteString(client, "HTTP/1.0 200 Connection established\r\n\r\n")
	go func() {
		_, _ = io.Copy(site, buffered)
		_ = site.Close()
	}()
	_, _ = io.Copy(client, site)
	_ = client.Close()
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
