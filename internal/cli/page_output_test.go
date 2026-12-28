package cli_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchShowsEveryEncodingInATerminal(test *testing.T) {
	fixture, network := newFetchFixture(test)
	long := strings.Repeat("plain ", 1000)
	for name, testCase := range map[string]struct{ page, want string }{
		"UTF-8":                    {"café", "café\n"},
		"UTF-8 with a mark":        {"\xef\xbb\xbfcafé", "café\n"},
		"UTF-8 after a long start": {long + "café", long + "café\n"},
		"UTF-16":                   {"\xff\xfec\x00a\x00f\x00\xe9\x00", "café\n"},
		"UTF-16, big end first":    {"\xfe\xff\x00c\x00a\x00f\x00\xe9", "café\n"},
		"Windows-1252":             {"caf\xe9 \x80", "café €\n"},
		"Windows-1252 at the end":  {long + "caf\xe9", long + "café\n"},
		"what the page says":       {"<meta charset=shift_jis>\x93\xfa\x96{", "<meta charset=shift_jis>日本\n"},
		"a wrong claim":            {"<meta charset=iso-8859-1>café", "<meta charset=iso-8859-1>café\n"},
	} {
		network.AddSite("site.example", respond(http.StatusOK, testCase.page))
		fixture.app.StdoutIsTerminal = true
		if stdout, _ := fixture.mustRun("fetch", "site.example"); stdout != testCase.want {
			test.Errorf("%s is shown as %q, want %q", name, stdout, testCase.want)
		}
		fixture.app.StdoutIsTerminal = false
		if stdout, _ := fixture.mustRun("fetch", "site.example"); stdout != testCase.page {
			test.Errorf("%s is %q in a pipe, want what the website sent", name, stdout)
		}
	}
}

func TestFetchWarnsWhenTheEncryptionIsLost(test *testing.T) {
	fixture, network := newFetchFixture(test)
	network.AddSite("start.example", func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, "http://site.example/", http.StatusFound)
	})
	want := "Warning: the website led to an address that starts with http://, so others could read the page on its way.\n"
	if stdout, stderr := fixture.mustRun("fetch", "start.example"); stdout != "the page" || !strings.HasSuffix(stderr, want) {
		test.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}
	if _, stderr := fixture.mustRun("fetch", "http://site.example"); strings.Contains(stderr, "Warning") {
		test.Errorf("stderr = %q, although the user asked for http://", stderr)
	}
}

func TestFetchDoesNotNameItsTemporaryFile(test *testing.T) {
	fixture, network := newFetchFixture(test)
	path := filepath.Join(test.TempDir(), "page.html")
	network.AddSite("site.example", func(response http.ResponseWriter, _ *http.Request) {
		// Something that can't be replaced gets in the way.
		if err := os.MkdirAll(filepath.Join(path, "folder"), 0o700); err != nil {
			test.Error(err)
		}
		_, _ = response.Write([]byte("the page"))
	})
	_, stderr, exitCode := fixture.run("fetch", "site.example", "--out", path)
	problem := stderr[strings.Index(stderr, "Error:"):]
	if exitCode != 1 || !strings.HasPrefix(problem, "Error: Couldn't save to "+path+": ") || strings.Contains(problem, ".tmp") || strings.Count(problem, path) != 1 {
		test.Errorf("exit %d, stderr = %q", exitCode, stderr)
	}
}
