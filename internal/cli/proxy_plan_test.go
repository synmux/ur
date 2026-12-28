package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
)

const (
	needsPro = "Hosted proxies are part of URnetwork's Pro plan, which your account doesn't have. " +
		"Use `ur mux` instead, which runs a proxy on this computer and works with every plan."
	proxiesAreOff = "Your proxies don't work now, because hosted proxies need URnetwork's Pro plan."
)

// losePro makes the next list of proxies say that the plan has none. The list has the
// proxies that exist now.
func (fixture *fixture) losePro() {
	fixture.test.Helper()
	answer, err := json.Marshal(map[string]any{
		"clients": fixture.server.Proxies(), "plan": map[string]any{"pro": false, "hosted_proxies": "pro_required"},
	})
	if err != nil {
		fixture.test.Fatal(err)
	}
	fixture.server.Fail(apitest.PathListProxies, apitest.Fault{Status: http.StatusOK, Body: string(answer)})
}

func TestCreateWithoutProAsksNothing(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.app.Interactive = true
	for _, arguments := range [][]string{nil, {"germany"}, {"georgia"}} {
		fixture.losePro()
		fixture.mustFail("Error: "+needsPro+"\n", append([]string{"proxy", "create"}, arguments...)...)
	}
	if asked := fixture.prompter.asked; len(asked) != 0 {
		test.Errorf("asked %q before saying that it's no use", asked)
	}
	if attempts := len(fixture.server.Requests(apitest.PathCreateProxy)); attempts != 0 {
		test.Errorf("ur tried to create %d proxies", attempts)
	}
}

func TestProxiesThatNeedPro(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.server.AddProxy("germany", "ur: Germany", time.Now())
	for _, arguments := range [][]string{{"list"}, {"list", "--json"}, {"url", "germany"}, {"url", "germany", "--http"}} {
		arguments = append([]string{"proxy"}, arguments...)
		usual, stderr := fixture.mustRun(arguments...)
		if stderr != "" {
			test.Errorf("%q with Pro: stderr = %q", arguments, stderr)
		}
		fixture.losePro()
		if stdout, stderr := fixture.mustRun(arguments...); stdout != usual || !strings.HasPrefix(stderr, proxiesAreOff) {
			test.Errorf("%q without Pro: stdout = %q, stderr = %q, want %q and a note", arguments, stdout, stderr, usual)
		}
	}
	fixture.losePro()
	if _, stderr := fixture.mustRun("proxy", "remove", "germany", "--yes"); stderr != "Removed \"germany\".\n" {
		test.Errorf("remove: stderr = %q", stderr)
	}
}

func TestNoProxiesWithoutPro(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.losePro()
	if stdout, stderr := fixture.mustRun("proxy", "list"); stdout != "" || stderr != "You have no proxies. "+needsPro+"\n" {
		test.Errorf("list: stdout = %q, stderr = %q", stdout, stderr)
	}
	fixture.losePro()
	if stdout, stderr := fixture.mustRun("proxy", "list", "--json"); !strings.Contains(stdout, `"proxies": []`) || stderr != "" {
		test.Errorf("list as JSON: stdout = %q, stderr = %q", stdout, stderr)
	}
	fixture.losePro()
	fixture.mustFail("Error: You have no proxies. "+needsPro+"\n", "proxy", "url", "germany")
}

func TestHelpSaysWhatNeedsPro(test *testing.T) {
	fixture := newFixture(test)
	for _, arguments := range [][]string{{"proxy", "--help"}, {"proxy", "create", "--help"}} {
		stdout, _ := fixture.mustRun(arguments...)
		words := strings.Join(strings.Fields(stdout), " ")
		if !strings.Contains(words, "URnetwork's Pro plan") || !strings.Contains(words, "works with every plan") {
			test.Errorf("ur %s printed:\n%s", strings.Join(arguments, " "), stdout)
		}
	}
}
