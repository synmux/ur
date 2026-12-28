package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/cli"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/settings"
)

const day = 24 * time.Hour

// scriptedPrompter answers prompts from a script and keeps what it was asked.
type scriptedPrompter struct {
	secret  string
	pick    string
	several []string
	agree   bool
	asked   []string
}

func (prompter *scriptedPrompter) Secret(_ context.Context, title, _ string) (string, error) {
	prompter.asked = append(prompter.asked, title)
	return prompter.secret, nil
}

func (prompter *scriptedPrompter) ChooseOne(_ context.Context, title, _ string, choices []string) (int, error) {
	prompter.asked = append(prompter.asked, title+" "+strings.Join(choices, "|"))
	index := slices.Index(choices, prompter.pick)
	if index < 0 {
		return 0, fmt.Errorf("the script wants %q, which isn't one of %q", prompter.pick, choices)
	}
	return index, nil
}

func (prompter *scriptedPrompter) ChooseSeveral(_ context.Context, title, _ string, choices []string) ([]int, error) {
	prompter.asked = append(prompter.asked, title+" "+strings.Join(choices, "|"))
	var indexes []int
	for _, wanted := range prompter.several {
		indexes = append(indexes, slices.Index(choices, wanted))
	}
	return indexes, nil
}

func (prompter *scriptedPrompter) Confirm(_ context.Context, question, _, _ string) (bool, error) {
	prompter.asked = append(prompter.asked, question)
	return prompter.agree, nil
}

// fixture is ur connected to a stand-in for URnetwork.
type fixture struct {
	test     *testing.T
	server   *apitest.Server
	store    *credentials.Store
	prompter *scriptedPrompter
	app      *cli.App
	stdout   bytes.Buffer
	stderr   bytes.Buffer
}

// newFixture starts signed out, with nobody to answer prompts.
func newFixture(test *testing.T) *fixture {
	test.Helper()
	directory := settings.NewDirectory(test.TempDir())
	created := &fixture{
		test:     test,
		server:   apitest.NewServer(test),
		store:    credentials.NewStore(directory),
		prompter: &scriptedPrompter{},
	}
	created.app = &cli.App{
		Stdin:      strings.NewReader(""),
		Stdout:     &created.stdout,
		Stderr:     &created.stderr,
		Prompter:   created.prompter,
		Settings:   directory,
		Store:      created.store,
		APIURL:     created.server.URL,
		APIOptions: []api.Option{api.WithRetryDelay(time.Millisecond)},
		Now:        time.Now,
	}
	return created
}

func newSignedInFixture(test *testing.T) *fixture {
	test.Helper()
	created := newFixture(test)
	created.saveToken(apitest.Token(time.Now().Add(30 * day)))
	return created
}

func (fixture *fixture) saveToken(secret string) {
	fixture.test.Helper()
	fixture.server.Accept(secret)
	token, err := credentials.ParseToken(secret)
	if err != nil {
		fixture.test.Fatal(err)
	}
	if err := fixture.store.Save(context.Background(), token); err != nil {
		fixture.test.Fatal(err)
	}
}

func (fixture *fixture) savedToken() string {
	fixture.test.Helper()
	token, err := fixture.store.Load()
	if err != nil {
		fixture.test.Fatal(err)
	}
	return token.Secret
}

// run runs a command line and returns what it printed and its exit code.
func (fixture *fixture) run(arguments ...string) (stdout, stderr string, exitCode int) {
	fixture.test.Helper()
	fixture.stdout.Reset()
	fixture.stderr.Reset()
	exitCode = fixture.app.Run(context.Background(), arguments)
	return fixture.stdout.String(), fixture.stderr.String(), exitCode
}

func (fixture *fixture) mustRun(arguments ...string) (stdout, stderr string) {
	fixture.test.Helper()
	stdout, stderr, exitCode := fixture.run(arguments...)
	if exitCode != 0 {
		fixture.test.Fatalf("ur %s exited with %d: %s", strings.Join(arguments, " "), exitCode, stderr)
	}
	return stdout, stderr
}

// mustFail checks that a command fails with the message and prints no result.
func (fixture *fixture) mustFail(wantMessage string, arguments ...string) {
	fixture.test.Helper()
	stdout, stderr, exitCode := fixture.run(arguments...)
	if exitCode != 1 || !strings.Contains(stderr, wantMessage) || stdout != "" {
		fixture.test.Errorf("ur %s exited with %d\nstdout: %s\nstderr: %s\nwant exit 1 and stderr with: %s",
			strings.Join(arguments, " "), exitCode, stdout, stderr, wantMessage)
	}
}

func (fixture *fixture) proxyNames() []string {
	var names []string
	for _, record := range fixture.server.Proxies() {
		names = append(names, record.DeviceName)
	}
	return names
}

func TestLoginWithAuthCode(test *testing.T) {
	token := apitest.Token(time.Now().Add(30 * day))
	for name, prepare := range map[string]func(*fixture){
		"typed": func(fixture *fixture) {
			fixture.app.Interactive = true
			fixture.prompter.secret = "the-code"
		},
		"piped over several lines": func(fixture *fixture) { fixture.app.Stdin = strings.NewReader("the-\n  code\n") },
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test)
			fixture.server.AddAuthCode("the-code", token)
			prepare(fixture)
			stdout, stderr := fixture.mustRun("login")
			if stdout != "" || stderr != "Signed in to example-network.\n" {
				test.Errorf("stdout = %q, stderr = %q", stdout, stderr)
			}
			if fixture.savedToken() != token {
				test.Error("the saved sign-in isn't the one that URnetwork sent")
			}
		})
	}
}

func TestTextFromTheAPICannotDisturbTheTerminal(test *testing.T) {
	fixture := newFixture(test)
	fixture.server.AddAuthCode("the-code", apitest.TokenFor("evil\x1b[2J\nname", time.Now().Add(30*day)))
	fixture.app.Stdin = strings.NewReader("the-code")
	if _, stderr := fixture.mustRun("login"); stderr != "Signed in to evil[2J name.\n" {
		test.Errorf("login printed %q", stderr)
	}
	fixture.server.Refuse(apitest.PathCreateProxy, "No\x1b]0;title\x07 more.")
	if _, stderr, _ := fixture.run("proxy", "create", "best"); stderr != "Error: Couldn't create \"best-available\": No]0;title more.\n" {
		test.Errorf("create printed %q", stderr)
	}
	fixture.server.SetBalance("Pro\x1b[2J\nplan", 0, 0, 0)
	if stdout, _ := fixture.mustRun("account"); !strings.HasPrefix(stdout, "Plan       Pro[2J plan\n") {
		test.Errorf("account printed %q", stdout)
	}
	fixture.server.Fail(apitest.PathSearch, apitest.Fault{
		Status: http.StatusOK,
		Body:   `{"locations":[{"name":"A","location_type":"ci\u001b[2Jty","country_code":"d\u202ee"}]}`,
	})
	if stdout, _ := fixture.mustRun("locations", "a"); !strings.Contains(stdout, "A         ci[2Jty  DE ") {
		test.Errorf("locations printed %q", stdout)
	}
	unnamed := apitest.Fault{Status: http.StatusOK, Body: `{"clients":[{"client_id":"id\u001b[2J\u202eone"}]}`}
	fixture.server.Fail(apitest.PathListProxies, unnamed, unnamed)
	if stdout, _ := fixture.mustRun("proxy", "list"); !strings.HasSuffix(stdout, "  id[2Jone\n") {
		test.Errorf("list printed %q", stdout)
	}
	twins := `{"clients":[{"client_id":"\u001b[2Jone","device_name":"web"},{"client_id":"two\u202e","device_name":"web"}]}`
	fixture.server.Fail(apitest.PathListProxies, apitest.Fault{Status: http.StatusOK, Body: twins})
	fixture.app.Interactive = true
	fixture.run("proxy", "url")
	fixture.run("proxy", "url")
	if want := []string{
		"Which proxy? id[2Jone (location unknown)",
		"Which proxy? web (location unknown) [2Jone|web (location unknown) two",
	}; !slices.Equal(fixture.prompter.asked, want) {
		test.Errorf("asked %q, want %q", fixture.prompter.asked, want)
	}
}

func TestLoginDoesNotReadASecretInTheOpen(test *testing.T) {
	fixture := newFixture(test)
	fixture.app.StdinIsTerminal = true // but stderr isn't one, as in `ur login 2>log`
	input := strings.NewReader("the-code")
	fixture.app.Stdin = input
	fixture.mustFail("There's no way to ask for your auth code or API key", "login")
	if input.Len() != len("the-code") {
		test.Error("login read what was typed")
	}
}

func TestLoginWhenTheAuthCodeIsNotAuthorised(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.app.EnvironmentToken = "urn_environment"
	fixture.app.Stdin = strings.NewReader("the-code")
	fixture.server.Fail(apitest.PathCodeLogin, apitest.Fault{Status: http.StatusUnauthorized, Body: "Not authorized."})
	fixture.mustFail("URnetwork didn't accept that auth code. Get a new one at https://", "login")
}

func TestOnlySavedSignInsNeedAHomeFolder(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("the folder is chosen differently on Windows")
	}
	test.Setenv("HOME", "")
	test.Setenv("XDG_CONFIG_HOME", "")
	fixture := newFixture(test)
	fixture.app.Store = credentials.NewStore(settings.DefaultDirectory())
	fixture.mustRun("--help")
	fixture.mustRun("locations")
	fixture.mustFail("Couldn't find your home folder", "proxy", "list")
	fixture.app.Stdin = strings.NewReader("the-code")
	fixture.mustFail("Couldn't find your home folder", "login")
	if len(fixture.server.Requests(apitest.PathCodeLogin)) != 0 {
		test.Error("login used up the auth code before it knew where to save the sign-in")
	}
	fixture.server.Accept("urn_environment")
	fixture.app.EnvironmentToken = "urn_environment"
	fixture.mustRun("proxy", "list")
}

func TestLoginFailuresKeepTheOldSignIn(test *testing.T) {
	for input, want := range map[string]string{
		"":          "no auth code to sign in with",
		"bad-code":  "Couldn't sign in: This auth code is incomplete.",
		"urn_wrong": "didn't accept that API key",
	} {
		fixture := newSignedInFixture(test)
		before := fixture.savedToken()
		fixture.app.Stdin = strings.NewReader(input)
		fixture.mustFail(want, "login")
		if fixture.savedToken() != before {
			test.Errorf("login with %q replaced the saved sign-in", input)
		}
	}
}

func TestLoginWithAPIKey(test *testing.T) {
	fixture := newFixture(test)
	fixture.server.Accept("urn_key")
	fixture.app.Stdin = strings.NewReader("urn_key\n")
	fixture.mustRun("login")
	if fixture.savedToken() != "urn_key" {
		test.Error("the key wasn't saved")
	}
	if len(fixture.server.Requests(apitest.PathCodeLogin)) != 0 {
		test.Error("the key was sent as an auth code")
	}
}

func TestLogout(test *testing.T) {
	fixture := newSignedInFixture(test)
	if _, stderr := fixture.mustRun("logout"); !strings.Contains(stderr, "Signed out") {
		test.Errorf("stderr = %q", stderr)
	}
	if _, stderr := fixture.mustRun("logout"); !strings.Contains(stderr, "weren't signed in") {
		test.Errorf("stderr = %q", stderr)
	}
	fixture.mustFail("You're not signed in. Run `ur login` first.", "proxy", "list")
	fixture.app.EnvironmentToken = "urn_environment"
	if _, stderr := fixture.mustRun("logout"); !strings.Contains(stderr, "UR_TOKEN is still set") {
		test.Errorf("stderr = %q, want a warning about UR_TOKEN", stderr)
	}
}

func TestOldSignInIsRenewed(test *testing.T) {
	fixture := newFixture(test)
	old := apitest.Token(time.Now().Add(5 * day))
	renewed := apitest.Token(time.Now().Add(30 * day))
	fixture.saveToken(old)
	fixture.server.RenewWith(old, renewed)
	fixture.mustRun("proxy", "list")
	if fixture.savedToken() != renewed {
		test.Error("the renewed sign-in wasn't saved")
	}
	fixture.mustRun("proxy", "list")
	if renewals := len(fixture.server.Requests(apitest.PathRenew)); renewals != 1 {
		test.Errorf("renewed %d times, want once", renewals)
	}
	for _, request := range fixture.server.Requests(apitest.PathListProxies) {
		if request.Header.Get("Authorization") != "Bearer "+renewed {
			test.Error("a request used the old sign-in after it was renewed")
		}
	}
}

func TestRenewalKeepsANewerChoice(test *testing.T) {
	old := apitest.Token(time.Now().Add(5 * day))
	renewed := apitest.Token(time.Now().Add(30 * day))
	other := apitest.TokenFor("other-network", time.Now().Add(30*day))
	cases := map[string]struct {
		change    func(*credentials.Store) error
		want      string
		wantError error
	}{
		"signed in to another account": {
			change: func(store *credentials.Store) error {
				token, err := credentials.ParseToken(other)
				return errors.Join(err, store.Save(context.Background(), token))
			},
			want: other,
		},
		"signed out": {
			change: func(store *credentials.Store) error {
				_, err := store.Delete(context.Background())
				return err
			},
			wantError: credentials.ErrNotSignedIn,
		},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test)
			fixture.saveToken(old)
			fixture.server.RenewWith(old, renewed)
			// The user acts while the renewal is on its way.
			fixture.server.Before(apitest.PathRenew, func() {
				if err := testCase.change(fixture.store); err != nil {
					test.Error(err)
				}
			})
			fixture.mustRun("proxy", "list")
			token, err := fixture.store.Load()
			if token.Secret != testCase.want || !errors.Is(err, testCase.wantError) {
				test.Errorf("the saved sign-in is %q, %v, so the renewal undid what the user did", token.Secret, err)
			}
		})
	}
}

func TestFailedRenewal(test *testing.T) {
	outage := apitest.Fault{Status: http.StatusInternalServerError, Body: "Internal."}
	test.Run("while the old sign-in works", func(test *testing.T) {
		fixture := newFixture(test)
		fixture.saveToken(apitest.Token(time.Now().Add(5 * day)))
		fixture.server.Fail(apitest.PathRenew, outage)
		if _, stderr := fixture.mustRun("proxy", "list"); !strings.Contains(stderr, "Warning: couldn't renew your sign-in") {
			test.Errorf("stderr = %q, want a warning", stderr)
		}
	})
	test.Run("after it expired", func(test *testing.T) {
		fixture := newFixture(test)
		fixture.saveToken(apitest.Token(time.Now().Add(-day)))
		fixture.server.Fail(apitest.PathRenew, outage)
		fixture.mustFail("Your sign-in has expired and couldn't be renewed", "proxy", "list")
	})
	test.Run("when it is rejected", func(test *testing.T) {
		fixture := newFixture(test)
		fixture.saveToken(apitest.Token(time.Now().Add(-day)))
		fixture.server.Fail(apitest.PathRenew, apitest.Fault{Status: http.StatusUnauthorized, Body: "Not authorized."})
		fixture.mustFail("Your sign-in no longer works. Run `ur login`", "proxy", "list")
	})
}

func TestEnvironmentTokenWins(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.server.Accept("urn_environment")
	fixture.app.EnvironmentToken = "urn_environment"
	fixture.mustRun("proxy", "list")
	if got := fixture.server.Requests(apitest.PathListProxies)[0].Header.Get("Authorization"); got != "Bearer urn_environment" {
		test.Errorf("Authorization = %q", got)
	}
	fixture.app.EnvironmentToken = "urn_wrong"
	fixture.mustFail("didn't accept the token in UR_TOKEN", "proxy", "list")
}

func TestAccount(test *testing.T) {
	const gibibyte = int64(1) << 30
	const tebibyte = 1024 * gibibyte
	for name, account := range map[string]struct {
		plan                  string
		total, left, reserved int64
		want                  string
	}{
		"a founder with connections open": {
			"Pro (Founder)", 30 * tebibyte, 28*tebibyte + 512*gibibyte, 256 * gibibyte,
			"Plan       Pro (Founder)\nData used  1.25 TiB of 30.00 TiB\nData left  28.50 TiB\nReserved   256.00 GiB for open connections\n",
		},
		"nothing used": {
			"Free", gibibyte, gibibyte, 0,
			"Plan       Free\nData used  0 B of 1.00 GiB\nData left  1.00 GiB\n",
		},
		"nothing left": {
			"Free", gibibyte, 0, 0,
			"Plan       Free\nData used  1.00 GiB of 1.00 GiB\nData left  0 B\n",
		},
		"amounts that don't add up yet": {
			"Pro", 100, 95, 10,
			"Plan       Pro\nData used  0 B of 100 B\nData left  95 B\nReserved   10 B for open connections\n",
		},
		"an amount that rounds up to the next unit": {
			"Pro", tebibyte, tebibyte - 1, 0,
			"Plan       Pro\nData used  1 B of 1.00 TiB\nData left  1.00 TiB\n",
		},
		"a plan without a name": {
			"", 3 << 20, 1 << 10, 0,
			"Plan       unknown\nData used  3.00 MiB of 3.00 MiB\nData left  1.00 KiB\n",
		},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newSignedInFixture(test)
			fixture.server.SetBalance(account.plan, account.total, account.left, account.reserved)
			if stdout, stderr := fixture.mustRun("account"); stdout != account.want || stderr != "" {
				test.Errorf("got:\n%s\nwant:\n%s\nstderr: %s", stdout, account.want, stderr)
			}
		})
	}
}

func TestAccountJSON(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.server.SetBalance("Pro (Founder)", 1000, 600, 100)
	stdout, _ := fixture.mustRun("stats", "--json")
	var account map[string]any
	if err := json.Unmarshal([]byte(stdout), &account); err != nil {
		test.Fatal(err)
	}
	want := map[string]any{
		"plan": "Pro (Founder)", "data_total_bytes": 1000.0, "data_used_bytes": 300.0,
		"data_left_bytes": 600.0, "data_reserved_bytes": 100.0,
	}
	if !maps.Equal(account, want) {
		test.Errorf("account = %v, want %v", account, want)
	}
}

func TestAccountProblems(test *testing.T) {
	newFixture(test).mustFail("You're not signed in. Run `ur login` first.", "account")

	fixture := newSignedInFixture(test)
	fixture.server.Fail(apitest.PathBalance, apitest.Fault{
		Status: http.StatusOK, Body: `{"plan_label":"Pro","start_balance_byte_count":5,"open_transfer_byte_count":0}`,
	})
	fixture.mustFail("URnetwork's answer doesn't say how much data you have.", "account")
}

func TestLocations(test *testing.T) {
	fixture := newFixture(test)
	stdout, _ := fixture.mustRun("locations")
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if !strings.HasPrefix(lines[0], "LOCATION") || !strings.HasPrefix(lines[1], "Brazil") || strings.Contains(stdout, "Munich") {
		test.Errorf("want the countries in order, got:\n%s", stdout)
	}
	stdout, _ = fixture.mustRun("locations", "new", "york")
	if want := "LOCATION                           TYPE    CODE  PROVIDERS  STABLE\n" +
		"New York, United States            region  US    84         yes\n" +
		"New York, New York, United States  city    US    51         yes\n"; stdout != want {
		test.Errorf("got:\n%s\nwant:\n%s", stdout, want)
	}
	fixture.mustFail(`URnetwork has nowhere called "zzzz" right now.`, "locations", "zzzz")
	// Two places with one name have to look different, and so that ur understands it.
	stdout, _ = fixture.mustRun("locations", "georgia")
	for _, want := range []string{"\nGeorgia, GE ", "\nGeorgia, United States "} {
		if !strings.Contains(stdout, want) {
			test.Errorf("got:\n%s\nwant %q in it", stdout, want)
		}
	}
	fixture.mustFail(`URnetwork has nowhere called "zzzz" right now.`, "locations", "zzzz", "--json")

	stdout, _ = fixture.mustRun("location", "munich", "--json")
	var found struct {
		Locations []map[string]any `json:"locations"`
	}
	if err := json.Unmarshal([]byte(stdout), &found); err != nil {
		test.Fatal(err)
	}
	places := found.Locations
	if len(places) != 1 || places[0]["label"] != "Munich, Bavaria, Germany" || places[0]["stable"] != false {
		test.Errorf("places = %v", places)
	}
}

func TestNoCountries(test *testing.T) {
	fixture := newFixture(test)
	nothing := apitest.Fault{Status: http.StatusOK, Body: `{"locations":[]}`}
	fixture.server.Fail(apitest.PathCountries, nothing, nothing)
	fixture.mustFail("URnetwork lists no countries right now.", "locations")
	fixture.mustFail("URnetwork lists no countries right now.", "locations", "--json")
}

func TestCreateListAndURL(test *testing.T) {
	fixture := newSignedInFixture(test)
	created, stderr := fixture.mustRun("proxy", "create", "new", "york")
	if want := "Created \"new-york\". Location: New York, United States.\n"; stderr != want {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}
	record := fixture.server.Proxies()[0]
	socksURL := "socks5h://" + record.Access.Token + ":x@connect.proxy.example:1080"
	if want := "HTTP   " + record.Access.HTTPSURL + "\nSOCKS  " + socksURL + "\n"; created != want {
		test.Errorf("create printed:\n%s\nwant:\n%s", created, want)
	}
	if printed, _ := fixture.mustRun("proxy", "url", "New-York"); printed != created {
		test.Errorf("url printed:\n%s\nwant what create printed:\n%s", printed, created)
	}
	if printed, _ := fixture.mustRun("proxy", "url", "new-york", "--http"); printed != record.Access.HTTPSURL+"\n" {
		test.Errorf("url --http printed %q", printed)
	}
	if printed, _ := fixture.mustRun("proxy", "url", "new-york", "--socks"); printed != socksURL+"\n" {
		test.Errorf("url --socks printed %q", printed)
	}

	fixture.mustRun("proxy", "create", "new york")
	fixture.mustRun("proxy", "create", "best", "--name", "Work laptop")
	listed, _ := fixture.mustRun("proxy", "list")
	for _, want := range []string{
		"NAME         LOCATION                 CREATED\n",
		"new-york     New York, United States  ", "new-york-2   New York, United States  ", "Work laptop  Best available           ",
	} {
		if !strings.Contains(listed, want) {
			test.Errorf("list lacks %q:\n%s", want, listed)
		}
	}
	if strings.Contains(strings.ToLower(listed), strings.ToLower(record.Access.Token)) {
		test.Error("list shows a proxy's token")
	}
}

func TestProxyJSON(test *testing.T) {
	fixture := newSignedInFixture(test)
	if stdout, _ := fixture.mustRun("proxy", "list", "--json"); stdout != "{\n  \"proxies\": []\n}\n" {
		test.Errorf("no proxies as JSON = %q, want an empty list", stdout)
	}
	var created, shown map[string]any
	stdout, _ := fixture.mustRun("proxy", "create", "germany", "--json")
	if err := json.Unmarshal([]byte(stdout), &created); err != nil {
		test.Fatal(err)
	}
	record := fixture.server.Proxies()[0]
	for field, want := range map[string]string{
		"id": record.ClientID, "name": "germany", "location": "Germany", "http_url": record.Access.HTTPSURL,
		"socks_url": "socks5h://" + record.Access.Token + ":x@connect.proxy.example:1080",
	} {
		if created[field] != want {
			test.Errorf("created %s = %v, want %q", field, created[field], want)
		}
	}
	stdout, _ = fixture.mustRun("proxy", "url", "germany", "--json")
	if err := json.Unmarshal([]byte(stdout), &shown); err != nil {
		test.Fatal(err)
	}
	if want := record.CreateTime.UTC().Format(time.RFC3339); shown["created"] != want {
		test.Errorf("shown = %v, want that the proxy was created at %s", shown, want)
	}
	delete(shown, "created") // URnetwork doesn't send it when it creates a proxy
	if !maps.Equal(shown, created) {
		test.Errorf("shown = %v, want what create printed: %v", shown, created)
	}
	stdout, _ = fixture.mustRun("proxy", "list", "--json")
	if strings.Contains(stdout, "_url") || !strings.Contains(stdout, record.ClientID) {
		test.Errorf("list as JSON = %s, want the ID and no URLs", stdout)
	}
}

func TestResidentialOnlyIsShownWhereverAProxyIs(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.mustRun("proxy", "create", "germany")
	created, stderr := fixture.mustRun("proxy", "create", "germany", "--residential", "--json")
	if want := "Created \"germany-2\". Location: Germany, residential only.\n"; stderr != want {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(created, `"residential_only": true`) {
		test.Errorf("create as JSON = %s, want that it is residential only", created)
	}
	var classes []bool
	for _, request := range fixture.server.Requests(apitest.PathCreateProxy) {
		classes = append(classes, strings.Contains(request.Body, `"exit_class":"residential"`))
	}
	if want := []bool{false, true}; !slices.Equal(classes, want) {
		test.Errorf("asked URnetwork for residential exits: %v, want %v", classes, want)
	}

	listed, _ := fixture.mustRun("proxy", "list")
	for _, want := range []string{"germany    Germany                    ", "germany-2  Germany, residential only  "} {
		if !strings.Contains(listed, want) {
			test.Errorf("list lacks %q:\n%s", want, listed)
		}
	}
	// Nobody knows about a proxy that another app made.
	fixture.server.AddProxy("another", "", time.Now())
	listed, _ = fixture.mustRun("proxy", "list", "--json")
	var decoded struct {
		Proxies []map[string]any `json:"proxies"`
	}
	if err := json.Unmarshal([]byte(listed), &decoded); err != nil {
		test.Fatal(err)
	}
	marks := map[any]any{}
	for _, shown := range decoded.Proxies {
		marks[shown["name"]] = shown["residential_only"]
	}
	if want := map[any]any{"germany": false, "germany-2": true, "another": nil}; !maps.Equal(marks, want) {
		test.Errorf("list as JSON says who is residential only: %v, want %v", marks, want)
	}

	fixture.app.Interactive = true
	fixture.prompter.pick = "germany-2 (Germany, residential only)"
	fixture.mustRun("proxy", "url")
	if want := "|germany-2 (Germany, residential only)|"; !strings.Contains(fixture.prompter.asked[0], want) {
		test.Errorf("asked %q, want a choice of %q", fixture.prompter.asked[0], want)
	}
}

func TestCreateProblems(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.server.AddProxy("Taken", "", time.Now())
	fixture.mustFail("Say where the proxy should be", "proxy", "create")
	fixture.mustFail(`"georgia" is more than one place. Choose one of "Georgia, GE" or "Georgia, United States".`, "proxy", "create", "georgia")
	fixture.mustFail(`Did you mean "Germany"`, "proxy", "create", "germny")
	fixture.mustFail(`You already have a proxy called "taken".`, "proxy", "create", "germany", "--name", "taken")
	fixture.mustFail("You already have a proxy called", "proxy", "create", "germany", "--name", fixture.server.Proxies()[0].ClientID)
	fixture.mustFail("The name is empty.", "proxy", "create", "germany", "--name", " ")
	fixture.mustFail("The name is longer than 256 characters.", "proxy", "create", "germany", "--name", strings.Repeat("a", 257))
	fixture.mustFail("can't be shown", "proxy", "create", "germany", "--name", "a\x1bb")
	// Spaces around a name aren't part of it, so this one is only taken.
	longest := strings.Repeat("a", api.MaximumProxyNameLength)
	fixture.server.AddProxy(longest, "", time.Now())
	fixture.mustFail("You already have a proxy called", "proxy", "create", "germany", "--name", "  "+longest+"  ")
	if attempts := len(fixture.server.Requests(apitest.PathCreateProxy)); attempts != 0 {
		test.Errorf("%d of these reached URnetwork, want none", attempts)
	}

	fixture.server.Fail(apitest.PathCreateProxy, apitest.Fault{Status: http.StatusInternalServerError, Body: "Internal."})
	fixture.mustFail(
		"It isn't clear whether the proxy \"germany\" was created: URnetwork answered with an error (HTTP 500): Internal. Check with `ur proxy list`.",
		"proxy", "create", "germany",
	)
	limit := "Your plan's limit of 1 active proxy is reached."
	fixture.server.Refuse(apitest.PathCreateProxy, limit)
	fixture.mustFail("Error: Couldn't create \"germany\": "+limit+"\n", "proxy", "create", "germany")
}

func TestHostedProxiesNeedPro(test *testing.T) {
	fixture := newSignedInFixture(test)
	refusal := apitest.Fault{Refusal: "Hosted proxies are part of Pro. Get Pro at ur.io.", Reason: "proxy_pro_required"}
	fixture.server.Fail(apitest.PathCreateProxy, refusal)
	const explanation = "Error: Hosted proxies are part of URnetwork's Pro plan, which your account doesn't have. " +
		"Use `ur mux` instead, which runs a proxy on this computer and works with every plan.\n"
	fixture.mustFail(explanation, "proxy", "create", "germany")
}

func TestCreatePicksFromLists(test *testing.T) {
	cases := map[string]struct {
		arguments []string
		pick      string
		asked     string
		location  string
	}{
		"any country":    {pick: "Germany", asked: "Where should the proxy be? Best available|Brazil|Georgia|Germany|", location: "ur: Germany"},
		"best available": {pick: "Best available", asked: "Where should the proxy be?", location: "ur: Best available"},
		"two Georgias": {
			arguments: []string{"georgia"}, pick: "Georgia, United States",
			asked: "Which georgia? Georgia, GE|Georgia, United States", location: "ur: Georgia, United States",
		},
		"typing mistake": {
			arguments: []string{"germny"}, pick: "Germany",
			asked: "Did you mean one of these? Germany|", location: "ur: Germany",
		},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			fixture := newSignedInFixture(test)
			fixture.app.Interactive = true
			fixture.prompter.pick = testCase.pick
			fixture.mustRun(append([]string{"proxy", "create"}, testCase.arguments...)...)
			if len(fixture.prompter.asked) != 1 || !strings.HasPrefix(fixture.prompter.asked[0], testCase.asked) {
				test.Errorf("asked %q, want %q", fixture.prompter.asked, testCase.asked)
			}
			if got := fixture.server.Proxies()[0].Note; got != testCase.location {
				test.Errorf("stored location = %q, want %q", got, testCase.location)
			}
		})
	}
}

func TestListShowsIDsOnlyWhenNamesClash(test *testing.T) {
	fixture := newSignedInFixture(test)
	if _, stderr := fixture.mustRun("proxy", "ls"); !strings.Contains(stderr, "You have no proxies. Make one with `ur proxy create`.") {
		test.Errorf("stderr = %q", stderr)
	}
	first := fixture.server.AddProxy("web", "", time.Date(2026, 3, 2, 12, 0, 0, 0, time.Local))
	if stdout, _ := fixture.mustRun("proxy", "ls"); stdout != "NAME  LOCATION  CREATED\nweb   unknown   2 Mar 2026\n" {
		test.Errorf("list = %q", stdout)
	}
	second := fixture.server.AddProxy("web", "", time.Date(2026, 3, 3, 12, 0, 0, 0, time.Local))
	stdout, _ := fixture.mustRun("proxy", "ls")
	if !strings.Contains(stdout, first.ClientID) || !strings.Contains(stdout, second.ClientID) {
		test.Errorf("list doesn't tell the proxies apart:\n%s", stdout)
	}
	fixture.mustFail("2 proxies fit \"web\". Use an ID instead: "+first.ClientID+", "+second.ClientID, "proxy", "url", "web")
	fixture.mustRun("proxy", "url", second.ClientID)
}

func TestURLProblems(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.mustFail("You have no proxies.", "proxy", "url")
	fixture.server.WithoutSOCKS()
	fixture.mustRun("proxy", "create", "germany")
	fixture.mustFail("Say which proxy you mean.", "proxy", "url")
	fixture.mustFail(`You have no proxy called "france".`, "proxy", "url", "france")
	fixture.mustFail("SOCKS needs a plan that includes it.", "proxy", "url", "germany", "--socks")
	unreachable := apitest.Fault{Status: http.StatusOK, Body: `{"clients":[{"client_id":"one","device_name":"web"}]}`}
	fixture.server.Fail(apitest.PathListProxies, unreachable, unreachable)
	fixture.mustFail(`URnetwork gave no HTTP URL for "web".`, "proxy", "url", "web")
	fixture.mustFail(`URnetwork gave no HTTP URL for "web".`, "proxy", "url", "web", "--json")
	fixture.mustFail("can't use --http and --socks at the same time.", "proxy", "url", "germany", "--socks", "--http")
	if stdout, _ := fixture.mustRun("proxy", "url", "germany"); !strings.Contains(stdout, "SOCKS  not included in your plan\n") {
		test.Errorf("url printed %q", stdout)
	}
	fixture.app.Interactive = true
	fixture.prompter.pick = "germany (Germany)"
	if stdout, _ := fixture.mustRun("proxy", "url", "--http"); !strings.HasPrefix(stdout, "https://") {
		test.Errorf("url after picking printed %q", stdout)
	}
}

func TestRemove(test *testing.T) {
	addThree := func(fixture *fixture) {
		for _, name := range []string{"one", "two", "three"} {
			fixture.server.AddProxy(name, "ur: Germany", time.Now())
		}
	}
	expect := func(test *testing.T, fixture *fixture, want ...string) {
		test.Helper()
		if got := fixture.proxyNames(); !slices.Equal(got, want) {
			test.Errorf("proxies left = %q, want %q", got, want)
		}
	}
	test.Run("by name in a script", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		fixture.mustFail("Add --yes", "proxy", "remove", "one")
		fixture.mustFail("Say which proxies to remove.", "proxy", "remove", "--yes")
		fixture.mustFail(`You have no proxy called "four".`, "proxy", "remove", "one", "four", "--yes")
		expect(test, fixture, "one", "two", "three")
		if _, stderr := fixture.mustRun("proxy", "rm", "one", "ONE", "three", "-y"); stderr != "Removed \"one\".\nRemoved \"three\".\n" {
			test.Errorf("stderr = %q", stderr)
		}
		expect(test, fixture, "two")
	})
	test.Run("after confirming", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		fixture.app.Interactive = true
		if _, stderr, exitCode := fixture.run("proxy", "remove", "one"); exitCode != 130 || stderr != "Cancelled.\n" {
			test.Errorf("declining gave exit %d and %q", exitCode, stderr)
		}
		expect(test, fixture, "one", "two", "three")
		fixture.prompter.agree = true
		fixture.prompter.several = []string{"one (Germany)", "two (Germany)"}
		fixture.mustRun("proxy", "remove")
		expect(test, fixture, "three")
		if want := "Remove 2 proxies for good?"; fixture.prompter.asked[len(fixture.prompter.asked)-1] != want {
			test.Errorf("asked %q, want %q last", fixture.prompter.asked, want)
		}
	})
	test.Run("carries on after a refusal", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		fixture.server.Fail(apitest.PathRemoveProxy, apitest.Fault{Status: http.StatusOK, Body: `{"error":{"message":"No."}}`})
		_, stderr, exitCode := fixture.run("proxy", "remove", "one", "two", "--yes")
		if want := "Removed \"two\".\nError: Couldn't remove \"one\": No.\n"; exitCode != 1 || stderr != want {
			test.Errorf("exit %d, stderr = %q, want %q", exitCode, stderr, want)
		}
		expect(test, fixture, "one", "three")
	})
	test.Run("stops at a failure and says which", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		fixture.server.Fail(apitest.PathRemoveProxy, apitest.Fault{Status: http.StatusForbidden, Body: "Not allowed."})
		fixture.mustFail(`Couldn't remove "one": URnetwork answered with an error (HTTP 403): Not allowed.`,
			"proxy", "remove", "one", "two", "--yes")
		expect(test, fixture, "one", "two", "three")
	})
	test.Run("stops at a refusal that leaves doubt", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		fixture.server.Fail(apitest.PathRemoveProxy,
			apitest.Fault{Drop: true, AfterActing: true},
			apitest.Fault{Status: http.StatusOK, Body: `{"error":{"message":"No."}}`})
		fixture.mustFail(`It isn't clear whether the proxy "one" was removed: No.`, "proxy", "remove", "one", "two", "--yes")
		expect(test, fixture, "two", "three")
	})
	test.Run("stops when no answer comes", func(test *testing.T) {
		fixture := newSignedInFixture(test)
		addThree(fixture)
		lost := apitest.Fault{Drop: true, AfterActing: true}
		fixture.server.Fail(apitest.PathRemoveProxy, lost, lost, lost)
		fixture.mustFail(`It isn't clear whether the proxy "one" was removed`, "proxy", "remove", "one", "two", "--yes")
		expect(test, fixture, "two", "three")
	})
}

func TestPickersTellTwinsApart(test *testing.T) {
	fixture := newSignedInFixture(test)
	// The list has the oldest first, and the clock of Windows can give all three the same time.
	started := time.Now().Add(-time.Minute)
	var twins []string
	for index := range 2 {
		twins = append(twins, fixture.server.AddProxy("web", "", started.Add(time.Duration(index)*time.Second)).ClientID)
	}
	inGermany := fixture.server.AddProxy("web", "ur: Germany", started.Add(2*time.Second)).ClientID
	fixture.app.Interactive = true
	fixture.prompter.agree = true
	fixture.prompter.several = []string{"web (location unknown) " + twins[1]}
	fixture.mustRun("proxy", "remove")
	var left []string
	for _, record := range fixture.server.Proxies() {
		left = append(left, record.ClientID)
	}
	if want := []string{twins[0], inGermany}; !slices.Equal(left, want) {
		test.Errorf("the proxies left are %q, want the first twin and the one in Germany: %q", left, want)
	}
	if !strings.HasSuffix(fixture.prompter.asked[0], "|web (Germany)") {
		test.Errorf("asked %q, want no ID for a proxy that has no twin", fixture.prompter.asked[0])
	}
	if want := "Remove web (location unknown) " + twins[1] + " for good?"; fixture.prompter.asked[1] != want {
		test.Errorf("asked %q, want %q", fixture.prompter.asked[1], want)
	}
}

func TestUsageProblems(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.mustFail("`ur proxy` has no command called \"lisst\". Did you mean `ur proxy list`?", "proxy", "lisst")
	fixture.mustFail("Run `ur proxy list --help` to see the options.", "proxy", "list", "--nope")
	if stdout, _ := fixture.mustRun("proxy"); !strings.Contains(stdout, "create [location]") {
		test.Errorf("ur proxy printed:\n%s\nwant its help", stdout)
	}
	if stdout, _ := fixture.mustRun("__complete", "proxy", "url", ""); !strings.Contains(stdout, ":4\n") {
		test.Errorf("completing a proxy's name gave %q, want no file names", stdout)
	}
}
