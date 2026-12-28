package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

const goodToken = "good-token"

func newClient(test *testing.T, server *apitest.Server) *api.Client {
	test.Helper()
	server.Accept(goodToken)
	client, err := api.New(server.URL, goodToken, api.WithRetryDelay(time.Millisecond))
	if err != nil {
		test.Fatal(err)
	}
	return client
}

func TestNewChecksTheAddress(test *testing.T) {
	for _, address := range []string{
		"http://api.example", "ftp://localhost", "api.example", "", "://", "https://:443",
		"https://api.example/?key=value", "https://api.example?", "https://api.example#part", "https://user:secret@api.example",
	} {
		if _, err := api.New(address, ""); err == nil {
			test.Errorf("New(%q) succeeded, want an error", address)
		}
	}
	for _, address := range []string{api.DefaultBaseURL, "http://localhost:1234", "http://127.0.0.1:1", "http://[::1]:1"} {
		if _, err := api.New(address, ""); err != nil {
			test.Errorf("New(%q) = %v", address, err)
		}
	}
}

func TestNewChecksTheToken(test *testing.T) {
	for _, token := range []string{
		"urn_secret\npart", "urn_secret\r", "urn_secret part", "urn_secret\t", "urn_secret\x00", "urn_secret\x7f", "urn_secret\u200b", "\ufeffurn_secret", "urn_secret\xff",
	} {
		_, err := api.New(api.DefaultBaseURL, token)
		if err == nil || !strings.Contains(err.Error(), "your sign-in") || strings.Contains(err.Error(), "secret") {
			test.Errorf("New with the token %q = %v, want an error that doesn't show it", token, err)
		}
	}
	if _, err := api.New(api.DefaultBaseURL, "urn_aZ09-._~+/="); err != nil {
		test.Errorf("New with a good token = %v", err)
	}
}

func TestAddressCanHaveAPath(test *testing.T) {
	asked := make(chan string, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		asked <- request.URL.Path
		_, _ = response.Write([]byte(`{"locations":[]}`))
	}))
	defer gateway.Close()
	for _, ending := range []string{"", "/", "/#"} {
		client, err := api.New(gateway.URL+"/api"+ending, "")
		if err != nil {
			test.Fatal(err)
		}
		if _, err := client.Countries(context.Background()); err != nil {
			test.Fatal(err)
		}
		if got, want := <-asked, "/api"+apitest.PathCountries; got != want {
			test.Errorf("with %q at the end, asked for %q, want %q", ending, got, want)
		}
	}
}

func TestRedeemAuthCodeSurvivesALostAnswer(test *testing.T) {
	server := apitest.NewServer(test)
	server.AddAuthCode("the-code", "the-token")
	// The code is spent by the first request, so only the request ID makes the
	// second one work.
	server.Fail(apitest.PathCodeLogin, apitest.Fault{Drop: true, AfterActing: true})
	token, err := newClient(test, server).RedeemAuthCode(context.Background(), "the-code")
	if err != nil || token != "the-token" {
		test.Fatalf("RedeemAuthCode = %q, %v", token, err)
	}
	if sent := len(server.Requests(apitest.PathCodeLogin)); sent != 2 {
		test.Errorf("sent %d requests, want 2", sent)
	}
}

func TestRedeemAuthCodeReportsRefusal(test *testing.T) {
	server := apitest.NewServer(test)
	_, err := newClient(test, server).RedeemAuthCode(context.Background(), "wrong")
	var refusal *api.RefusalError
	if !errors.As(err, &refusal) || !strings.Contains(refusal.Message, "incomplete") {
		test.Fatalf("error = %v, want URnetwork's own refusal", err)
	}
}

func TestCreateProxySendsOneKeyForEveryTry(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	server.Fail(
		apitest.PathCreateProxy,
		apitest.Fault{Drop: true, AfterActing: true},
		apitest.Fault{Status: http.StatusConflict, Body: `{"error":"Still running.","code":"idempotency_in_progress"}`},
	)
	place := apitest.Places()[0]
	record, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "munich", Note: "ur: Munich", Location: &place})
	if err != nil {
		test.Fatal(err)
	}
	proxies := server.Proxies()
	if len(proxies) != 1 || proxies[0].ClientID != record.ClientID {
		test.Fatalf("server has %d proxies, want only the one returned", len(proxies))
	}
	requests := server.Requests(apitest.PathCreateProxy)
	if len(requests) != 3 {
		test.Fatalf("sent %d requests, want 3", len(requests))
	}
	key := requests[0].Header.Get("Idempotency-Key")
	for _, request := range requests {
		if request.Header.Get("Idempotency-Key") != key || len(key) < 16 {
			test.Errorf("idempotency key = %q, want %q", request.Header.Get("Idempotency-Key"), key)
		}
	}

	if _, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "second"}); err != nil {
		test.Fatal(err)
	}
	if next := server.Requests(apitest.PathCreateProxy)[3].Header.Get("Idempotency-Key"); next == key {
		test.Error("a new proxy reused the key of an earlier one")
	}
}

func TestCreateProxyLocation(test *testing.T) {
	munich := apitest.Places()[0]
	cases := map[string]struct {
		place *api.Location
		want  map[string]any
	}{
		"a place": {place: &munich, want: map[string]any{
			"connect_location_id": map[string]any{"location_id": munich.ID},
			"name":                "Munich", "location_type": "city", "city": "Munich", "region": "Bavaria",
			"country": "Germany", "country_code": "de", "city_location_id": munich.CityLocationID,
			"region_location_id": munich.RegionLocationID, "country_location_id": munich.CountryLocationID,
		}},
		"best available": {want: map[string]any{"connect_location_id": map[string]any{"best_available": true}}},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			server := apitest.NewServer(test)
			if _, err := newClient(test, server).CreateProxy(
				context.Background(), api.NewProxy{Name: "name", Note: "note", Location: testCase.place},
			); err != nil {
				test.Fatal(err)
			}
			want, err := json.Marshal(map[string]any{
				"description": "name", "device_spec": "ur", "principal": "note",
				"proxy_config": map[string]any{"initial_device_state": map[string]any{"location": testCase.want}},
			})
			if err != nil {
				test.Fatal(err)
			}
			if got := server.Requests(apitest.PathCreateProxy)[0].Body; !sameJSON(test, got, string(want)) {
				test.Errorf("body = %s\nwant %s", got, want)
			}
		})
	}
}

func sameJSON(test *testing.T, first, second string) bool {
	test.Helper()
	var decodedFirst, decodedSecond any
	if err := errors.Join(json.Unmarshal([]byte(first), &decodedFirst), json.Unmarshal([]byte(second), &decodedSecond)); err != nil {
		test.Fatal(err)
	}
	canonicalFirst, _ := json.Marshal(decodedFirst)
	canonicalSecond, _ := json.Marshal(decodedSecond)
	return string(canonicalFirst) == string(canonicalSecond)
}

func TestCreateProxyResidentialOnly(test *testing.T) {
	for residentialOnly, want := range map[bool]string{
		true:  `{"initial_device_state":{"location":{"connect_location_id":{"best_available":true}}},"exit_class":"residential"}`,
		false: `{"initial_device_state":{"location":{"connect_location_id":{"best_available":true}}}}`,
	} {
		server := apitest.NewServer(test)
		if _, err := newClient(test, server).CreateProxy(
			context.Background(), api.NewProxy{Name: "name", ResidentialOnly: residentialOnly},
		); err != nil {
			test.Fatal(err)
		}
		var body struct {
			ProxyConfig json.RawMessage `json:"proxy_config"`
		}
		if err := json.Unmarshal([]byte(server.Requests(apitest.PathCreateProxy)[0].Body), &body); err != nil {
			test.Fatal(err)
		}
		if got := string(body.ProxyConfig); !sameJSON(test, got, want) {
			test.Errorf("residential only %v: proxy_config = %s\nwant %s", residentialOnly, got, want)
		}
	}
}

func TestCreateProxyRefusalIsFinal(test *testing.T) {
	server := apitest.NewServer(test)
	server.Refuse(apitest.PathCreateProxy, "Your plan's limit is reached.")
	_, err := newClient(test, server).CreateProxy(context.Background(), api.NewProxy{Name: "one"})
	var refusal *api.RefusalError
	var unknown *api.UnknownOutcomeError
	if !errors.As(err, &refusal) || errors.As(err, &unknown) {
		test.Fatalf("error = %v, want a refusal with a known outcome", err)
	}
	if sent := len(server.Requests(apitest.PathCreateProxy)); sent != 1 {
		test.Errorf("sent %d requests, want 1", sent)
	}
}

func TestRefusalSaysWhenToTryAgain(test *testing.T) {
	server := apitest.NewServer(test)
	server.Fail(apitest.PathCreateProxy, apitest.Fault{Refusal: "Your plan allows 20 new proxies a minute.", RetryAfter: 12.5})
	client := newClient(test, server)
	_, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "one"})
	var refusal *api.RefusalError
	if !errors.As(err, &refusal) || refusal.RetryAfter != 12500*time.Millisecond {
		test.Errorf("error = %#v, want a refusal for 12.5 seconds", err)
	}
	if _, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "one"}); err != nil {
		test.Errorf("trying again = %v", err)
	}
}

func TestRefusalsWithOddDelays(test *testing.T) {
	for sent, want := range map[string]time.Duration{
		`60`: time.Minute, `"60"`: time.Minute, `-1`: 0, `null`: 0, `"soon"`: 0, `"NaN"`: 0, `{}`: 0, `1e300`: 24 * time.Hour, `1e999`: 24 * time.Hour,
	} {
		server := apitest.NewServer(test)
		server.Fail(apitest.PathRemoveProxy, apitest.Fault{
			Status: http.StatusOK, Body: `{"error": {"message": "Not now.", "retry_after_seconds": ` + sent + `}}`,
		})
		err := newClient(test, server).RemoveProxy(context.Background(), "some-proxy")
		var refusal *api.RefusalError
		if !errors.As(err, &refusal) || refusal.Message != "Not now." || refusal.RetryAfter != want {
			test.Errorf("a delay of %s = %#v, want a refusal for %s", sent, err, want)
		}
	}
}

func TestEveryCallReportsRefusals(test *testing.T) {
	calls := map[string]func(*api.Client) error{
		apitest.PathListProxies: func(client *api.Client) error { _, err := client.ListProxies(context.Background()); return err },
		apitest.PathCountries:   func(client *api.Client) error { _, err := client.Countries(context.Background()); return err },
		apitest.PathSearch: func(client *api.Client) error {
			_, err := client.SearchLocations(context.Background(), "germany")
			return err
		},
		apitest.PathRemoveProxy: func(client *api.Client) error { return client.RemoveProxy(context.Background(), "one") },
		apitest.PathRenew:       func(client *api.Client) error { _, err := client.RenewToken(context.Background()); return err },
		apitest.PathBalance:     func(client *api.Client) error { _, err := client.Balance(context.Background()); return err },
	}
	for path, send := range calls {
		server := apitest.NewServer(test)
		client := newClient(test, server)
		server.Refuse(path, "Not today.")
		var refusal *api.RefusalError
		if err := send(client); !errors.As(err, &refusal) || refusal.Message != "Not today." {
			test.Errorf("%s: error = %v, want the refusal", path, err)
		}
	}
}

func TestFailuresThatLeaveDoubt(test *testing.T) {
	cases := map[string]struct {
		fault    apitest.Fault
		attempts int
		doubt    bool
		message  string
	}{
		"dropped connections":   {fault: apitest.Fault{Drop: true}, attempts: 3, doubt: true, message: "couldn't reach URnetwork"},
		"server error":          {fault: apitest.Fault{Status: 500, Body: "Internal."}, attempts: 1, doubt: true, message: "HTTP 500): Internal."},
		"unavailable":           {fault: apitest.Fault{Status: 503, Body: "Busy."}, attempts: 3, doubt: true, message: "Busy."},
		"web page from between": {fault: apitest.Fault{Status: 502, Body: "<html>secret-ish</html>"}, attempts: 3, doubt: true, message: "(HTTP 502)"},
		"agent key":             {fault: apitest.Fault{Status: 403, Body: "An agent key cannot call this route."}, attempts: 1, message: "agent key"},
		"outcome lost by the server": {
			fault:    apitest.Fault{Status: 409, Body: `{"error":"It may have run.","code":"idempotency_outcome_unknown"}`},
			attempts: 1, doubt: true, message: "HTTP 409): It may have run.",
		},
		"too many requests": {fault: apitest.Fault{Status: 429, Body: "Slow down."}, attempts: 1, message: "Slow down."},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			server := apitest.NewServer(test)
			client := newClient(test, server)
			server.Fail(apitest.PathCreateProxy, testCase.fault, testCase.fault, testCase.fault)
			_, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "one"})
			if err == nil || !strings.Contains(err.Error(), testCase.message) || strings.Contains(err.Error(), "<") {
				test.Errorf("error = %v, want it to mention %q", err, testCase.message)
			}
			var unknown *api.UnknownOutcomeError
			if errors.As(err, &unknown) != testCase.doubt {
				test.Errorf("error leaves doubt = %v, want %v", !testCase.doubt, testCase.doubt)
			}
			if sent := len(server.Requests(apitest.PathCreateProxy)); sent != testCase.attempts {
				test.Errorf("sent %d requests, want %d", sent, testCase.attempts)
			}
		})
	}
}

func TestALaterAnswerDoesNotEndTheDoubt(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	for _, first := range []apitest.Fault{
		{Drop: true, AfterActing: true},
		{Status: http.StatusServiceUnavailable, Body: "Busy.", AfterActing: true},
	} {
		for status, message := range map[int]string{
			http.StatusUnauthorized:    api.ErrSignInRejected.Error(),
			http.StatusForbidden:       "Not here.",
			http.StatusTooManyRequests: "Not here.",
			http.StatusOK:              "Not here.",
		} {
			// The first request opens a connection and the later ones reuse it.
			// net/http resends those by itself when the connection breaks.
			body := "Not here."
			if status == http.StatusOK {
				body = `{"error":{"message":"Not here."}}`
			}
			server.Fail(apitest.PathCreateProxy, first, apitest.Fault{Status: status, Body: body})
			_, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "one"})
			var unknown *api.UnknownOutcomeError
			if !errors.As(err, &unknown) || !strings.Contains(err.Error(), message) {
				test.Errorf("after %+v, HTTP %d gave %v, want doubt and %q", first, status, err, message)
			}
		}
	}
}

func TestRefusalsAreShortSingleLines(test *testing.T) {
	for sent, want := range map[string]string{
		"Two\nlines  here.":       "Two lines here.",
		strings.Repeat("a", 1000): strings.Repeat("a", 299) + "…",
		" ":                       "URnetwork refused the request without saying why",
		"<html>Blocked</html>":    "URnetwork refused the request without saying why",
	} {
		server := apitest.NewServer(test)
		client := newClient(test, server)
		server.Refuse(apitest.PathListProxies, sent)
		if _, err := client.ListProxies(context.Background()); err == nil || err.Error() != want {
			test.Errorf("refusal %.20q became %q, want %q", sent, err, want)
		}
	}
}

func TestUnreachableServerLeavesNoDoubt(test *testing.T) {
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	client, err := api.New(stopped.URL, goodToken, api.WithRetryDelay(time.Millisecond))
	if err != nil {
		test.Fatal(err)
	}
	_, err = client.CreateProxy(context.Background(), api.NewProxy{Name: "one"})
	var unknown *api.UnknownOutcomeError
	if err == nil || errors.As(err, &unknown) {
		test.Fatalf("error = %v, want a failure with a known outcome", err)
	}
}

func TestRemoveProxySurvivesALostAnswer(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	record := server.AddProxy("one", "", time.Now())
	server.Fail(apitest.PathRemoveProxy, apitest.Fault{Drop: true, AfterActing: true})
	if err := client.RemoveProxy(context.Background(), record.ClientID); err != nil {
		test.Fatal(err)
	}
	if sent := len(server.Requests(apitest.PathRemoveProxy)); sent != 2 || len(server.Proxies()) != 0 {
		test.Errorf("sent %d requests and left %d proxies, want 2 and none", sent, len(server.Proxies()))
	}
	var refusal *api.RefusalError
	if err := client.RemoveProxy(context.Background(), "unknown"); !errors.As(err, &refusal) {
		test.Errorf("removing an unknown proxy = %v, want a refusal", err)
	}
}

func TestDevicesComeAndGoWithTheirParts(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	lost := apitest.Fault{Drop: true, AfterActing: true}
	server.Fail(apitest.PathCreateDevice, lost)
	device, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"})
	if err != nil {
		test.Fatal(err)
	}
	part, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "a part", ParentID: device.ClientID})
	if err != nil {
		test.Fatal(err)
	}
	made := server.Devices()
	if len(made) != 2 || made[0].Name != "ur mux" || made[1].Name != "a part" || made[1].ParentID != device.ClientID {
		test.Errorf("the account has %+v, want a device with a part", made)
	}
	if made[0].Secret != device.Secret || made[1].Secret != part.Secret || made[1].ClientID != part.ClientID {
		test.Errorf("got %+v and %+v, but the account has %+v", device, part, made)
	}
	want := `{"description":"ur mux","device_spec":"ur"}`
	requests := server.Requests(apitest.PathCreateDevice)
	if len(requests) != 3 || requests[0].Body != want || requests[0].Header.Get("Idempotency-Key") != requests[1].Header.Get("Idempotency-Key") {
		test.Errorf("requests = %+v, want %s twice with the same key first", requests, want)
	}
	if listed, err := client.Devices(context.Background()); err != nil || len(listed) != 1 || listed[0].ClientID != device.ClientID {
		test.Errorf("the devices are %+v, %v, want only the one without a parent", listed, err)
	}

	server.Fail(apitest.PathRemoveDevice, lost)
	if err := client.RemoveDevice(context.Background(), device.ClientID); err != nil || len(server.Devices()) != 0 {
		test.Errorf("removing the device = %v, and %+v are left", err, server.Devices())
	}
	if _, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "a part", ParentID: device.ClientID}); err == nil {
		test.Error("a device that is gone got a part")
	}
}

func TestADeviceWithoutASecret(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	server.Fail(apitest.PathCreateDevice, apitest.Fault{Status: http.StatusOK, Body: `{"client_id":"id"}`})
	_, err := client.CreateDevice(context.Background(), api.NewDevice{Name: "ur mux"})
	var unknown *api.UnknownOutcomeError
	if !errors.As(err, &unknown) {
		test.Errorf("error = %v, want doubt whether there is a device", err)
	}
}

func TestRejectedSignIn(test *testing.T) {
	server := apitest.NewServer(test)
	client, err := api.New(server.URL, "unknown-token")
	if err != nil {
		test.Fatal(err)
	}
	if _, err := client.ListProxies(context.Background()); !errors.Is(err, api.ErrSignInRejected) {
		test.Errorf("error = %v, want ErrSignInRejected", err)
	}
}

func TestCancelledRequestStops(test *testing.T) {
	server := apitest.NewServer(test)
	client := newClient(test, server)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListProxies(cancelled); !errors.Is(err, context.Canceled) {
		test.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestRedirectsAreNotFollowed(test *testing.T) {
	followed := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer elsewhere.Close()
	redirecting := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer redirecting.Close()
	client, err := api.New(redirecting.URL, goodToken)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := client.ListProxies(context.Background()); err == nil || followed {
		test.Errorf("error = %v, followed = %v, want an error and no second request", err, followed)
	}
}

func TestCountriesLeavesOutSmallerPlaces(test *testing.T) {
	server := apitest.NewServer(test)
	countries, err := newClient(test, server).Countries(context.Background())
	if err != nil || len(countries) == 0 {
		test.Fatalf("Countries = %d places, %v", len(countries), err)
	}
	for _, country := range countries {
		if country.Type != api.LocationTypeCountry {
			test.Errorf("%s is a %s", country.Name, country.Type)
		}
	}
}
