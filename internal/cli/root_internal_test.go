package cli

import (
	"io"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestExcludingFlags(test *testing.T) {
	for _, testCase := range []struct {
		given []string
		want  string
	}{
		{nil, ""},
		{[]string{"--http"}, ""},
		{[]string{"--http", "--other"}, ""},
		{[]string{"--json", "--http"}, "ur can't use --http and --json at the same time"},
		{[]string{"--json=false", "--socks", "--http"}, "ur can't use --http, --socks and --json at the same time"},
	} {
		command := &cobra.Command{Use: "example"}
		for _, name := range []string{"http", "socks", "json", "other"} {
			command.Flags().Bool(name, false, "")
		}
		if err := command.ParseFlags(testCase.given); err != nil {
			test.Fatal(err)
		}
		message := ""
		if err := excludingFlags(command, "http", "socks", "json"); err != nil {
			message = err.Error()
		}
		if message != testCase.want {
			test.Errorf("%q gave %q, want %q", testCase.given, message, testCase.want)
		}
	}
}

// fang asks the terminal for its background before it shows an error, so it mustn't get any.
func TestNoErrorGetsToFang(test *testing.T) {
	for _, arguments := range []string{
		"nonsense", "help nonsense", "help proxy creat", "help --nonsense", "account now", "account --nonsense",
		"check example.com --tcp --ping", "devices --short --json", "proxy url one --http --socks --json",
	} {
		root := (&App{}).rootCommand()
		root.SetArgs(strings.Fields(arguments))
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		var caught error
		catchErrors(root, &caught)
		if err := root.Execute(); err != nil || caught == nil {
			test.Errorf("`ur %s` caught %v, and left %v to fang", arguments, caught, err)
		}
	}
}

func TestReadVersion(test *testing.T) {
	for _, testCase := range []struct{ set, recorded, want string }{
		{"1.2.3", "v1.0.0", "1.2.3"},
		{"v1.2.3", "", "1.2.3"},
		{"", "v1.0.0", "1.0.0"}, // after `go install`
		{"", "(devel)", ""},
		{"", "", ""},
	} {
		version := readVersion(testCase.set, func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: testCase.recorded}}, true
		})
		if version != testCase.want {
			test.Errorf("readVersion(%q) = %q when Go recorded %q, want %q", testCase.set, version, testCase.recorded, testCase.want)
		}
	}
	if version := readVersion("", func() (*debug.BuildInfo, bool) { return nil, false }); version != "" {
		test.Errorf("readVersion = %q without a record, want nothing", version)
	}
}
