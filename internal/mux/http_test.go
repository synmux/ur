package mux_test

import (
	"bufio"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// request sends a request as it is written, and returns the answer to it.
func (fixture *fixture) request(lines ...string) (net.Conn, *http.Response) {
	fixture.test.Helper()
	program := fixture.connect()
	_, _ = io.WriteString(program, strings.Join(lines, "\r\n")+"\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(program), nil)
	if err != nil {
		fixture.test.Fatal(err)
	}
	return program, response
}

func TestHeadersAboutProxiesStayAsTheyWere(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	names := []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"}
	received := make(chan http.Header, 1)
	fixture.network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) {
		about := http.Header{}
		for _, name := range names {
			if values, isThere := request.Header[name]; isThere {
				about[name] = values
			}
		}
		received <- about
	})
	for name, headers := range map[string]http.Header{
		"without any": {},
		"with some": {
			"Forwarded": {"for=192.0.2.60", `for="[2001:db8::1]"`}, "X-Forwarded-For": {"203.0.113.7, 203.0.113.8", "203.0.113.9"},
			"X-Forwarded-Host": {"other.example"}, "X-Forwarded-Proto": {"https"},
		},
	} {
		test.Run(name, func(test *testing.T) {
			lines := []string{"GET http://site.example/ HTTP/1.1", "Host: site.example"}
			for name, values := range headers {
				for _, value := range values {
					lines = append(lines, name+": "+value)
				}
			}
			fixture.request(lines...)
			if got := <-received; !maps.EqualFunc(got, headers, slices.Equal) {
				test.Errorf("the website got %v, want %v", got, headers)
			}
		})
	}
}

func TestAPageWithoutAType(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	contents := "<html>" + strings.Repeat("the page ", 10<<10)
	fixture.network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/hints" {
			response.Header().Set("Link", "</style.css>; rel=preload")
			response.WriteHeader(http.StatusEarlyHints)
			response.Header().Del("Link")
		}
		response.Header()["Content-Type"] = nil // or this server guesses one too
		if request.URL.Path == "/typed" {
			response.Header().Set("Content-Type", "text/x-odd")
		}
		_, _ = io.WriteString(response, contents)
	})
	get := func(path string) (types []string, length int64) {
		program := fixture.connect()
		_, _ = io.WriteString(program, "GET http://site.example"+path+" HTTP/1.1\r\nHost: site.example\r\nConnection: close\r\n\r\n")
		reader := bufio.NewReader(program)
		response, err := http.ReadResponse(reader, nil)
		if err == nil && response.StatusCode == http.StatusEarlyHints {
			response, err = http.ReadResponse(reader, nil)
		}
		if err != nil {
			test.Fatal(err)
		}
		length, _ = io.Copy(io.Discard, response.Body)
		return response.Header["Content-Type"], length
	}
	for path, want := range map[string][]string{"/": nil, "/hints": nil, "/typed": {"text/x-odd"}} {
		// The headers often leave before the contents, and then nobody can guess. For a
		// page as long as this one, they don't in about a third of the tries.
		for range 50 {
			if types, length := get(path); !slices.Equal(types, want) || length != int64(len(contents)) {
				test.Fatalf("%s has the types %q, want %q, and %d bytes, want %d", path, types, want, length, len(contents))
			}
		}
	}
}

func TestAProgramThatClosesItsSideTooEarly(test *testing.T) {
	const want = "ur: the program closed the connection before the answer came. Keep it open until then.\n"
	for name, prepare := range map[string]func(*fixture) (arrived <-chan struct{}){
		"while the website thinks": func(fixture *fixture) <-chan struct{} {
			arrived := make(chan struct{})
			fixture.network.AddSite("site.example", func(_ http.ResponseWriter, request *http.Request) {
				close(arrived)
				<-request.Context().Done()
			})
			return arrived
		},
		"while ur connects": func(fixture *fixture) <-chan struct{} {
			stuck := stuckDialer{dials: make(chan struct{}, 1)}
			fixture.rotation.Use(0, stuck)
			return stuck.dials
		},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test, true, "Germany")
			arrived := prepare(fixture)
			program := fixture.connect()
			_, _ = io.WriteString(program, "GET http://site.example/ HTTP/1.0\r\n\r\n")
			<-arrived
			_ = program.(*net.TCPConn).CloseWrite()
			response, err := http.ReadResponse(bufio.NewReader(program), nil)
			if err != nil {
				test.Fatal(err)
			}
			explanation, _ := io.ReadAll(response.Body)
			if response.StatusCode != http.StatusBadRequest || string(explanation) != want {
				test.Errorf("got %d %q, want %q", response.StatusCode, explanation, want)
			}
			fixture.expectConnections(0)
			fixture.expectFailures()
		})
	}
}

func TestAnImproperAnswerHasItsPlace(test *testing.T) {
	fixture := newFixture(test, true, "Germany")
	fixture.network.AddServer("odd.example:80", "", func(connection net.Conn) {
		_, _ = http.ReadRequest(bufio.NewReader(connection))
		_, _ = io.WriteString(connection, "this isn't HTTP\r\n\r\n")
	})
	_, response := fixture.request("GET http://odd.example/ HTTP/1.1", "Host: odd.example")
	explanation, _ := io.ReadAll(response.Body)
	if want := "ur: odd.example gave no proper answer.\n"; response.StatusCode != http.StatusBadGateway || string(explanation) != want {
		test.Errorf("got %d %q, want %q", response.StatusCode, explanation, want)
	}
	fixture.expectFailures("Germany: odd.example gave no proper answer (1)")
}
