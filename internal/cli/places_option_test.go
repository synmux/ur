package cli_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBothSpellingsOfTheOptionForPlaces(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	const want = "Location: Brazil.\n"
	for _, arguments := range [][]string{
		{"check", "site.example", "--locations", "brazil"}, {"check", "site.example", "--location", "brazil"},
		{"check", "site.example", "--location=brazil"},
	} {
		if _, stderr := fixture.mustRun(arguments...); !strings.HasSuffix(stderr, want) {
			test.Errorf("%q: stderr = %q, want %q", arguments, stderr, want)
		}
	}
	// Both together are one list, as when one of them is there twice.
	_, stderr := fixture.mustRun("check", "site.example", "--location", "brazil", "--locations", "germany")
	if !strings.HasSuffix(stderr, "Locations: Brazil; Germany.\n") {
		test.Errorf("stderr = %q", stderr)
	}
	if stdout, _ := fixture.mustRun("check", "--help"); !strings.Contains(stdout, "--locations") || strings.Contains(stdout, "--location ") {
		test.Errorf("the help has another option:\n%s", stdout)
	}
}

func TestCreateTakesThePlaceByItself(test *testing.T) {
	fixture := newSignedInFixture(test)
	const want = "Error: Give the place by itself, such as `ur proxy create germany`.\n"
	for _, arguments := range [][]string{{"--location", "germany"}, {"--locations=germany"}, {"-l", "germany"}, {"-lgermany"}} {
		fixture.mustFail(want, append([]string{"proxy", "create"}, arguments...)...)
	}
	fixture.mustFail("Run `ur proxy create --help` to see the options.", "proxy", "create", "germany", "--nope")
}

func TestPlacesThatShareAName(test *testing.T) {
	fixture, _ := newFetchFixture(test)
	const problem = `"georgia" is more than one place.`
	for _, testCase := range []struct {
		arguments []string
		advice    string
	}{
		{[]string{"proxy", "create", "georgia"}, ""},
		{[]string{"fetch", "site.example", "--location", "georgia"}, `Put quotes around the whole name, such as --location "atlanta, georgia".`},
		{[]string{"check", "site.example", "--locations", "georgia"}, `such as --locations 'japan,"atlanta, georgia"'.`},
	} {
		fixture.mustFail(problem, testCase.arguments...)
		_, stderr, _ := fixture.run(testCase.arguments...)
		if !strings.Contains(stderr, testCase.advice) || testCase.advice == "" && strings.Contains(stderr, "quotes") {
			test.Errorf("%q: stderr = %q, want the advice %q", testCase.arguments, stderr, testCase.advice)
		}
	}
}

// widthPrompter measures the question about a place.
type widthPrompter struct {
	*scriptedPrompter
	question string
}

func (prompter *widthPrompter) ChooseOne(_ context.Context, title, description string, _ []string) (int, error) {
	// A long list has the title, the hint and the description on one line.
	prompter.question = title + " Type to search. " + description
	return 0, nil
}

func TestQuestionAboutAPlaceFitsIntoATerminal(test *testing.T) {
	fixture := newSignedInFixture(test)
	prompter := &widthPrompter{scriptedPrompter: fixture.prompter}
	fixture.app.Interactive, fixture.app.Prompter = true, prompter
	fixture.mustRun("proxy", "create")
	const widest = 80 - 2 // for the line at the side
	if width := utf8.RuneCountInString(prompter.question); width > widest || !strings.HasSuffix(prompter.question, " ur proxy create berlin.") {
		test.Errorf("%q takes %d columns, want at most %d", prompter.question, width, widest)
	}
}
