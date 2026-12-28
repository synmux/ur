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

	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/websites"
	"github.com/synmux/ur/internal/websites/websitetest"
)

// newClient returns a client that reaches the websites of a network through
// somebody in Iceland.
func newClient(network *websitetest.Network, options ...fetch.Option) *fetch.Client {
	device := exittest.NewDevice(network, "Iceland")
	device.Join(1)
	return fetch.New(exit.New(device, time.Now), append([]fetch.Option{fetch.WithRootCAs(network.RootCAs())}, options...)...)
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

func TestWhatWebsitesSee(test *testing.T) {
	network := websitetest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		_, _ = fmt.Fprintf(response, "%s encrypted=%v accept=%q agent=%q",
			request.Proto, request.TLS != nil, request.Header.Get("Accept"), request.Header.Get("User-Agent"))
	})
	client := newClient(network)
	for address, want := range map[string]string{
		"https://site.example/": `HTTP/2.0 encrypted=true accept="*/*" agent="fetch/1.0"`,
		"http://site.example/":  `HTTP/1.1 encrypted=false accept="*/*" agent="fetch/1.0"`,
	} {
		before := len(network.Connections())
		contents, statusCode, err := get(test.Context(), client, address)
		if err != nil || statusCode != http.StatusOK || contents != want {
			test.Errorf("%s gave %d, %q, %v, want %q", address, statusCode, contents, err, want)
		}
		if made := network.Connections()[before:]; len(made) != 1 || made[0].User != "Iceland" {
			test.Errorf("%s made the connections %+v, want one from Iceland", address, made)
		}
	}
}

func TestCertificatesFromNobodyWhoIsTrusted(test *testing.T) {
	network := websitetest.New(test)
	network.AddSite("site.example", write("fake"))
	client := newClient(network, fetch.WithRootCAs(websitetest.New(test).RootCAs()))
	_, _, err := get(test.Context(), client, "https://site.example/")
	const want = "the connection to site.example isn't safe, because nobody that this computer trusts has signed its certificate"
	if err == nil || err.Error() != want {
		test.Errorf("error = %v, want %q", err, want)
	}
}

func TestPagesSayWhereTheyAre(test *testing.T) {
	network := websitetest.New(test)
	network.AddSite("old.example", func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, "https://somebody:secret@site.example/page", http.StatusFound)
	})
	network.AddSite("site.example", write("contents"))
	page, err := newClient(network).Get(test.Context(), &url.URL{Scheme: "http", Host: "old.example"})
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = page.Body.Close() }()
	if want := "https://somebody:xxxxx@site.example/page"; page.Host != "site.example" || page.Address != want {
		test.Errorf("the page is %s at %s, want %s", page.Address, page.Host, want)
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
	network := websitetest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if asked := request.Header.Get("Accept-Encoding"); asked != "" {
			test.Errorf("the website was asked for %s", asked)
		}
		response.Header().Set("Content-Encoding", "gzip") // as some do for a .gz file
		_, _ = response.Write(archive.Bytes())
	})
	contents, _, err := get(test.Context(), newClient(network), "https://site.example/backup.gz")
	if err != nil || contents != archive.String() {
		test.Errorf("the file is %q, %v, want %q", contents, err, archive.String())
	}
}

func TestRedirects(test *testing.T) {
	network := websitetest.New(test)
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
	client := newClient(network)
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
	for _, made := range network.Connections() {
		if !strings.HasSuffix(made.Address, ".example:443") && made.Address != "final.example:80" {
			test.Errorf("ur connected to %s", made.Address)
		}
	}
}

func TestRedirectsWithAPageThatNeverEnds(test *testing.T) {
	network := websitetest.New(test)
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
	client := newClient(network)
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
	network := websitetest.New(test)
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/start" {
			http.Redirect(response, request, "/end", http.StatusFound)
			return
		}
		_, _ = io.WriteString(response, "arrived")
	})
	contents, _, err := get(test.Context(), newClient(network), "http://site.example/start")
	if made := network.Connections(); err != nil || contents != "arrived" || len(made) != 1 {
		test.Errorf("the page is %q, %v, over %d connections, want 1", contents, err, len(made))
	}
}

func TestLocalAddressesNeverReachURnetwork(test *testing.T) {
	network := websitetest.New(test)
	client := newClient(network)
	for _, address := range []string{
		"http://127.0.0.1/", "https://router/",
		"http://127.0.0.1\u00ad/", "http://printer.loc\u00adal/", // net/http drops the soft hyphens
	} {
		if _, _, err := get(test.Context(), client, address); err == nil {
			test.Errorf("%s was fetched", address)
		}
	}
	if made := network.Connections(); len(made) != 0 {
		test.Errorf("ur connected to %+v", made)
	}
}

func TestFailuresAreExplained(test *testing.T) {
	cases := map[string]struct {
		prepare func(network *websitetest.Network)
		address string
		want    string
	}{
		"no such website": {
			address: "https://missing.example/",
			want:    `there's nothing called "missing.example" on the Internet. Check the address`,
		},
		"no such website without encryption": {
			address: "http://missing.example/",
			want:    `there's nothing called "missing.example" on the Internet. Check the address`,
		},
		"refused": {
			prepare: func(network *websitetest.Network) { network.Refuse("site.example:443") },
			address: "https://site.example/",
			want:    "site.example:443 refused the connection",
		},
		"wrong certificate": {
			prepare: func(network *websitetest.Network) {
				network.AddSiteWithCertificateFor("site.example", "other.example", write("fake"))
			},
			address: "https://site.example/",
			want:    "the connection to site.example isn't safe, because its certificate is for another website",
		},
		"expired certificate": {
			prepare: func(network *websitetest.Network) {
				network.AddSiteWithExpiredCertificate("site.example", write("old"))
			},
			address: "https://site.example/",
			want:    "the connection to site.example isn't safe, because its certificate has expired, or the clock of this computer is wrong",
		},
		"no encryption": {
			prepare: func(network *websitetest.Network) { network.AddUnencryptedSite("site.example", write("open")) },
			address: "https://site.example/",
			want:    "the website at site.example doesn't encrypt its pages there.",
		},
		"no answer": {
			prepare: func(network *websitetest.Network) {
				network.AddSite("site.example", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
			},
			address: "http://site.example/",
			want:    "the connection to site.example ended before there was an answer",
		},
		"cut short": {
			prepare: func(network *websitetest.Network) {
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
			prepare: func(network *websitetest.Network) {
				network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() })
			},
			address: "http://site.example/",
			want:    "the website at site.example took too long to answer",
		},
		"silence before an encrypted answer": { // which comes over HTTP/2
			prepare: func(network *websitetest.Network) {
				network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() })
			},
			address: "https://site.example/",
			want:    "the website at site.example took too long to answer",
		},
		"silence in the middle": {
			prepare: func(network *websitetest.Network) {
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
			network := websitetest.New(test)
			if testCase.prepare != nil {
				testCase.prepare(network)
			}
			_, _, err := get(test.Context(), newClient(network, fetch.WithLongestSilence(100*time.Millisecond)), testCase.address)
			if err == nil || !strings.HasPrefix(err.Error(), testCase.want) {
				test.Errorf("error = %v, want %q", err, testCase.want)
			}
		})
	}
}

// startingDialer says when it begins to connect.
type startingDialer struct {
	websites.Dialer
	started chan<- struct{}
}

func (dialer startingDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialer.started <- struct{}{}
	return dialer.Dialer.DialContext(ctx, network, address)
}

func TestCancelling(test *testing.T) {
	started := make(chan struct{}, 1)
	wait := func(request *http.Request) {
		started <- struct{}{}
		<-request.Context().Done()
	}
	network := websitetest.New(test)
	network.AddSite("answers.example", func(response http.ResponseWriter, request *http.Request) {
		_ = http.NewResponseController(response).Flush()
		wait(request)
	})
	network.AddSite("waits.example", func(_ http.ResponseWriter, request *http.Request) { wait(request) })
	nobody := exit.New(exittest.NewDevice(network, "Iceland"), time.Now)
	for name, fetching := range map[string]struct {
		client  *fetch.Client
		address string
	}{
		"during the page":   {newClient(network), "https://answers.example/"},
		"before the answer": {newClient(network), "https://waits.example/"},
		"while connecting":  {fetch.New(startingDialer{Dialer: nobody, started: started}), "https://waits.example/"},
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
		"http://example.com:25/":       "ur doesn't connect to port 25",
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
		var local *websites.LocalHostError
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
