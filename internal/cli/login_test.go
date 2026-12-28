package cli_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api/apitest"
	"github.com/synmux/ur/internal/cli"
)

func TestLoginCanBeCancelledWhileItReadsAPipe(test *testing.T) {
	fixture := newFixture(test)
	input, sender := io.Pipe() // from which nothing comes
	defer func() { _ = sender.Close() }()
	fixture.app.Stdin = input
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	time.AfterFunc(20*time.Millisecond, cancel)
	exitCode := fixture.app.Run(ctx, []string{"login"})
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != "Cancelled.\n" {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
}

func TestLoginWhoseAnswerIsLost(test *testing.T) {
	const usedUp = "Your auth code is probably used up. Get a new one at https://ur.io/app/account/settings.\n"
	fixture := newFixture(test)
	fixture.server.AddAuthCode("the-code", apitest.Token(time.Now().Add(30*day)))
	fixture.app.Stdin = strings.NewReader("the-code")
	lost := apitest.Fault{Drop: true, AfterActing: true}
	fixture.server.Fail(apitest.PathCodeLogin, lost, lost, lost)
	_, stderr, exitCode := fixture.run("login")
	if exitCode != 1 || !strings.HasPrefix(stderr, "Error: Couldn't sign in: ") || !strings.HasSuffix(stderr, "\n"+usedUp) {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}

	fixture.stderr.Reset()
	fixture.app.Stdin = strings.NewReader("the-code")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	fixture.server.After(apitest.PathCodeLogin, func() {
		cancel()
		<-cancelled
	})
	exitCode = fixture.app.Run(ctx, []string{"login"})
	close(cancelled)
	if stderr := fixture.stderr.String(); exitCode != 130 || stderr != "Cancelled.\n"+usedUp {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
}

// By then, the code can't be used again.
func TestLoginIsSavedAfterTheCodeIsUsedUp(test *testing.T) {
	fixture := newFixture(test)
	token := apitest.Token(time.Now().Add(30 * day))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture.server.AddAuthCode("the-code", token)
	fixture.app.Stdin = strings.NewReader("the-code")
	fixture.server.After(apitest.PathCodeLogin, func() {
		// Another ur is busy, so this one has to wait before it can save.
		release, err := fixture.app.Settings.Claim("credentials.lock")
		if err != nil {
			test.Error(err)
			return
		}
		time.AfterFunc(50*time.Millisecond, cancel)
		time.AfterFunc(100*time.Millisecond, release)
	})
	if exitCode := fixture.app.Run(ctx, []string{"login"}); exitCode != 0 || ctx.Err() == nil {
		test.Errorf("exit %d, stderr = %q, cancelled: %v", exitCode, fixture.stderr.String(), ctx.Err())
	}
	if fixture.savedToken() != token {
		test.Error("the sign-in wasn't saved")
	}
}

// agentKeyRefusal is what URnetwork answers to an API key with limits on most routes.
var agentKeyRefusal = apitest.Fault{
	Status: http.StatusForbidden, Body: "An agent key cannot call this route; sign in as the network.",
}

func TestLoginWithAnAgentKey(test *testing.T) {
	fixture := newFixture(test)
	fixture.server.Fail(apitest.PathListProxies, agentKeyRefusal)
	fixture.app.Stdin = strings.NewReader("urn_agent")
	want := "This is an agent key. It works for `ur fetch`, `ur check` and `ur mux`, but not for your account and hosted proxies.\nSigned in.\n"
	if _, stderr := fixture.mustRun("login"); stderr != want || fixture.savedToken() != "urn_agent" {
		test.Errorf("stderr = %q, want %q", stderr, want)
	}
	fixture.server.Fail(apitest.PathListProxies, apitest.Fault{Status: http.StatusForbidden, Body: "Suspended."})
	fixture.app.Stdin = strings.NewReader("urn_other")
	fixture.mustFail("Couldn't check that API key: URnetwork answered with an error (HTTP 403): Suspended.", "login")
}

func TestEnvironmentTokenCanHaveLineBreaks(test *testing.T) {
	test.Setenv("UR_TOKEN", " urn_\n key\n")
	if token := cli.NewApp("").EnvironmentToken; token != "urn_key" {
		test.Errorf("the token is %q", token)
	}
}

func TestRenewalThatCannotBeSaved(test *testing.T) {
	for name, left := range map[string]time.Duration{"that still works": 5 * day, "that has expired": -day} {
		test.Run(name, func(test *testing.T) {
			fixture := newFixture(test)
			old, renewed := apitest.Token(time.Now().Add(left)), apitest.Token(time.Now().Add(30*day))
			fixture.saveToken(old)
			fixture.server.RenewWith(old, renewed)
			path, err := fixture.app.Settings.Path()
			if err != nil {
				test.Fatal(err)
			}
			// Nobody can open a link to itself, and so nobody can lock it. A folder
			// wouldn't do, because macOS lets programs lock one.
			lock := filepath.Join(path, "credentials.lock")
			if err := errors.Join(os.Remove(lock), os.Symlink(lock, lock)); err != nil {
				test.Fatal(err)
			}
			_, stderr := fixture.mustRun("proxy", "list")
			if !strings.HasPrefix(stderr, "Warning: couldn't save your renewed sign-in: ") || strings.Count(stderr, "Warning") != 1 || !strings.Contains(stderr, ".\n") {
				test.Errorf("stderr = %q", stderr)
			}
			for _, request := range fixture.server.Requests(apitest.PathListProxies) {
				if request.Header.Get("Authorization") != "Bearer "+renewed {
					test.Error("ur went on with the old sign-in")
				}
			}
		})
	}
}
