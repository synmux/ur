package cli_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
)

func TestURLOfANameWithSpaces(test *testing.T) {
	fixture := newSignedInFixture(test)
	fixture.server.AddProxy("Work laptop", "", time.Now())
	record := fixture.server.Proxies()[0]
	for _, arguments := range [][]string{{"work", "laptop"}, {"Work laptop"}} {
		stdout, _ := fixture.mustRun(append([]string{"proxy", "url", "--http"}, arguments...)...)
		if stdout != record.Access.HTTPSURL+"\n" {
			test.Errorf("%q: stdout = %q", arguments, stdout)
		}
	}
	fixture.mustFail(`You have no proxy called "work phone".`, "proxy", "url", "work", "phone")
}

func TestRemoveNamesWithSpaces(test *testing.T) {
	for name, testCase := range map[string]struct {
		arguments []string
		left      []string
	}{
		"without quotes":      {[]string{"work", "laptop"}, []string{"one", "two", "one two"}},
		"among others":        {[]string{"one", "Work", "Laptop", "two"}, []string{"one two"}},
		"with quotes":         {[]string{"one two"}, []string{"one", "two", "Work laptop"}},
		"names by themselves": {[]string{"one", "two"}, []string{"one two", "Work laptop"}},
	} {
		test.Run(name, func(test *testing.T) {
			fixture := newSignedInFixture(test)
			for index, name := range []string{"one", "two", "one two", "Work laptop"} {
				fixture.server.AddProxy(name, "", time.Now().Add(time.Duration(index)*time.Second))
			}
			fixture.mustRun(append([]string{"proxy", "remove", "--yes"}, testCase.arguments...)...)
			if left := fixture.proxyNames(); !slices.Equal(left, testCase.left) {
				test.Errorf("proxies left = %q, want %q", left, testCase.left)
			}
		})
	}
}

func TestRemoveFindsEveryNameFirst(test *testing.T) {
	fixture := newSignedInFixture(test)
	for _, name := range []string{"one", "Work laptop", "web", "web"} {
		fixture.server.AddProxy(name, "", time.Now())
	}
	fixture.mustFail(`You have no proxy called "phone".`, "proxy", "remove", "--yes", "one", "work", "laptop", "phone")
	fixture.mustFail(`2 proxies fit "web".`, "proxy", "remove", "--yes", "work", "laptop", "web")
	if left := len(fixture.proxyNames()); left != 4 {
		test.Errorf("%d proxies are left, want all 4", left)
	}
}

func TestRemoveSaysWhatItDidNotTry(test *testing.T) {
	fixture := newSignedInFixture(test)
	for _, name := range []string{"one", "two", "three", "four"} {
		fixture.server.AddProxy(name, "", time.Now())
	}
	fixture.server.Fail(apitest.PathRemoveProxy,
		apitest.Fault{Status: http.StatusOK, Body: `{"error":{"message":"No."}}`},
		apitest.Fault{Status: http.StatusForbidden, Body: "Not allowed."})
	_, stderr, exitCode := fixture.run("proxy", "remove", "--yes", "one", "two", "three", "four")
	for _, want := range []string{
		`ouldn't remove "one": No.`, `ouldn't remove "two": URnetwork answered with an error (HTTP 403): Not allowed.`,
		`r didn't try to remove "three", "four".`,
	} {
		if !strings.Contains(stderr, want) {
			test.Errorf("stderr = %q, want %q in it", stderr, want)
		}
	}
	if left := len(fixture.proxyNames()); exitCode != 1 || left != 4 {
		test.Errorf("exit %d with %d proxies left, want 1 and all 4", exitCode, left)
	}

	// Without anything after it, there is nothing to say.
	fixture.server.Fail(apitest.PathRemoveProxy, apitest.Fault{Status: http.StatusForbidden, Body: "Not allowed."})
	if _, stderr, _ := fixture.run("proxy", "remove", "--yes", "four"); strings.Contains(stderr, "didn't try") {
		test.Errorf("stderr = %q", stderr)
	}
}
