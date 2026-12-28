package cli_test

import (
	"context"
	"encoding/base64"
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
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/settings"
	"github.com/synmux/ur/internal/tunnel"
	"github.com/synmux/ur/internal/tunnel/tunneltest"
)

const fetchingBest = "Fetching site.example. Location: Best available, usually the United States.\n"

// newFetchFixture is signed in, and has a page at site.example.
func newFetchFixture(test *testing.T) (*fixture, *tunneltest.Network) {
	test.Helper()
	fixture := newSignedInFixture(test)
	network := tunneltest.New(test)
	fixture.app.TunnelOptions = []tunnel.Option{tunnel.WithRootCAs(network.RootCAs()), tunnel.WithDialContext(network.Dial)}
	fixture.app.FetchOptions = []fetch.Option{fetch.WithRootCAs(network.RootCAs())}
	network.AddSite("site.example", respond(http.StatusOK, "the page"))
	return fixture, network
}

// isThrough reports whether a connection went through a proxy, with the token where
// the user's own network can't see it.
func isThrough(reached tunneltest.Tunnel, record api.ProxyRecord) bool {
	token := record.Access.Token
	credentials := base64.StdEncoding.EncodeToString([]byte(token + ":"))
	return reached.Authorization == "Basic "+credentials && !strings.Contains(strings.ToLower(reached.Proxy), strings.ToLower(token))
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

func TestFetchKeepsAProxyForEachPlaceAndKind(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.server.AddProxy("germany", "ur: Germany", time.Now().Add(-day)) // not for fetching
	fetches := []struct {
		arguments []string
		name      string
		location  string
	}{
		{nil, "ur-fetch-best-available", "Best available, usually the United States"},
		{[]string{"--location", "germany"}, "ur-fetch-germany", "Germany"},
		{[]string{"-l", "de", "--residential"}, "ur-fetch-germany-residential", "Germany, residential only"},
		{[]string{"--location", "new york"}, "ur-fetch-new-york", "New York, United States"},
		{[]string{"--location", "new york, new york"}, "ur-fetch-new-york-2", "New York, New York, United States"},
	}
	for _, repeat := range []bool{false, true} {
		for _, wanted := range fetches {
			stdout, stderr := fixture.mustRun(append([]string{"fetch", "site.example"}, wanted.arguments...)...)
			want := "Fetching site.example. Location: " + wanted.location + ".\n"
			if !repeat {
				want = "Created the proxy \"" + wanted.name + "\", which later fetches from there will use too.\n" + want
			}
			if stdout != "the page" || stderr != want {
				test.Errorf("%q printed %q and %q, want the page and %q", wanted.arguments, stdout, stderr, want)
			}
			proxies := fixture.server.Proxies()
			index := slices.IndexFunc(proxies, func(record api.ProxyRecord) bool { return record.DeviceName == wanted.name })
			tunnels := network.Tunnels()
			if used := tunnels[len(tunnels)-1]; index < 0 || !isThrough(used, proxies[index]) {
				test.Errorf("%q used the proxy %+v, want %q of %q", wanted.arguments, used, wanted.name, fixture.proxyNames())
			}
		}
	}
	if count := len(fixture.server.Proxies()); count != 1+len(fetches) {
		test.Errorf("there are %d proxies, want one for each place and kind, and one made before: %q", count, fixture.proxyNames())
	}
	var classes []bool
	for _, request := range fixture.server.Requests(apitest.PathCreateProxy) {
		classes = append(classes, strings.Contains(request.Body, `"exit_class":"residential"`))
	}
	if want := []bool{false, false, true, false, false}; !slices.Equal(classes, want) {
		test.Errorf("asked URnetwork for residential exits: %v, want %v", classes, want)
	}
	listed, _ := fixture.mustRun("proxy", "list")
	if want := "ur-fetch-germany-residential  Germany, residential only          "; !strings.Contains(listed, want) {
		test.Errorf("list lacks %q:\n%s", want, listed)
	}

	fixture.mustRun("proxy", "remove", "ur-fetch-germany", "--yes")
	if _, stderr := fixture.mustRun("fetch", "site.example", "-l", "germany"); !strings.HasPrefix(stderr, "Created the proxy \"ur-fetch-germany\"") {
		test.Errorf("fetching after the proxy was removed printed %q", stderr)
	}
}

func TestFetchesAtTheSameTimeShareAProxy(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	// Every fetch finds no proxy before the first one is there.
	const together = 4
	var arrived sync.WaitGroup
	arrived.Add(together)
	var lists sync.Mutex
	waiting := together
	fixture.server.Before(apitest.PathListProxies, func() {
		lists.Lock()
		isFirst := waiting > 0
		waiting--
		lists.Unlock()
		if isFirst {
			arrived.Done()
			arrived.Wait()
		}
	})
	var fetches sync.WaitGroup
	for range together {
		app := *fixture.app
		var stdout, stderr strings.Builder
		app.Stdout, app.Stderr = &stdout, &stderr
		fetches.Go(func() {
			if exitCode := app.Run(context.Background(), []string{"fetch", "site.example"}); exitCode != 0 || stdout.String() != "the page" {
				test.Errorf("exit %d, stdout = %q, stderr = %q", exitCode, stdout.String(), stderr.String())
			}
		})
	}
	fetches.Wait()
	if names := fixture.proxyNames(); len(names) != 1 {
		test.Errorf("the fetches made %q, want one proxy", names)
	}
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
}

func TestFetchToAFile(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("missing.example", respond(http.StatusNotFound, "no such page"))
	network.AddSite("cut.example", cutShort)
	fixture.mustRun("fetch", "site.example") // so that the proxy exists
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
	if requests := len(fixture.server.Requests(apitest.PathListProxies)); requests != 0 {
		test.Errorf("ur asked URnetwork for the proxies %d times before it checked the file", requests)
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
	fixture.mustRun("fetch", "site.example")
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

	fixture, network := newFetchFixture(test)
	fixture.mustFail("Say what to fetch, such as `ur fetch example.com`.", "fetch")
	fixture.mustFail(`doesn't know what to do with "york". Put quotes around a place`, "fetch", "site.example", "--location", "new", "york")
	fixture.mustFail("--location is empty.", "fetch", "site.example", "--location", " ")
	fixture.mustFail("Ur can't fetch ftp: addresses, only https:// and http:// ones.", "fetch", "ftp://site.example")
	fixture.mustFail(`"192.168.1.1" is on this computer or your own network, which a proxy can't reach.`, "fetch", "192.168.1.1/admin")
	if requests := len(fixture.server.Requests(apitest.PathListProxies)); requests != 0 {
		test.Errorf("%d of these reached URnetwork, want none", requests)
	}
	fixture.mustFail(`"georgia" is more than one place.`, "fetch", "site.example", "--location", "georgia")

	limit := "Your plan's limit of 1 active proxy is reached."
	fixture.server.Refuse(apitest.PathCreateProxy, limit)
	fixture.mustFail("Couldn't create \"ur-fetch-germany\", the proxy to fetch with: "+limit+"\n", "fetch", "site.example", "-l", "germany")
	if len(network.Tunnels()) != 0 {
		test.Error("something was fetched without a proxy to fetch with")
	}
}

func TestFetchNeverShowsTheProxysToken(test *testing.T) {
	fixture, network := newFetchFixture(test)
	fixture.mustRun("fetch", "site.example")
	token := fixture.server.Proxies()[0].Access.Token
	network.FailDial(errors.New("lookup connect.proxy.example for " + token + ": no route"))
	_, stderr, exitCode := fixture.run("fetch", "site.example")
	if exitCode != 1 || !strings.HasSuffix(stderr, "Error: Couldn't connect to the proxy: lookup the proxy for the proxy: no route.\n") {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
	if strings.Contains(strings.ToLower(stderr), strings.ToLower(token)) {
		test.Errorf("stderr shows the token: %q", stderr)
	}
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
