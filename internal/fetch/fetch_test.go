package fetch_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/fetch/fetchtest"
)

const (
	token        = "SecretToken"
	hostProxy    = "https://secrettoken.connect.proxy.example:8443"
	accountProxy = "https://" + token + ":@connect.proxy.example:8443"
)

func newClient(test *testing.T, network *fetchtest.Network, proxyURL string, options ...fetch.Option) *fetch.Client {
	test.Helper()
	options = append([]fetch.Option{fetch.WithRootCAs(network.RootCAs()), fetch.WithDialContext(network.Dial)}, options...)
	client, err := fetch.New(proxyURL, options...)
	if err != nil {
		test.Fatal(err)
	}
	return client
}

// get fetches an address and reads the whole page.
func get(ctx context.Context, client *fetch.Client, address string) (contents string, statusCode int, err error) {
	parsedAddress, err := url.Parse(address)
	if err != nil {
		return "", 0, err
	}
	page, err := client.Get(ctx, parsedAddress)
	if err != nil {
		return "", 0, err
	}
	read, err := io.ReadAll(page.Body)
	return string(read), page.StatusCode, errors.Join(err, page.Body.Close())
}

func write(text string) http.HandlerFunc {
	return func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, text) }
}

func TestEverythingGoesThroughTheProxy(test *testing.T) {
	network := fetchtest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		_, _ = fmt.Fprintf(response, "%s encrypted=%v proxy header=%q accept=%q agent=%q",
			request.Proto, request.TLS != nil, request.Header.Get("Proxy-Authorization"),
			request.Header.Get("Accept"), request.Header.Get("User-Agent"))
	})
	for proxyURL, authorization := range map[string]string{hostProxy: "", accountProxy: "Basic U2VjcmV0VG9rZW46"} {
		client := newClient(test, network, proxyURL)
		for address, want := range map[string]string{
			"https://site.example/": `HTTP/2.0 encrypted=true proxy header="" accept="*/*" agent="fetch/1.0"`,
			"http://site.example/":  `HTTP/1.1 encrypted=false proxy header="" accept="*/*" agent="fetch/1.0"`,
		} {
			before := len(network.Tunnels())
			contents, statusCode, err := get(test.Context(), client, address)
			if err != nil || statusCode != http.StatusOK || contents != want {
				test.Errorf("%s gave %d, %q, %v, want %q", address, statusCode, contents, err, want)
			}
			tunnels := network.Tunnels()[before:]
			if len(tunnels) != 1 || tunnels[0].Authorization != authorization || tunnels[0].UserAgent != "" {
				test.Errorf("%s used the tunnels %+v, want one with the authorization %q", address, tunnels, authorization)
			}
		}
	}
}

func TestCompressedFilesStayAsTheyAre(test *testing.T) {
	var archive bytes.Buffer
	compressor := gzip.NewWriter(&archive)
	if _, err := compressor.Write([]byte("contents")); err != nil {
		test.Fatal(err)
	}
	if err := compressor.Close(); err != nil {
		test.Fatal(err)
	}
	network := fetchtest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if asked := request.Header.Get("Accept-Encoding"); asked != "" {
			test.Errorf("the website was asked for %s", asked)
		}
		response.Header().Set("Content-Encoding", "gzip") // as some do for a .gz file
		_, _ = response.Write(archive.Bytes())
	})
	contents, _, err := get(test.Context(), newClient(test, network, hostProxy), "https://site.example/backup.gz")
	if err != nil || contents != archive.String() {
		test.Errorf("the file is %q, %v, want %q", contents, err, archive.String())
	}
}

func TestRedirects(test *testing.T) {
	network := fetchtest.New(test)
	network.AddSite("final.example", write("arrived"))
	network.AddSite("start.example", func(response http.ResponseWriter, request *http.Request) {
		target := request.URL.Query().Get("to")
		var hops int
		if _, err := fmt.Sscanf(target, "%d", &hops); err == nil {
			target = "https://final.example/"
			if hops > 1 {
				target = fmt.Sprintf("/?to=%d", hops-1)
			}
		}
		http.Redirect(response, request, target, http.StatusFound)
	})
	client := newClient(test, network, hostProxy)
	for target, want := range map[string]string{
		"1":                      "",
		"10":                     "",
		"11":                     "the website redirected more than 10 times",
		"http://final.example/":  "",
		"http://192.168.1.1/":    "the website redirected to an address that ur can't fetch: \"192.168.1.1\" is on this computer or your own network",
		"http://localhost:8080/": "the website redirected to an address that ur can't fetch",
		"ftp://final.example/":   "the website redirected to an address that ur can't fetch: ur can't fetch ftp: addresses, only https:// and http:// ones",
	} {
		contents, _, err := get(test.Context(), client, "https://start.example/?to="+url.QueryEscape(target))
		if want == "" && (err != nil || contents != "arrived") {
			test.Errorf("redirect to %s gave %q, %v", target, contents, err)
		}
		if want != "" && (err == nil || !strings.HasPrefix(err.Error(), want)) {
			test.Errorf("redirect to %s = %v, want %q", target, err, want)
		}
	}
	for _, tunnel := range network.Tunnels() {
		if !strings.HasSuffix(tunnel.Address, ".example:443") && tunnel.Address != "final.example:80" {
			test.Errorf("the proxy was asked for %s", tunnel.Address)
		}
	}
}

func TestRedirectsWithAPageThatNeverEnds(test *testing.T) {
	network := fetchtest.New(test)
	network.AddSite("final.example", write("arrived"))
	network.AddSite("start.example", func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Location", "https://final.example/")
		response.WriteHeader(http.StatusFound)
		_, _ = io.WriteString(response, "part")
		_ = http.NewResponseController(response).Flush()
		<-request.Context().Done()
	})
	network.AddSite("nowhere.example", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusFound) // without a Location, so this page is the answer
		_, _ = io.WriteString(response, "lost")
	})
	ctx, cancel := context.WithTimeout(test.Context(), 10*time.Second)
	defer cancel()
	client := newClient(test, network, hostProxy)
	for address, want := range map[string]string{
		"https://start.example/": "arrived", "http://start.example/": "arrived",
		"https://nowhere.example/": "lost", "http://nowhere.example/": "lost",
	} {
		if contents, _, err := get(ctx, client, address); err != nil || contents != want {
			test.Errorf("%s gave %q, %v, want %q", address, contents, err, want)
		}
	}
}

func TestRedirectsUseTheSameConnection(test *testing.T) {
	network := fetchtest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/start" {
			http.Redirect(response, request, "/end", http.StatusFound)
			return
		}
		_, _ = io.WriteString(response, "arrived")
	})
	contents, _, err := get(test.Context(), newClient(test, network, hostProxy), "http://site.example/start")
	if tunnels := network.Tunnels(); err != nil || contents != "arrived" || len(tunnels) != 1 {
		test.Errorf("the page is %q, %v, over %d connections, want 1", contents, err, len(tunnels))
	}
}

func TestLocalAddressesNeverReachTheProxy(test *testing.T) {
	network := fetchtest.New(test)
	client := newClient(test, network, hostProxy)
	for _, address := range []string{
		"http://127.0.0.1/", "https://router/",
		"http://127.0.0.1\u00ad/", "http://printer.loc\u00adal/", // net/http drops the soft hyphens
	} {
		if _, _, err := get(test.Context(), client, address); err == nil {
			test.Errorf("%s was fetched", address)
		}
	}
	if tunnels := network.Tunnels(); len(tunnels) != 0 {
		test.Errorf("the proxy was asked for %+v", tunnels)
	}
}

func TestFailuresAreExplainedWithoutTheToken(test *testing.T) {
	// What each kind of proxy address could put in an error.
	leaks := map[string]string{
		hostProxy:    "lookup " + token + ".connect.proxy.example: SECRETTOKEN is busy",
		accountProxy: "user " + token + " with U2VjcmV0VG9rZW46: refused by connect.proxy.example",
	}
	cases := map[string]struct {
		prepare func(network *fetchtest.Network, leak string)
		address string
		want    string
	}{
		"no such website": {
			address: "https://missing.example/",
			want:    `there's no website at "missing.example". Check the address`,
		},
		"no such website without encryption": {
			address: "http://missing.example/",
			want:    `there's no website at "missing.example". Check the address`,
		},
		"refused with a reason": {
			prepare: func(network *fetchtest.Network, leak string) {
				network.Refuse("site.example:443", http.StatusForbidden, "Not\x1b[2J authorized:\n"+leak)
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't connect to site.example (HTTP 403): Not[2J authorized: ",
		},
		"refused without a reason": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.Refuse("site.example:443", http.StatusBadGateway, "")
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't connect to site.example (HTTP 502): Bad Gateway",
		},
		"out of time": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.Refuse("site.example:443", http.StatusGatewayTimeout, "context deadline exceeded\n")
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't reach site.example in time. Try again in a minute, or choose another place",
		},
		"out of time after a long story": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.Refuse("site.example:443", http.StatusGatewayTimeout, strings.Repeat("tried ", 100)+"context deadline exceeded")
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't reach site.example in time.",
		},
		"out of time without a reason": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.Refuse("site.example:443", http.StatusGatewayTimeout, "")
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't reach site.example in time.",
		},
		"out of time with a reason": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.Refuse("site.example:443", http.StatusGatewayTimeout, "connection refused")
			},
			address: "https://site.example/",
			want:    "URnetwork couldn't connect to site.example (HTTP 504): connection refused",
		},
		"no way to the proxy": {
			prepare: func(network *fetchtest.Network, leak string) { network.FailDial(errors.New(leak)) },
			address: "https://site.example/",
			want:    "couldn't connect to the proxy: ",
		},
		"wrong certificate": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSiteWithCertificateFor("site.example", "other.example", write("fake"))
			},
			address: "https://site.example/",
			want:    "the connection to site.example isn't safe, because its certificate can't be trusted: x509:",
		},
		"no encryption": {
			prepare: func(network *fetchtest.Network, _ string) { network.AddUnencryptedSite("site.example", write("open")) },
			address: "https://site.example/",
			want:    "the website at site.example doesn't encrypt its pages there.",
		},
		"no answer": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSite("site.example", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
			},
			address: "http://site.example/",
			want:    "the connection to site.example ended before there was an answer",
		},
		"cut short": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSite("site.example", func(response http.ResponseWriter, _ *http.Request) {
					response.Header().Set("Content-Length", "100")
					_, _ = io.WriteString(response, "part")
					_ = http.NewResponseController(response).Flush()
					panic(http.ErrAbortHandler)
				})
			},
			address: "http://site.example/",
			want:    "the connection to site.example ended before the page was complete",
		},
		"silence before the answer": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() })
			},
			address: "http://site.example/",
			want:    "the website at site.example took too long to answer",
		},
		"silence before an encrypted answer": { // which comes over HTTP/2
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() })
			},
			address: "https://site.example/",
			want:    "the website at site.example took too long to answer",
		},
		"silence in the middle": {
			prepare: func(network *fetchtest.Network, _ string) {
				network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
					_, _ = io.WriteString(response, "part")
					_ = http.NewResponseController(response).Flush()
					<-request.Context().Done()
				})
			},
			address: "https://site.example/",
			want:    "the website at site.example stopped sending before the page was complete",
		},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			for proxyURL, leak := range leaks {
				network := fetchtest.New(test)
				if testCase.prepare != nil {
					testCase.prepare(network, leak)
				}
				client := newClient(test, network, proxyURL, fetch.WithTimeouts(time.Minute, 100*time.Millisecond))
				_, _, err := get(test.Context(), client, testCase.address)
				if err == nil || !strings.HasPrefix(err.Error(), testCase.want) {
					test.Fatalf("error = %v, want %q", err, testCase.want)
				}
				if leaked := strings.ToLower(err.Error()); strings.Contains(leaked, "secrettoken") || strings.Contains(leaked, "u2vj") {
					test.Errorf("the error has the proxy's token in it: %v", err)
				}
			}
		})
	}
}

func TestUntrustedProxy(test *testing.T) {
	network := fetchtest.New(test)
	network.AddSite("site.example", write("page"))
	client, err := fetch.New(hostProxy, fetch.WithDialContext(network.Dial))
	if err != nil {
		test.Fatal(err)
	}
	_, _, err = get(test.Context(), client, "https://site.example/")
	if err == nil || !strings.HasPrefix(err.Error(), "couldn't connect to the proxy: ") || strings.Contains(err.Error(), "secrettoken") {
		test.Errorf("error = %v, want one about the proxy without its token", err)
	}
	if len(network.Tunnels()) != 0 {
		test.Error("the proxy was used although its certificate can't be trusted")
	}
}

func TestEndlessRefusal(test *testing.T) {
	network := fetchtest.New(test)
	network.RefuseEndlessly("site.example:443", http.StatusForbidden, "no ")
	client := newClient(test, network, hostProxy, fetch.WithTimeouts(5*time.Second, time.Minute))
	started := time.Now()
	_, _, err := get(test.Context(), client, "https://site.example/")
	if err == nil || !strings.HasPrefix(err.Error(), "URnetwork couldn't connect to site.example (HTTP 403): no no ") {
		test.Errorf("error = %v", err)
	}
	if waited := time.Since(started); waited > 3*time.Second {
		test.Errorf("the refusal took %s, so ur read all of it", waited)
	}
}

func TestTokenIsSecretInAMessageWithControlCharacters(test *testing.T) {
	network := fetchtest.New(test)
	network.Refuse("site.example:443", http.StatusForbidden, "Secret\x1bToken and Secret\u202eToken may not")
	_, _, err := get(test.Context(), newClient(test, network, hostProxy), "https://site.example/")
	if err == nil || !strings.HasSuffix(err.Error(), "(HTTP 403): the proxy and the proxy may not") {
		test.Errorf("error = %v, want one without the token", err)
	}
}

func TestProxyPasswordIsSecret(test *testing.T) {
	network := fetchtest.New(test)
	network.Refuse("site.example:443", http.StatusForbidden, "hunter2 may not")
	client := newClient(test, network, "https://hunter:hunter2@connect.proxy.example:8443")
	if _, _, err := get(test.Context(), client, "https://site.example/"); err == nil || !strings.HasSuffix(err.Error(), ": the proxy may not") {
		test.Errorf("error = %v, want one without the password", err)
	}
}

func TestStuckProxy(test *testing.T) {
	network := fetchtest.New(test)
	network.IgnoreClients()
	client := newClient(test, network, hostProxy, fetch.WithTimeouts(200*time.Millisecond, time.Minute))
	if _, _, err := get(test.Context(), client, "https://site.example/"); err == nil || err.Error() != "the proxy took too long to answer" {
		test.Errorf("error = %v", err)
	}
}

func TestCancelling(test *testing.T) {
	started := make(chan struct{}, 1)
	wait := func(request *http.Request) {
		started <- struct{}{}
		<-request.Context().Done()
	}
	network := fetchtest.New(test)
	network.AddSite("answers.example", func(response http.ResponseWriter, request *http.Request) {
		_ = http.NewResponseController(response).Flush()
		wait(request)
	})
	network.AddSite("waits.example", func(_ http.ResponseWriter, request *http.Request) { wait(request) })
	stuck := fetchtest.New(test)
	stuck.IgnoreClients()
	dialStuckProxy := func(ctx context.Context, kind, address string) (net.Conn, error) {
		started <- struct{}{}
		return stuck.Dial(ctx, kind, address)
	}
	for name, fetching := range map[string]struct {
		client  *fetch.Client
		address string
	}{
		"during the page":       {newClient(test, network, hostProxy), "https://answers.example/"},
		"before the answer":     {newClient(test, network, hostProxy), "https://waits.example/"},
		"while the proxy waits": {newClient(test, stuck, hostProxy, fetch.WithDialContext(dialStuckProxy)), "https://waits.example/"},
	} {
		ctx, cancel := context.WithCancel(test.Context())
		go func() {
			<-started
			cancel()
		}()
		if _, _, err := get(ctx, fetching.client, fetching.address); !errors.Is(err, context.Canceled) {
			test.Errorf("cancelling %s = %v, want context.Canceled", name, err)
		}
	}
}

func TestNewRejectsProxiesWithoutRepeatingThem(test *testing.T) {
	for _, proxyURL := range []string{"", "https://", "http://secrettoken.proxy.example", "https://secrettoken.proxy example:%zz", "https://secrettoken.%80.example"} {
		if _, err := fetch.New(proxyURL); err == nil || strings.Contains(err.Error(), "secrettoken") {
			test.Errorf("New(%q) = %v, want an error without the address", proxyURL, err)
		}
	}
}

func TestParseAddress(test *testing.T) {
	for typed, want := range map[string]string{
		"example.com":                               "https://example.com",
		" example.com/a page?q=1#top ":              "https://example.com/a%20page?q=1#top",
		"example.com:8080/page":                     "https://example.com:8080/page",
		"//example.com":                             "https://example.com",
		"http://example.com":                        "http://example.com",
		"HTTPS://Example.com":                       "https://Example.com",
		"https://user:pass@example.com/":            "https://user:pass@example.com/",
		"https://1.1.1.1/":                          "https://1.1.1.1/",
		"https://[2606:4700:4700::1111]/":           "https://[2606:4700:4700::1111]/",
		"https://münchen.example/":                  "https://m%C3%BCnchen.example/",
		"https://example.com/?to=http://localhost/": "https://example.com/?to=http://localhost/",
		"example.com/?to=https://example.org/":      "https://example.com/?to=https://example.org/",
		"example.com:8080/https://example.org/":     "https://example.com:8080/https://example.org/",
	} {
		address, err := fetch.ParseAddress(typed)
		if err != nil || address.String() != want {
			test.Errorf("ParseAddress(%q) = %v, %v, want %s", typed, address, err, want)
		}
	}
	for typed, want := range map[string]string{
		"":                             "the address is empty",
		"https://":                     "the address has no website in it",
		"https:///page":                "the address has no website in it",
		"://example.com":               "the address has no website in it",
		"ftp://example.com/":           "ur can't fetch ftp: addresses",
		"file:///etc/passwd":           "ur can't fetch file: addresses",
		"mailto:someone@example.com":   "ur can't fetch mailto: addresses",
		"javascript:alert(1)":          "ur can't fetch javascript: addresses",
		"file:/etc/passwd":             "ur can't fetch file: addresses",
		"mailto:123@example.com":       "ur can't fetch mailto: addresses",
		"https://user:secret@exa mple": "that isn't a web address: ",
		"example.com:99999":            "99999 isn't a port",
		"example.com:0":                "0 isn't a port",
	} {
		_, err := fetch.ParseAddress(typed)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			test.Errorf("ParseAddress(%q) = %v, want %q", typed, err, want)
		}
	}
	for _, host := range []string{
		"localhost", "LocalHost.", "localhost..", "localhost.localdomain", "localhost4.localdomain4", "localhost6.localdomain6",
		"app.localhost:3000", "router", "127.0.0.1..", "printer.local", "nas.home.arpa", "metadata.google.internal",
		"１２７.0.0.１", "printer.ｌocal", "127.0.0.1", "10.1.2.3", "172.31.0.1", "192.168.1.1:8080", "169.254.169.254", "100.100.100.100", "0.0.0.0", "255.255.255.255",
		"[::1]", "[::]", "[::ffff:192.168.1.1]", "[fe80::1%25en0]", "[fd00::1]", "[64:ff9b::a00:1]", "[::ffff:0:127.0.0.1]",
		"[::1%25lo]", "[::ffff:127.0.0.1%25lo]", "127.0.0.1%25lo", "127.0.0.1.%25lo", "localhost%25lo",
	} {
		_, err := fetch.ParseAddress("http://" + host + "/")
		var local *fetch.LocalHostError
		if !errors.As(err, &local) {
			test.Errorf("http://%s/ = %v, want LocalHostError", host, err)
		}
	}
	for _, host := range []string{"127.1", "2130706433", "0x7f.0.0.1", "0x7f000001", "10.0.0.0x1", "127.0.0.08", "127.0.0.0x", "99999999999999999999"} {
		if _, err := fetch.ParseAddress("http://" + host + "/"); err == nil || !strings.Contains(err.Error(), "isn't a complete IP address") {
			test.Errorf("http://%s/ = %v, want a complaint about the IP address", host, err)
		}
	}
}
