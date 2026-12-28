package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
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
			"Checking https://site.example, which usually takes 10 to 30 seconds. Location: Best available, usually your own country.\n",
		},
		{
			[]string{"site.example", "-l", "brazil,germany", "--locations", "de"}, []string{"Brazil", "Germany"},
			"LOCATION  CONNECT  ANSWER  RESULT\nBrazil  N ms  N ms  200 OK\nGermany  N ms  N ms  200 OK\n",
			"Checking https://site.example, which usually takes 10 to 30 seconds. Locations: Brazil; Germany.\n",
		},
		{
			[]string{"old.example/page?secret", "-l", "brazil"}, []string{"Brazil", "Brazil"},
			"LOCATION  CONNECT  ANSWER  RESULT\nBrazil  N ms  N ms  200 OK, after a redirect to https://site.example/\n",
			"Checking https://old.example/page?secret, which usually takes 10 to 30 seconds. Location: Brazil.\n",
		},
		{
			[]string{"--tcp", "site.example:443", "-l", "brazil"}, []string{"Brazil"},
			"LOCATION  CONNECT  RESULT\nBrazil  N ms  connected\n",
			"Checking site.example:443, which usually takes 10 to 30 seconds. Location: Brazil.\n",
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
		"missing.example": {"N ms  N ms  404 Not Found", "the check of https://missing.example failed from 2 of 2 places."},
		"odd.example":     {"N ms  N ms  599", "the check of https://odd.example failed from 2 of 2 places."},
		"shut.example":    {"-  -  shut.example:443 refused the connection", "the check of https://shut.example failed from 2 of 2 places."},
		"nobody.example":  {"-  -  there's nothing called \"nobody.example\" on the Internet. Check the address", "the check of https://nobody.example failed from 2 of 2 places."},
	} {
		stdout, stderr, exitCode := fixture.run("check", address, "-l", "germany,brazil")
		wantTable := "LOCATION  CONNECT  ANSWER  RESULT\nGermany  " + want[0] + "\nBrazil  " + want[0] + "\n"
		if exitCode != 1 || withoutTimes(stdout) != wantTable || !strings.HasSuffix(strings.ToLower(stderr), "error: "+want[1]+"\n") {
			test.Errorf("%s: exit %d, stdout = %q, stderr = %q, want %q", address, exitCode, stdout, stderr, want)
		}
		fixture.expectDevices()
	}
}

func TestCheckOfAPortThatIsUnsteady(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.RefuseAfter("site.example:443", 1)
	stdout, stderr, exitCode := fixture.run("check", "--tcp", "site.example:443")
	const want = "LOCATION  CONNECT  RESULT\nBest available (Iceland)  N ms  connected in only 1 of 3 tries\n"
	if exitCode != 1 || withoutTimes(stdout) != want || !strings.HasSuffix(stderr, "Error: The check of site.example:443 failed.\n") {
		test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout, stderr)
	}
	network.RefuseAfter("site.example:443", 1)
	if stdout, _, _ = fixture.run("check", "--tcp", "site.example:443", "--json"); !strings.Contains(stdout, `"result": "unsteady"`) {
		test.Errorf("stdout = %q", stdout)
	}
	fixture.expectDevices()
}

func TestCheckWithPings(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddUDPServer("site.example:443", func(datagram []byte) []byte { return datagram })
	reached := netip.MustParseAddr(websitetest.NamedUDPServerIP)
	const note = "Checking site.example, which can take up to a minute. Locations: Brazil; Germany.\n"
	for _, wanted := range []struct {
		rules    exittest.Pings
		result   string
		stderr   string
		exitCode int
	}{
		{exittest.Pings{}, "N ms  answered", note, 0},
		{exittest.Pings{Lost: []uint16{2}}, "N ms  answered only 3 of 4 pings", note, 0},
		{exittest.Pings{Lost: []uint16{1, 2}}, "N ms  answered only 2 of 4 pings", note + "Error: The check of site.example failed from 2 of 2 places.\n", 1},
		{exittest.Pings{Silent: []netip.Addr{reached}}, "-  no answer within 3 seconds", note + "Error: The check of site.example failed from 2 of 2 places.\n", 1},
		{
			exittest.Pings{PeopleWithout: 1000}, "-  not checked: nobody there carries pings at the moment",
			note + "Error: Ur couldn't check site.example from 2 of 2 places.\n", 1,
		},
	} {
		fixture.pings = wanted.rules
		fixture.pings.Delay = time.Millisecond
		stdout, stderr, exitCode := fixture.run("check", "--ping", "site.example", "--locations", "brazil,germany")
		want := "LOCATION  ANSWER  RESULT\nBrazil  " + wanted.result + "\nGermany  " + wanted.result + "\n"
		if withoutTimes(stdout) != want || stderr != wanted.stderr || exitCode != wanted.exitCode {
			test.Errorf("exit %d, stdout = %q, stderr = %q, want %+v", exitCode, stdout, stderr, wanted)
		}
		// The pings have a part of the device to themselves, one for each place.
		devices := fixture.networks[len(fixture.networks)-1].PingDevices()
		if len(devices) != 2 || devices[0].Name != "Brazil" || devices[1].Name != "Germany" || devices[0].Secret == devices[1].Secret {
			test.Errorf("the devices for pings are %+v", devices)
		}
		fixture.expectDevices()
	}
	fixture.pings = exittest.Pings{}
	stdout, _ := fixture.mustRun("check", "--ping", "site.example", "--json")
	if !strings.Contains(stdout, `"kind": "ping"`) || !strings.Contains(stdout, `"answer_ms"`) || strings.Contains(stdout, `"connect_ms"`) {
		test.Errorf("stdout = %q", stdout)
	}
}

// TestCheckWhenPingsCannotBeSetUp is about a second device that URnetwork refuses.
func TestCheckWhenPingsCannotBeSetUp(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.pingTrouble = errors.New("no pings today")
	fixture.mustFail("No pings today.", "check", "--ping", "site.example")
	fixture.expectDevices()
}

func TestCheckWhenNobodyIsThere(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.isEmpty, fixture.trouble = true, exit.ErrNoData
	stdout, stderr, exitCode := fixture.run("check", "site.example", "--locations", "germany")
	const want = "LOCATION  CONNECT  ANSWER  RESULT\n" +
		"Germany  -  -  not checked: your account has no data left. Run `ur account` to see how much it has\n"
	if exitCode != 1 || withoutTimes(stdout) != want || !strings.HasSuffix(stderr, "Error: Ur couldn't check https://site.example.\n") {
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
	if exitCode != 1 || !strings.HasSuffix(stderr, "Error: The check of https://somebody:xxxxx@moody.example/page failed.\n") {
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
		"Checking https://site.example, which usually takes 10 to 30 seconds. Location: Germany.\n" +
		"Checking https://site.example, which usually takes 10 to 30 seconds. Location: Brazil.\n"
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
	fixture.mustFail("Ur can't use --tcp and --ping at the same time.", "check", "site.example:443", "--tcp", "--ping")
	fixture.mustFail("--ping needs only a name or an IP address, such as `ur check --ping example.com`.", "check", "--ping", "https://site.example")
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
		want := "Checking https://site.example, which usually takes 10 to 30 seconds. Locations: Germany; Brazil.\nCancelled.\n"
		if stderr := fixture.stderr.String(); exitCode != 130 || stderr != want || fixture.stdout.Len() != 0 {
			test.Errorf("%s: exit %d, stdout = %q, stderr = %q, want %q", name, exitCode, fixture.stdout.String(), stderr, want)
		}
		fixture.expectDevices()
	}
}
