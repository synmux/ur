package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/websites/websitetest"
)

var measured = regexp.MustCompile(`\b[0-9]+ ms`)

// withoutTimes replaces the times in a table, which differ with every run, and the
// spaces that depend on them.
func withoutTimes(table string) string {
	return regexp.MustCompile(` {2,}`).ReplaceAllString(measured.ReplaceAllString(table, "N ms"), "  ")
}

func TestCheckFromPlaces(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("old.example", func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, "https://site.example/", http.StatusFound)
	})
	for index, wanted := range []struct {
		arguments []string
		places    []string
		stdout    string
		stderr    string
	}{
		{
			[]string{"site.example"}, []string{"Best available"},
			"LOCATION  CONNECT  ANSWER  RESULT\nBest available (Iceland)  N ms  N ms  200 OK\n",
			"Checking site.example. Location: Best available, usually your own country.\n",
		},
		{
			[]string{"site.example", "-l", "brazil,germany", "--locations", "de"}, []string{"Brazil", "Germany"},
			"LOCATION  CONNECT  ANSWER  RESULT\nBrazil  N ms  N ms  200 OK\nGermany  N ms  N ms  200 OK\n",
			"Checking site.example. Locations: Brazil; Germany.\n",
		},
		{
			[]string{"old.example/page?secret", "-l", "brazil"}, []string{"Brazil", "Brazil"},
			"LOCATION  CONNECT  ANSWER  RESULT\nBrazil  N ms  N ms  200 OK, after a redirect to site.example\n",
			"Checking old.example. Location: Brazil.\n",
		},
		{
			[]string{"--tcp", "site.example:443", "-l", "brazil"}, []string{"Brazil"},
			"LOCATION  CONNECT  RESULT\nBrazil  N ms  connected\n",
			"Checking site.example. Location: Brazil.\n",
		},
	} {
		before := len(network.Connections())
		stdout, stderr := fixture.mustRun(append([]string{"check"}, wanted.arguments...)...)
		if withoutTimes(stdout) != wanted.stdout || stderr != wanted.stderr {
			test.Errorf("%q: stdout = %q, stderr = %q, want %q and %q", wanted.arguments, stdout, stderr, wanted.stdout, wanted.stderr)
		}
		var users []string
		for _, made := range network.Connections()[before:] {
			users = append(users, made.User)
		}
		slices.Sort(users)
		if want := slices.Sorted(slices.Values(slices.Repeat(wanted.places, 4))); !slices.Equal(users, want) {
			test.Errorf("%q: the connections came from %q, want %q", wanted.arguments, users, want)
		}
		if !fixture.network(index + 1).IsClosed() {
			test.Errorf("%q: the connections to URnetwork are still there", wanted.arguments)
		}
		fixture.expectDevices()
	}
}

func TestCheckOfWhatDoesNotWork(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("missing.example", respond(http.StatusNotFound, ""))
	network.AddSite("odd.example", respond(599, ""))
	network.Refuse("shut.example:443")
	for address, want := range map[string][2]string{
		"missing.example": {"N ms  N ms  404 Not Found", "the check of missing.example failed from 2 of 2 places."},
		"odd.example":     {"N ms  N ms  599", "the check of odd.example failed from 2 of 2 places."},
		"shut.example":    {"-  -  shut.example:443 refused the connection", "the check of shut.example failed from 2 of 2 places."},
		"nobody.example":  {"-  -  there's no website at \"nobody.example\". Check the address", "the check of nobody.example failed from 2 of 2 places."},
	} {
		stdout, stderr, exitCode := fixture.run("check", address, "-l", "germany,brazil")
		wantTable := "LOCATION  CONNECT  ANSWER  RESULT\nGermany  " + want[0] + "\nBrazil  " + want[0] + "\n"
		if exitCode != 1 || withoutTimes(stdout) != wantTable || !strings.HasSuffix(strings.ToLower(stderr), "error: "+want[1]+"\n") {
			test.Errorf("%s: exit %d, stdout = %q, stderr = %q, want %q", address, exitCode, stdout, stderr, want)
		}
		fixture.expectDevices()
	}
}

func TestCheckWhenNobodyIsThere(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.isEmpty, fixture.trouble = true, exit.ErrNoData
	stdout, stderr, exitCode := fixture.run("check", "site.example", "--locations", "germany")
	const want = "LOCATION  CONNECT  ANSWER  RESULT\n" +
		"Germany  -  -  not checked: your account has no data left. Run `ur account` to see how much it has\n"
	if exitCode != 1 || withoutTimes(stdout) != want || !strings.HasSuffix(stderr, "Error: Ur couldn't check site.example.\n") {
		test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout, stderr)
	}
	fixture.expectDevices()
}

func TestCheckAsJSON(test *testing.T) {
	fixture, network := newFetchFixture(test)
	asked := make(chan struct{}, 1) // only the first request gets through
	network.AddSite("moody.example", func(response http.ResponseWriter, _ *http.Request) {
		select {
		case asked <- struct{}{}:
		default:
			response.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	stdout, stderr, exitCode := fixture.run("check", "https://somebody:secret@moody.example/page", "--json")
	if exitCode != 1 || !strings.HasSuffix(stderr, "Error: The check of moody.example failed.\n") {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		test.Fatal(err)
	}
	place := decoded["locations"].([]any)[0].(map[string]any)
	tries := place["tries"].([]any)
	for _, timed := range append(slices.Clone(tries), any(place)) {
		fields := timed.(map[string]any)
		connect, answer := fields["connect_ms"].(float64), fields["answer_ms"].(float64)
		if connect < 1 || answer < connect {
			test.Errorf("the times of %v are %f and %f", fields, connect, answer)
		}
		delete(fields, "connect_ms")
		delete(fields, "answer_ms")
	}
	bad := map[string]any{"status_code": 503.0}
	want := map[string]any{
		"target": "https://somebody:xxxxx@moody.example/page", "kind": "http", "succeeded": false,
		"locations": []any{map[string]any{
			"location": "Best available", "countries": []any{"Iceland"}, "result": "http_error", "status_code": 503.0,
			"tries": []any{map[string]any{"status_code": 200.0}, bad, bad, bad},
		}},
	}
	if !reflect.DeepEqual(decoded, want) {
		test.Errorf("the result is %v, want %v", decoded, want)
	}
	if stdout, _, _ := fixture.run("check", "moody.example"); !strings.HasSuffix(stdout, "503 Service Unavailable\n") {
		test.Errorf("stdout = %q", stdout)
	}
	<-asked
	if stdout, _, _ := fixture.run("check", "moody.example"); !strings.HasSuffix(stdout, "503 Service Unavailable in 3 of 4 tries\n") {
		test.Errorf("stdout = %q", stdout)
	}
	stdout, _ = fixture.mustRun("check", "site.example", "-l", "brazil", "--json")
	if !strings.Contains(stdout, `"succeeded": true`) || strings.Contains(stdout, "problem") || strings.Contains(stdout, "redirected_to") {
		test.Errorf("stdout = %q", stdout)
	}
	network.Refuse("shut.example:443")
	stdout, _, _ = fixture.run("check", "shut.example", "--json")
	if !strings.Contains(stdout, `"result": "no_answer"`) || strings.Count(stdout, `"problem": "shut.example:443 refused the connection"`) != 3 ||
		strings.Contains(stdout, "_ms") {
		test.Errorf("stdout = %q", stdout)
	}
}

func TestCheckOnTheFreePlan(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.SetBalance("Free", 0, 0, 0)
	stdout, stderr := fixture.mustRun("check", "site.example", "--locations", "germany,brazil")
	const wantTable = "LOCATION  CONNECT  ANSWER  RESULT\nGermany  N ms  N ms  200 OK\nBrazil  N ms  N ms  200 OK\n"
	const wantNotes = "The Free plan is for 2 devices at a time, so ur checks one place after the other.\n" +
		"Checking site.example. Location: Germany.\nChecking site.example. Location: Brazil.\n"
	if withoutTimes(stdout) != wantTable || stderr != wantNotes {
		test.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}
	// Each place had a connection to URnetwork of its own.
	if opened := fixture.network(2).Devices(); len(opened) != 1 || opened[0].Name != "Brazil" {
		test.Errorf("the second connection has %+v", opened)
	}
	fixture.expectDevices()

	// The plan doesn't matter for a single place.
	fixture.server.Fail(apitest.PathBalance, apitest.Fault{Refusal: "Not today."})
	fixture.mustFail("Couldn't check your plan: Not today.", "check", "site.example", "--locations", "germany,brazil")
	fixture.mustRun("check", "site.example", "--locations", "germany")
}

func TestCheckExplainsWhatIsWrong(test *testing.T) {
	newFixture(test).mustFail("You're not signed in. Run `ur login` first.", "check", "site.example")

	fixture, _ := newFetchFixture(test)
	fixture.mustFail("Say what to check, such as `ur check example.com`.", "check")
	fixture.mustFail("Ur can only check one address at a time, and doesn't know what to do with \"brazil\". "+
		"Give the places as one list, such as `ur check example.com --locations \"germany, new york\"`.",
		"check", "site.example", "--locations", "germany,", "brazil")
	fixture.mustFail("--locations is empty.", "check", "site.example", "--locations", " , ")
	fixture.mustFail("--tcp needs a host and a port, such as `ur check --tcp example.com:5432`.", "check", "site.example", "--tcp")
	fixture.mustFail("Ur can't check ftp: addresses", "check", "ftp://site.example")
	fixture.mustFail("Ur doesn't connect to port 25, because URnetwork suspends accounts", "check", "--tcp", "site.example:25")
	fixture.mustFail(`"192.168.1.1" is on this computer or your own network, which URnetwork can't reach.`, "check", "--tcp", "192.168.1.1:80")
	fixture.mustFail(`URnetwork has nowhere called "atlantis" right now.`, "check", "site.example", "--locations", "germany,atlantis")
	if added := len(fixture.server.Requests(apitest.PathCreateDevice)); added != 0 {
		test.Errorf("commands that failed added %d devices", added)
	}
}

func TestCancelledCheck(test *testing.T) {
	for name, prepare := range map[string]func(*linkedFixture, *websitetest.Network){
		"while connecting": func(fixture *linkedFixture, _ *websitetest.Network) { fixture.isEmpty = true },
		"while asking":     func(_ *linkedFixture, network *websitetest.Network) { network.Ignore("site.example:443") },
	} {
		fixture, network := newFetchFixture(test)
		prepare(fixture, network)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		open := fixture.app.OpenNetwork
		fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
			time.AfterFunc(10*time.Millisecond, cancel)
			return open(ctx, apiURL, version)
		}
		exitCode := fixture.app.Run(ctx, []string{"check", "site.example", "-l", "germany,brazil"})
		want := "Checking site.example. Locations: Germany; Brazil.\nCancelled.\n"
		if stderr := fixture.stderr.String(); exitCode != 130 || stderr != want || fixture.stdout.Len() != 0 {
			test.Errorf("%s: exit %d, stdout = %q, stderr = %q, want %q", name, exitCode, fixture.stdout.String(), stderr, want)
		}
		fixture.expectDevices()
	}
}
