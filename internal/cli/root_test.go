package cli_test

import (
	"strings"
	"testing"
)

func TestUnknownCommands(test *testing.T) {
	fixture := newFixture(test)
	for arguments, want := range map[string]string{
		"prox":              "Error: `ur` has no command called \"prox\". Did you mean `ur proxy`?\n",
		"lo":                "Error: `ur` has no command called \"lo\". Did you mean `ur locations`, `ur login` or `ur logout`?\n",
		"mun":               "Error: `ur` has no command called \"mun\". Did you mean `ur mux`?\n", // and not the hidden one
		"nonsense":          "Error: `ur` has no command called \"nonsense\". Run `ur --help` to see what it can do.\n",
		"help nonsense":     "Error: `ur` has no command called \"nonsense\". Run `ur --help` to see what it can do.\n",
		"help proxy creat":  "Error: `ur proxy` has no command called \"creat\". Did you mean `ur proxy create`?\n",
		"account now":       "Error: ur doesn't know what to do with \"now\", because `ur account` only takes options. Run `ur account --help` to see them.\n",
		"login the-code":    "Error: ur asks for your auth code after you run `ur login` by itself. In a script, send it on standard input.\n",
		"logout now":        "Error: ur doesn't know what to do with \"now\", because `ur logout` only takes options. Run `ur logout --help` to see them.\n",
		"account --nonsens": "Error: Unknown flag: --nonsens. Run `ur account --help` to see the options.\n",
	} {
		if stdout, stderr, exitCode := fixture.run(strings.Fields(arguments)...); exitCode != 1 || stdout != "" || stderr != want {
			test.Errorf("`ur %s` exited with %d\nstdout: %s\nstderr: %s\nwant:   %s", arguments, exitCode, stdout, stderr, want)
		}
	}
}

func TestHelp(test *testing.T) {
	fixture := newFixture(test)
	for arguments, want := range map[string]string{
		"": "Sign in once", "help": "Sign in once", "--help": "Sign in once",
		"help fetch": "ur fetch <address>", "fetch --help": "ur fetch <address>", "help proxy create": "ur proxy create",
	} {
		if stdout, stderr := fixture.mustRun(strings.Fields(arguments)...); !strings.Contains(stdout, want) || stderr != "" {
			test.Errorf("`ur %s` printed %q and %q, want %q in it", arguments, stdout, stderr, want)
		}
	}
	if stdout, _ := fixture.mustRun("__complete", "help", "proxy", "cr"); !strings.HasPrefix(stdout, "create\t") {
		test.Errorf("completing `ur help proxy cr` gave %q", stdout)
	}
}

func TestVersionIsShown(test *testing.T) {
	fixture := newFixture(test)
	for _, testCase := range []struct{ version, want, wantJSON string }{
		{"1.2.3", "ur version 1.2.3\n", "{\n  \"version\": \"1.2.3\"\n}\n"},
		{"1.2.3-rc.1", "ur version 1.2.3-rc.1\n", "{\n  \"version\": \"1.2.3-rc.1\"\n}\n"},
		{"", "ur version unknown (built from source)\n", "{}\n"},
	} {
		fixture.app.Version = testCase.version
		for arguments, want := range map[string]string{
			"version": testCase.want, "--version": testCase.want, "version --json": testCase.wantJSON,
		} {
			if stdout, stderr := fixture.mustRun(strings.Fields(arguments)...); stdout != want || stderr != "" {
				test.Errorf("`ur %s` printed %q and %q for version %q, want %q", arguments, stdout, stderr, testCase.version, want)
			}
		}
	}
}
