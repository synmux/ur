package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/settings"
	"github.com/synmux/ur/internal/websites/websitetest"
)

const fetchingBest = "Connecting to URnetwork. Location: Best available, usually your own country.\nFetching site.example from Iceland.\n"

// newFetchFixture is signed in, and has a page at site.example.
func newFetchFixture(test *testing.T) (*linkedFixture, *websitetest.Network) {
	test.Helper()
	fixture := newLinkedFixture(test)
	fixture.app.FetchOptions = []fetch.Option{fetch.WithRootCAs(fixture.sites.RootCAs())}
	return fixture, fixture.sites
}

func respond(statusCode int, body string) http.HandlerFunc {
	return func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(statusCode)
		_, _ = io.WriteString(response, body)
	}
}

// cutShort sends the start of a page and then drops the connection.
func cutShort(response http.ResponseWriter, _ *http.Request) {
	response.Header().Set("Content-Length", "100")
	_, _ = io.WriteString(response, "part")
	_ = http.NewResponseController(response).Flush()
	panic(http.ErrAbortHandler)
}

func TestFetchFromPlaces(test *testing.T) {
	fixture, network := newFetchFixture(test)
	for index, wanted := range []struct {
		arguments   []string
		through     string
		residential bool
		stderr      string
	}{
		{nil, "Best available", false, fetchingBest},
		{[]string{"--location", "germany"}, "Germany", false,
			"Connecting to URnetwork. Location: Germany.\nFetching site.example.\n"},
		{[]string{"-l", "new york", "--residential"}, "New York, United States", true,
			"Connecting to URnetwork. Location: New York, United States, residential only.\nFetching site.example.\n"},
		{[]string{"--residential"}, "Best available", true,
			"Connecting to URnetwork. Location: Best available, usually your own country, residential only.\nFetching site.example from Iceland.\n"},
	} {
		var during []string
		var part apitest.Device
		network.AddSite("site.example", func(response http.ResponseWriter, _ *http.Request) {
			during = fixture.deviceNames()
			for _, device := range fixture.server.Devices() {
				if device.ParentID != "" {
					part = device
				}
			}
			_, _ = io.WriteString(response, "the page")
		})
		stdout, stderr := fixture.mustRun(append([]string{"fetch", "site.example"}, wanted.arguments...)...)
		if stdout != "the page" || stderr != wanted.stderr {
			test.Errorf("%q printed %q and %q, want the page and %q", wanted.arguments, stdout, stderr, wanted.stderr)
		}
		if !slices.Equal(during, []string{"ur fetch"}) {
			test.Errorf("during %q, the account has the devices %q", wanted.arguments, during)
		}
		fixture.expectDevices()
		opened := fixture.network(index + 1)
		devices := opened.Devices()
		if len(devices) != 1 || devices[0].Name != wanted.through || devices[0].IsResidentialOnly != wanted.residential || devices[0].Secret != part.Secret {
			test.Errorf("%q connected with %+v", wanted.arguments, devices)
		}
		if !opened.IsClosed() {
			test.Errorf("%q left its connection open", wanted.arguments)
		}
		if made := network.Connections(); len(made) != index+1 || made[index].User != wanted.through {
			test.Errorf("%q made the connections %+v", wanted.arguments, made)
		}
	}
	if made := fixture.proxyNames(); len(made) != 0 {
		test.Errorf("ur made the hosted proxies %q", made)
	}
}

func TestFetchesAtTheSameTime(test *testing.T) {
	fixture, network := newFetchFixture(test)
	const together = 3
	var arrived atomic.Int64
	allArrived := make(chan struct{})
	var during atomic.Value
	network.AddSite("site.example", func(response http.ResponseWriter, request *http.Request) {
		if arrived.Add(1) == together {
			close(allArrived)
		}
		select {
		case <-allArrived: // so that all of them are there at once
		case <-request.Context().Done(): // or the test would wait for one that failed
		}
		during.CompareAndSwap(nil, fixture.deviceNames())
		_, _ = io.WriteString(response, "the page")
	})
	ctx, cancel := context.WithTimeout(test.Context(), time.Minute)
	defer cancel()
	var fetches sync.WaitGroup
	for range together {
		app := *fixture.app
		var stdout, stderr strings.Builder
		app.Stdout, app.Stderr = &stdout, &stderr
		fetches.Go(func() {
			if exitCode := app.Run(ctx, []string{"fetch", "site.example"}); exitCode != 0 || stdout.String() != "the page" {
				test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout.String(), stderr.String())
			}
		})
	}
	fetches.Wait()
	if names, want := during.Load(), []string{"ur fetch", "ur fetch 2", "ur fetch 3"}; !slices.Equal(names.([]string), want) {
		test.Errorf("the account had the devices %q, want %q", names, want)
	}
	fixture.expectDevices()
}

func TestFetchThatCannotRemoveItsDevice(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	stdout, stderr := fixture.mustRun("fetch", "site.example")
	want := fetchingBest + "Warning: couldn't remove `ur fetch` from your devices, so the next `ur fetch` on this computer does that, " +
		"or URnetwork after about 30 days: Not today.\n"
	if stdout != "the page" || stderr != want {
		test.Errorf("stdout = %q, stderr = %q, want %q", stdout, stderr, want)
	}
	fixture.expectDevices("ur fetch")
	left := fixture.server.Devices()[0].ClientID

	if _, stderr := fixture.mustRun("fetch", "site.example"); stderr != fetchingBest {
		test.Errorf("stderr = %q", stderr)
	}
	fixture.expectDevices()
	if removals := fixture.server.Requests(apitest.PathRemoveDevice); len(removals) != 3 || !strings.Contains(removals[1].Body, left) {
		test.Errorf("the removals are %+v, want the second one to be of %s", removals, left)
	}
}

func TestFetchRemembersEveryDeviceThatIsLeft(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	refusal := apitest.Fault{Refusal: "Not today."}
	for _, step := range []struct {
		faults []apitest.Fault
		left   []string
	}{
		{[]apitest.Fault{refusal}, []string{"ur fetch"}},
		{[]apitest.Fault{refusal, refusal}, []string{"ur fetch", "ur fetch"}},
		{[]apitest.Fault{refusal}, []string{"ur fetch"}}, // the first one, because the others could be removed
		{nil, nil},
	} {
		fixture.server.Fail(apitest.PathRemoveDevice, step.faults...)
		if stdout, _ := fixture.mustRun("fetch", "site.example"); stdout != "the page" {
			test.Errorf("stdout = %q, want the page", stdout)
		}
		fixture.expectDevices(step.left...)
	}
	if left, err := filepath.Glob(filepath.Join(fixture.settingsPath(), "*.device")); err != nil || len(left) != 0 {
		test.Errorf("ur left %q, %v", left, err)
	}
}

// Two at once are rare, so nobody should have to do that again to get rid of a device.
func TestFetchRemovesWhatEveryNumberLeft(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	refusal := apitest.Fault{Refusal: "Not today."}
	var left []string
	for number := range 2 {
		fixture.server.Fail(apitest.PathRemoveDevice, slices.Repeat([]apitest.Fault{refusal}, number+1)...)
		fixture.mustRun("fetch", "site.example")
		record := filepath.Join(fixture.settingsPath(), "fetch-1.device")
		contents, err := os.ReadFile(record)
		if err != nil {
			test.Fatal(err)
		}
		left = append(left, string(contents))
	}
	first, both := left[0], left[1]
	second := strings.TrimPrefix(both, first)
	write := func(name, contents string) {
		if err := os.WriteFile(filepath.Join(fixture.settingsPath(), name), []byte(contents), 0o600); err != nil {
			test.Fatal(err)
		}
	}
	write("fetch-1.device", first)
	write("fetch-12.device", second)
	write("fetch-3.device", "not an ID")
	others := []string{"fetch-x.device", "fetch-2.device.old", "mux-2.device"}
	for _, name := range others {
		write(name, second)
	}

	if _, stderr := fixture.mustRun("fetch", "site.example"); stderr != fetchingBest {
		test.Errorf("stderr = %q", stderr)
	}
	fixture.expectDevices()
	for _, name := range others {
		if err := os.Remove(filepath.Join(fixture.settingsPath(), name)); err != nil {
			test.Errorf("ur touched a file that isn't its own: %v", err)
		}
	}
	if left, err := filepath.Glob(filepath.Join(fixture.settingsPath(), "*.device*")); err != nil || len(left) != 0 {
		test.Errorf("ur left %q, %v", left, err)
	}
}

func TestFetchLeavesTheDeviceOfARunningOneAlone(test *testing.T) {
	fixture, network := newFetchFixture(test)
	var during []string
	network.AddSite("outer.example", func(response http.ResponseWriter, _ *http.Request) {
		app := *fixture.app
		app.Stdout, app.Stderr = io.Discard, io.Discard
		app.Run(test.Context(), []string{"fetch", "site.example"})
		during = fixture.deviceNames()
		_, _ = io.WriteString(response, "the page")
	})
	fixture.mustRun("fetch", "outer.example")
	if !slices.Equal(during, []string{"ur fetch"}) {
		test.Errorf("after the second one, the account has the devices %q", during)
	}
	fixture.expectDevices()
}

func TestFetchWithoutASettingsFolderCannotPromiseToCleanUp(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	inTheWay := filepath.Join(test.TempDir(), "file")
	if err := os.WriteFile(inTheWay, nil, 0o600); err != nil {
		test.Fatal(err)
	}
	fixture.app.EnvironmentToken = fixture.savedToken()
	fixture.app.Settings = settings.NewDirectory(filepath.Join(inTheWay, "ur"))
	fixture.server.Fail(apitest.PathRemoveDevice, apitest.Fault{Refusal: "Not today."})
	want := fetchingBest + "Warning: couldn't remove `ur fetch` from your devices, so URnetwork does that after about 30 days: Not today.\n"
	if _, stderr := fixture.mustRun("fetch", "site.example"); stderr != want {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestFetchWithNobodyThere(test *testing.T) {
	const tryAgain = ". Try again in a minute, or choose another place."
	for _, trouble := range []struct {
		problem error
		want    string
	}{
		{nil, "Nobody shares a connection there at the moment" + tryAgain},
		{exit.ErrNoHomes, "Nobody shares a home or mobile connection there at the moment" + tryAgain},
		{exit.ErrNoAnswer, "The people who share a connection there don't answer" + tryAgain},
		{exit.ErrTooOften, "URnetwork limits how often this computer can connect. Try again in a minute."},
		{exit.ErrCutOff, "There is no way to URnetwork at the moment. Check your Internet connection."},
		{exit.ErrNoData, "Your account has no data left. Run `ur account` to see how much it has."},
		{exit.ErrNeedsPro, "Using only home and mobile connections needs URnetwork's Pro plan."},
	} {
		fixture, network := newFetchFixture(test)
		fixture.isEmpty, fixture.trouble = true, trouble.problem
		var minutes atomic.Int64
		fixture.app.Now = func() time.Time { return time.Now().Add(time.Duration(minutes.Add(1)) * time.Minute) }
		fixture.mustFail(trouble.want, "fetch", "site.example")
		fixture.expectDevices()
		if made := network.Connections(); len(made) != 0 {
			test.Errorf("with %v, ur made the connections %+v", trouble.problem, made)
		}
	}
}

func TestFetchThatCannotConnect(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.server.Fail(apitest.PathCreateDevice, apitest.Fault{Refusal: "You're using all 2 of your devices."})
	fixture.mustFail("Couldn't add `ur fetch` to your devices: You're using all 2 of your devices.", "fetch", "site.example")
	fixture.app.OpenNetwork = func(context.Context, string, string) (exit.Network, error) { return nil, errors.New("no luck") }
	fixture.mustFail("No luck.", "fetch", "site.example")
	fixture.expectDevices()
}

func TestFetchWithoutASettingsFolder(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("the folder is chosen differently on Windows")
	}
	test.Setenv("HOME", "")
	test.Setenv("XDG_CONFIG_HOME", "")
	fixture, _ := newFetchFixture(test)
	fixture.app.Settings = settings.DefaultDirectory()
	fixture.server.Accept("urn_environment")
	fixture.app.EnvironmentToken = "urn_environment"
	if stdout, _ := fixture.mustRun("fetch", "site.example"); stdout != "the page" {
		test.Errorf("stdout = %q", stdout)
	}
	fixture.expectDevices()
}

func TestFetchToAFile(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("missing.example", respond(http.StatusNotFound, "no such page"))
	network.AddSite("cut.example", cutShort)
	folder := test.TempDir()
	path := filepath.Join(folder, "page.html")

	fixture.mustFail("The website at missing.example answered with HTTP 404 (Not Found), so nothing was saved to "+path+".", "fetch", "missing.example", "--out", path)
	fixture.mustFail("The connection to cut.example ended before the page was complete.", "fetch", "http://cut.example", "--out", path)
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		test.Errorf("failed fetches left %v, %v", entries, err)
	}

	if err := os.WriteFile(path, []byte("a longer page from before"), 0o600); err != nil {
		test.Fatal(err)
	}
	fixture.mustFail("answered with HTTP 404", "fetch", "missing.example", "--out", path)
	fixture.mustFail("ended before the page was complete", "fetch", "http://cut.example", "--out", path)
	expectFile(test, path, "a longer page from before")

	link := filepath.Join(folder, "link.html")
	if err := os.Symlink(path, link); err != nil {
		test.Skip("links can't be made here")
	}
	stdout, stderr := fixture.mustRun("fetch", "site.example", "-o", link)
	if want := fetchingBest + "Saved 8 B to " + link + ".\n"; stdout != "" || stderr != want {
		test.Errorf("stdout = %q, stderr = %q, want %q", stdout, stderr, want)
	}
	expectFile(test, path, "the page")
	if information, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && information.Mode().Perm() != 0o600) {
		test.Errorf("Stat = %v, %v, want the mode that the file had", information, err)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 2 {
		test.Errorf("the folder holds %v, %v, want the page and the link", entries, err)
	}
	if stdout, _ := fixture.mustRun("fetch", "site.example", "-o", "-"); stdout != "the page" {
		test.Errorf("--out - printed %q", stdout)
	}
}

func TestFetchToALinkWithoutAFile(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	folder := test.TempDir()
	for _, name := range []string{"deep/pages", "deep/other"} {
		if err := os.MkdirAll(filepath.Join(folder, name), 0o700); err != nil {
			test.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"direct.html":    filepath.Join(folder, "one.html"),
		"relative.html":  "deep/pages/two.html",
		"chain.html":     "deep/next.html",
		"deep/next.html": "pages/three.html",
		"shortcut":       "deep/pages",
		"through.html":   "shortcut/../other/four.html", // in deep, not here
		"lost.html":      "no-such-folder/five.html",
	} {
		if err := os.Symlink(target, filepath.Join(folder, link)); err != nil {
			test.Skip("links can't be made here")
		}
	}
	for link, file := range map[string]string{
		"direct.html": "one.html", "relative.html": "deep/pages/two.html", "chain.html": "deep/pages/three.html",
		"through.html": "deep/other/four.html", "shortcut/../six.html": "deep/six.html",
	} {
		// filepath.Join would work out the ".." itself.
		fixture.mustRun("fetch", "site.example", "-o", folder+"/"+link)
		expectFile(test, filepath.Join(folder, file), "the page")
	}
	for _, link := range []string{"direct.html", "relative.html", "chain.html", "deep/next.html", "through.html"} {
		if information, err := os.Lstat(filepath.Join(folder, link)); err != nil || information.Mode()&os.ModeSymlink == 0 {
			test.Errorf("%s is %v, %v, want a link", link, information, err)
		}
	}
	previous := "end.html"
	for number := range 40 { // the most that Linux follows
		link := fmt.Sprintf("link-%d.html", number)
		if err := os.Symlink(previous, filepath.Join(folder, link)); err != nil {
			test.Fatal(err)
		}
		previous = link
	}
	if _, err := os.Stat(filepath.Join(folder, previous)); errors.Is(err, os.ErrNotExist) { // other systems follow fewer
		fixture.mustRun("fetch", "site.example", "-o", filepath.Join(folder, previous))
		expectFile(test, filepath.Join(folder, "end.html"), "the page")
	}

	lost := filepath.Join(folder, "lost.html")
	fixture.mustFail("Couldn't save to "+lost+", because its folder doesn't exist.", "fetch", "site.example", "-o", lost)

	test.Chdir(folder)
	fixture.mustRun("fetch", "site.example", "-o", "plain.html")
	expectFile(test, filepath.Join(folder, "plain.html"), "the page")
}

func expectFile(test *testing.T, path, want string) {
	test.Helper()
	if contents, err := os.ReadFile(path); err != nil || string(contents) != want {
		test.Errorf("the file holds %q, %v, want %q", contents, err, want)
	}
}

func TestFetchFindsOutFirstThatAFileCannotBeWritten(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	folder := test.TempDir()
	fixture.mustFail("Couldn't save to "+folder+"/missing/page.html, because its folder doesn't exist.",
		"fetch", "site.example", "-o", folder+"/missing/page.html")
	fixture.mustFail("Couldn't save to "+folder+", because it's a folder. Add a file name to it.", "fetch", "site.example", "-o", folder)
	fixture.mustFail("--out is empty.", "fetch", "site.example", "--out", "")
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		path := filepath.Join(folder, "read-only.html")
		if err := os.WriteFile(path, []byte("keep"), 0o400); err != nil {
			test.Fatal(err)
		}
		fixture.mustFail("Couldn't save to "+path+": permission denied.", "fetch", "site.example", "-o", path)
		expectFile(test, path, "keep")
	}
	if added := len(fixture.server.Requests(apitest.PathCreateDevice)); added != 0 {
		test.Errorf("ur added %d devices before it checked the file", added)
	}
}

func TestFetchToADevice(test *testing.T) {
	if runtime.GOOS == "windows" {
		test.Skip("Windows has no /dev/null")
	}
	fixture, _ := newFetchFixture(test)
	if _, stderr := fixture.mustRun("fetch", "site.example", "-o", os.DevNull); !strings.HasSuffix(stderr, "Saved 8 B to /dev/null.\n") {
		test.Errorf("stderr = %q", stderr)
	}
	if information, err := os.Stat(os.DevNull); err != nil || information.Mode().IsRegular() {
		test.Fatalf("Stat = %v, %v, so the device was replaced", information, err)
	}
}

func TestFetchToATerminalByItsPath(test *testing.T) {
	const path = "/dev/ptmx" // makes a terminal whenever it is opened
	terminal, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		test.Skip("terminals can't be made here")
	}
	isTerminal := term.IsTerminal(int(terminal.Fd()))
	if err := terminal.Close(); err != nil || !isTerminal {
		test.Skip("terminals can't be made here")
	}
	fixture, network := newFetchFixture(test)
	network.AddSite("picture.example", respond(http.StatusOK, "\x89PNG\r\n\x1a\n\x00\x00"))
	if _, stderr := fixture.mustRun("fetch", "site.example", "-o", path); strings.Contains(stderr, "Saved") {
		test.Errorf("stderr = %q", stderr)
	}
	fixture.mustFail("The page isn't text, so ur doesn't show it in a terminal.", "fetch", "picture.example", "-o", path)
}

func TestFetchToAFileThatIsAlreadyOpen(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	path := filepath.Join(test.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte("earlier "), 0o600); err != nil {
		test.Fatal(err)
	}
	log, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	fixture.app.Stdout = log // as with `ur fetch site.example --out /dev/stdout >> log.txt`
	fixture.mustRun("fetch", "site.example", "--out", path)
	want := "earlier the page"
	// Such a path is what /dev/stdout leads to. Linux and macOS each have their own
	// way to open one.
	if descriptor := fmt.Sprintf("/dev/fd/%d", log.Fd()); runtime.GOOS != "windows" {
		fixture.mustRun("fetch", "site.example", "--out", descriptor)
		want += "the page"
	}
	expectFile(test, path, want)
	fixture.app.Stdout, fixture.app.Stderr = &fixture.stdout, log
	fixture.mustRun("fetch", "site.example", "--out", path)
	if contents, err := os.ReadFile(path); err != nil || !strings.HasPrefix(string(contents), want) || strings.Count(string(contents), "the page") != strings.Count(want, "the page")+1 {
		test.Errorf("the file holds %q, %v, want one more page after %q", contents, err, want)
	}
}

func TestFetchToATerminal(test *testing.T) {
	const binary = "\x89PNG\r\n\x1a\n\x00\x00"
	fixture, network := newFetchFixture(test)
	network.AddSite("codes.example", respond(http.StatusOK, "\x1b[2Jred\r\ntext"))
	network.AddSite("ending.example", respond(http.StatusOK, "a line\n\u202e"))
	network.AddSite("line.example", respond(http.StatusOK, "a line\n"))
	network.AddSite("empty.example", respond(http.StatusOK, ""))
	network.AddSite("picture.example", respond(http.StatusOK, binary))
	network.AddSite("bad-picture.example", respond(http.StatusInternalServerError, binary))
	network.AddSite("cut.example", cutShort)
	network.AddSite("cut-picture.example", func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(response, binary)
		_ = http.NewResponseController(response).Flush()
		panic(http.ErrAbortHandler)
	})
	for address, want := range map[string][2]string{ // in a pipe, and in a terminal
		"codes.example": {"\x1b[2Jred\r\ntext", "[2Jred\ntext\n"}, "line.example": {"a line\n", "a line\n"}, "ending.example": {"a line\n\u202e", "a line\n"}, "empty.example": {"", ""},
	} {
		for index, isTerminal := range []bool{false, true} {
			fixture.app.StdoutIsTerminal = isTerminal
			if stdout, _ := fixture.mustRun("fetch", address); stdout != want[index] {
				test.Errorf("%s in a terminal=%v printed %q, want %q", address, isTerminal, stdout, want[index])
			}
		}
	}
	fixture.mustFail("The page isn't text, so ur doesn't show it in a terminal. To save it, give --out the name of a file.", "fetch", "picture.example")
	fixture.mustFail("The website at bad-picture.example answered with HTTP 500 (Internal Server Error).\nThe page isn't text", "fetch", "bad-picture.example")
	fixture.mustFail("The connection to cut-picture.example ended before the page was complete.", "fetch", "http://cut-picture.example")
	if stdout, stderr, exitCode := fixture.run("fetch", "http://cut.example"); exitCode != 1 || stdout != "part\n" ||
		!strings.Contains(stderr, "ended before the page was complete") {
		test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout, stderr)
	}
	fixture.app.StdoutIsTerminal = false
	if stdout, _ := fixture.mustRun("fetch", "picture.example"); stdout != binary {
		test.Errorf("a picture in a pipe is %q", stdout)
	}
}

func TestFetchPrintsErrorPages(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("missing.example", respond(http.StatusNotFound, "no such page"))
	network.AddSite("odd.example", respond(599, ""))
	for address, want := range map[string][2]string{
		"missing.example": {"no such page", "Error: The website at missing.example answered with HTTP 404 (Not Found).\n"},
		"odd.example":     {"", "Error: The website at odd.example answered with HTTP 599.\n"},
	} {
		stdout, stderr, exitCode := fixture.run("fetch", address)
		if exitCode != 1 || stdout != want[0] || !strings.HasSuffix(stderr, want[1]) {
			test.Errorf("%s: exit %d, stdout = %q, stderr = %q, want %q", address, exitCode, stdout, stderr, want)
		}
	}
}

func TestFetchProblems(test *testing.T) {
	newFixture(test).mustFail("You're not signed in. Run `ur login` first.", "fetch", "site.example")

	fixture, _ := newFetchFixture(test)
	fixture.mustFail("Say what to fetch, such as `ur fetch example.com`.", "fetch")
	fixture.mustFail(`doesn't know what to do with "york". Put quotes around a place`, "fetch", "site.example", "--location", "new", "york")
	fixture.mustFail("--location is empty.", "fetch", "site.example", "--location", " ")
	fixture.mustFail("Ur can't fetch ftp: addresses, only https:// and http:// ones.", "fetch", "ftp://site.example")
	fixture.mustFail(`"192.168.1.1" is on this computer or your own network, which URnetwork can't reach.`, "fetch", "192.168.1.1/admin")
	fixture.mustFail(`"georgia" is more than one place.`, "fetch", "site.example", "--location", "georgia")
	if added := len(fixture.server.Requests(apitest.PathCreateDevice)); added != 0 {
		test.Errorf("commands that failed added %d devices", added)
	}
	fixture.mustFail(`There's nothing called "missing.example" on the Internet. Check the address.`, "fetch", "missing.example")
	fixture.expectDevices()
}

func TestCancelledFetch(test *testing.T) {
	fixture, network := newFetchFixture(test)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	network.AddSite("slow.example", func(response http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(response, "part")
		_ = http.NewResponseController(response).Flush()
		cancel()
		<-request.Context().Done()
	})
	folder := test.TempDir()
	exitCode := fixture.app.Run(ctx, []string{"fetch", "slow.example", "--out", filepath.Join(folder, "page.html")})
	if stderr := fixture.stderr.String(); exitCode != 130 || !strings.HasSuffix(stderr, "Cancelled.\n") {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		test.Errorf("a cancelled fetch left %v, %v", entries, err)
	}
	fixture.expectDevices()
}

func TestFetchCancelledWhileConnecting(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	fixture.isEmpty = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := fixture.app.OpenNetwork
	fixture.app.OpenNetwork = func(ctx context.Context, apiURL, version string) (exit.Network, error) {
		time.AfterFunc(10*time.Millisecond, cancel)
		return open(ctx, apiURL, version)
	}
	exitCode := fixture.app.Run(ctx, []string{"fetch", "site.example"})
	want := "Connecting to URnetwork. Location: Best available, usually your own country.\nCancelled.\n"
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != want {
		test.Errorf("exit %d, stderr = %q, want %q", exitCode, stderr, want)
	}
	fixture.expectDevices()
}

func TestOnlyFetchToAFileCompletesFileNames(test *testing.T) {
	const offersFiles, offersNoFiles = "\n:0\n", "\n:4\n"
	fixture := newFixture(test)
	for arguments, want := range map[string]string{
		"fetch --out ": offersFiles, "fetch ": offersNoFiles, "fetch --location ": offersNoFiles, "proxy url ": offersNoFiles,
	} {
		stdout, _ := fixture.mustRun(append([]string{"__complete"}, strings.Split(arguments, " ")...)...)
		if !strings.HasSuffix("\n"+stdout, want) {
			test.Errorf("completing `ur %s` gave %q, want it to end in %q", arguments, stdout, want)
		}
	}
}
