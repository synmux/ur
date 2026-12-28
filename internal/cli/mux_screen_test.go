package cli

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/exit"
	"github.com/synmux/ur/internal/exit/exittest"
	"github.com/synmux/ur/internal/mux"
)

// newTestScreen returns a display of what a session might look like.
func newTestScreen(now time.Time) *muxScreen {
	shown := muxSnapshot{
		now: now,
		places: []muxPlace{
			{PlaceStatus: mux.PlaceStatus{Name: "Germany", State: mux.Ready}},
			{PlaceStatus: mux.PlaceStatus{Name: "Best available", State: mux.Changing}},
			{PlaceStatus: mux.PlaceStatus{Name: "Iceland", State: mux.Failed, Problem: exit.ErrNobody}},
		},
		isLinked: true,
		traffic: mux.Status{
			Connections: []mux.ConnectionStatus{
				{Target: "oldest.example:443", Place: "Germany", Started: now.Add(-time.Hour), Open: true, Received: 3 << 20, Sent: 10},
				{Target: "a-long-name-" + strings.Repeat("x", 100) + ".example:443", Place: "Germany", Started: now.Add(-61 * time.Second), Open: true},
				{Target: "waiting.example:80", Started: now},
			},
			Total: 12, Received: 5 << 20, Sent: 2048,
			Failures: []mux.Failure{
				{Place: "Germany", Message: "first.example:443 refused the connection", Count: 3, Last: now.Add(-time.Minute)},
				{Message: "none of the locations works at the moment", Count: 1, Last: now},
			},
		},
	}
	return &muxScreen{
		heading: "SOCKS proxy listening on port 6800 of this computer.", introduction: "Point your programs at socks5h://127.0.0.1:6800.",
		explain: (&App{}).explainPlace, look: func() muxSnapshot { return shown }, shown: shown,
	}
}

// linesOf returns the lines of a display without their colours.
func linesOf(screen *muxScreen) []string {
	lines := strings.Split(ansi.Strip(screen.View().Content), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimRight(line, " ")
	}
	return lines
}

func TestOnlySomeTerminalsCanDrawScreens(test *testing.T) {
	for kind, want := range map[string]bool{
		"xterm-256color": true,
		"dumb":           false,
		"":               runtime.GOOS == "windows", // where terminals don't say what they are
	} {
		test.Setenv("TERM", kind)
		if got := canDrawScreens(); got != want {
			test.Errorf("with TERM=%q, canDrawScreens = %t, want %t", kind, got, want)
		}
	}
}

func TestTimesHaveADateOnOtherDays(test *testing.T) {
	now := time.Date(2026, time.December, 27, 0, 0, 5, 0, time.Local)
	for moment, want := range map[time.Time]string{
		now:                         "00:00:05",
		now.UTC():                   "00:00:05",
		now.Add(-10 * time.Second):  "26 Dec 23:59:55",
		now.AddDate(0, 0, 1):        "28 Dec 00:00:05",
		now.AddDate(-1, 0, 0).UTC(): "27 Dec 00:00:05",
	} {
		if shown := formatTime(moment, now); shown != want {
			test.Errorf("%s is shown as %q, want %q", moment, shown, want)
		}
	}
	screen := newTestScreen(now)
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 25})
	if want := "  26 Dec 23:59:05  Germany: first.example:443 refused the connection"; !slices.ContainsFunc(linesOf(screen), func(line string) bool {
		return strings.HasPrefix(line, want)
	}) {
		test.Errorf("no line starts with %q:\n%s", want, strings.Join(linesOf(screen), "\n"))
	}
}

func TestMuxScreenShowsEverything(test *testing.T) {
	now := time.Date(2026, time.December, 27, 12, 34, 56, 0, time.Local)
	screen := newTestScreen(now)
	if drawn := screen.View().Content; drawn != "" {
		test.Errorf("without a size, it draws %q", drawn)
	}
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 25})
	want := `SOCKS proxy listening on port 6800 of this computer.
Point your programs at socks5h://127.0.0.1:6800.

LOCATIONS
  Germany         ready
  Best available  connecting
  Iceland         out of use: Nobody shares a connection there at the moment,
                  but ur keeps trying.

CONNECTIONS  3 live, 12 in total, 5.00 MiB received, 2.00 KiB sent
  WEBSITE                                    LOCATION  TIME     RECEIVED    SENT
  waiting.example:80                                   0:00     connecting
  a-long-name-xxxxxxxxxxxxxxxxxxxxxxxxxxxx…  Germany   1:01     0 B         0 B
  oldest.example:443                         Germany   1:00:00  3.00 MiB    10 B

ERRORS
  12:34:56  none of the locations works at the moment
  12:33:56  Germany: first.example:443 refused the connection (3 times)






n new addresses • q quit`
	if got := strings.Join(linesOf(screen), "\n"); got != want {
		test.Errorf("got:\n%s\n\nwant:\n%s", got, want)
	}
}

func TestMuxScreenFitsEverySize(test *testing.T) {
	screen := newTestScreen(time.Now())
	for index := range 30 {
		screen.shown.places = append(screen.shown.places, muxPlace{PlaceStatus: mux.PlaceStatus{Name: fmt.Sprintf("Place %d", index)}})
	}
	for width := 1; width < 130; width += 7 {
		for height := 1; height < 60; height++ {
			screen.Update(tea.WindowSizeMsg{Width: width, Height: height})
			lines := linesOf(screen)
			if len(lines) != height {
				test.Fatalf("%dx%d: it draws %d lines", width, height, len(lines))
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > width {
					test.Fatalf("%dx%d: the line %q is too long", width, height, line)
				}
			}
			if width > 30 && lines[height-1] != "n new addresses • q quit" {
				test.Fatalf("%dx%d: the last line is %q", width, height, lines[height-1])
			}
		}
	}
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	drawn := strings.Join(linesOf(screen), "\n")
	for _, want := range []string{"\n  Germany         ready\n", "\n  … and 27 more\n", "\n  oldest.example:443 ", " Germany: first.example:443 refused"} {
		if !strings.Contains(drawn, want) {
			test.Errorf("a long section leaves no room for %q:\n%s", want, drawn)
		}
	}
}

func TestMuxScreenIsReadableWhenItIsNarrow(test *testing.T) {
	screen := newTestScreen(time.Now())
	screen.heading = "SOCKS proxy listening on port 6801 of this computer, because port 6800 is taken."
	for index, name := range []string{"Berlin, State of Berlin, Germany", "Atlanta, Georgia, United States", "Reykjavík, Capital Region, Iceland"} {
		screen.shown.places[index].Name = name
	}
	wanted := []string{
		screen.heading,
		"LOCATIONS Berlin, State", " ready ", " Atlanta, Georgia", " connecting ", " Reykjavík, Capita",
		" out of use: Nobody shares a connection there at the moment, but ur keeps trying. CONNECTIONS ",
		" 3 live, 12 in total, 5.00 MiB received, 2.00 KiB sent WEBSITE ",
		" none of the locations works at the moment ",
		" Germany: first.example:443 refused the connection (3 times) ",
	}
	expect := func(width int) {
		test.Helper()
		screen.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		drawn := strings.Join(linesOf(screen), "\n")
		words := strings.Join(strings.Fields(drawn), " ") // wherever the lines end
		for _, want := range wanted {
			if !strings.Contains(words, want) {
				test.Errorf("%d columns: nobody can read %q:\n%s", width, want, drawn)
			}
		}
	}
	for _, width := range []int{40, 50, 60} {
		expect(width)
	}
	// Without a long reason next to them, the names need no cut.
	screen.shown.places = screen.shown.places[:2]
	wanted = []string{" Berlin, State of Berlin, Germany ready Atlanta, Georgia, United States connecting CONNECTIONS "}
	expect(50)
}

func TestMuxScreenLeavesOutWhatHasNoRoom(test *testing.T) {
	const locations, connections, failures = "LOCATIONS", "CONNECTIONS", "ERRORS"
	for _, testCase := range []struct {
		width, lowest int // with less height, not even one place fits
		hasFailures   bool
	}{{45, 9, true}, {80, 7, true}, {45, 9, false}, {80, 7, false}} {
		screen, width := newTestScreen(time.Now()), testCase.width
		if !testCase.hasFailures {
			screen.shown.traffic.Failures = nil
		}
		var latest []string
		for height := testCase.lowest; height < 40; height++ {
			screen.Update(tea.WindowSizeMsg{Width: width, Height: height})
			lines := linesOf(screen)
			var shown []string
			for index, line := range lines {
				heading, _, _ := strings.Cut(line, " ")
				switch heading {
				case connections:
					index = slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "  WEBSITE") })
					if index < 0 {
						test.Fatalf("%dx%d: there are no columns:\n%s", width, height, strings.Join(lines, "\n"))
					}
				case locations, failures:
				default:
					continue
				}
				shown = append(shown, heading)
				hasItem := strings.HasPrefix(lines[index+1], "  ") && !strings.HasPrefix(lines[index+1], "  … and")
				if !hasItem && heading != locations && line != "ERRORS  none" {
					test.Fatalf("%dx%d: %s has nothing below it:\n%s", width, height, heading, strings.Join(lines, "\n"))
				}
			}
			if len(shown) == 0 || shown[0] != locations || len(shown) < len(latest) {
				test.Fatalf("%dx%d: it shows %q, after %q with one line less", width, height, shown, latest)
			}
			latest = shown
		}
		if want := []string{locations, connections, failures}; !slices.Equal(latest, want) {
			test.Errorf("a high display shows %q, want %q", latest, want)
		}
	}
	screen := newTestScreen(time.Now())
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 8})
	if drawn := strings.Join(linesOf(screen), "\n"); !strings.Contains(drawn, "\nLOCATIONS\n  Germany         ready\n  … and 2 more\n") {
		test.Errorf("it doesn't say that there are more places:\n%s", drawn)
	}
	screen.shown.places = screen.shown.places[:1]
	screen.Update(tea.WindowSizeMsg{Width: 80, Height: 11})
	if drawn := strings.Join(linesOf(screen), "\n"); strings.Contains(drawn, connections) || !strings.Contains(drawn, "\nERRORS\n  ") {
		test.Errorf("without room for the connections, there is some for the errors:\n%s", drawn)
	}
}

func TestOneLongErrorLeavesRoomForItself(test *testing.T) {
	now := time.Now()
	screen := newTestScreen(now)
	long := strings.TrimSpace(strings.Repeat("a long story ", 40))
	screen.shown.traffic.Failures = append(screen.shown.traffic.Failures, mux.Failure{Message: long, Count: 1, Last: now})
	screen.Update(tea.WindowSizeMsg{Width: 50, Height: 28})
	drawn := strings.Join(linesOf(screen), "\n")
	_, failures, _ := strings.Cut(drawn, "\nERRORS\n")
	lines := strings.Split(failures, "\n")
	end := slices.Index(lines, "  … and 2 more")
	if end < 2 || !strings.HasPrefix(lines[0], "  "+formatTime(now, now)+"  a long story") || !strings.HasSuffix(lines[end-1], "…") {
		test.Errorf("the beginning of the long error should be there, and how many others:\n%s", drawn)
	}
	if end+2 < len(lines) && lines[end+2] == "" { // the first empty line is above the keys
		test.Errorf("some lines are unused:\n%s", drawn)
	}
}

func TestFitItems(test *testing.T) {
	for _, testCase := range []struct {
		items     []string
		available int
		want      string
	}{
		{[]string{"one", "two"}, 2, "one\ntwo"},
		{[]string{"one", "two", "three"}, 2, "one\n  … and 2 more"},
		{[]string{"one\n1\n1\n1", "two"}, 3, "one\n1…\n  … and 1 more"},
		{[]string{"one", "two\n2\n2", "three"}, 3, "one\ntwo…\n  … and 1 more"},
		{[]string{"one", "two\n2\n2"}, 3, "one\ntwo\n2…"},
		{[]string{"one", "two"}, 1, "  … and 2 more"},
		{[]string{"one\n1"}, 1, "one…"},
		{[]string{"one"}, 0, ""},
	} {
		if got := ansi.Strip(strings.Join(fitItems(testCase.items, testCase.available), "\n")); got != testCase.want {
			test.Errorf("%q in %d lines = %q, want %q", testCase.items, testCase.available, got, testCase.want)
		}
	}
}

func TestMuxScreenNews(test *testing.T) {
	now := time.Date(2026, time.December, 27, 12, 34, 56, 0, time.Local)
	const lookAgain = "so websites can see the same addresses again."
	for want, change := range map[string]func(*muxSnapshot){
		"n new addresses • q quit": func(shown *muxSnapshot) { shown.traffic = mux.Status{} },
		"Connections go through other people since 12:34:56, so websites should see new\naddresses.": func(shown *muxSnapshot) { shown.news.renewedAt = now },
		"Looking for other addresses. ": func(shown *muxSnapshot) { shown.news.isRenewing = true },
		"There was nobody else in Germany, " + lookAgain + "\nThe other locations have new ones.": func(shown *muxSnapshot) {
			shown.news = muxNews{renewedAt: now, sameAddresses: []string{"Germany"}}
		},
		"There was nobody else, " + lookAgain: func(shown *muxSnapshot) {
			shown.news = muxNews{renewedAt: now, sameAddresses: []string{"Germany", "Best available"}}
		},
		"Couldn't sign in. Press n to try again.": func(shown *muxSnapshot) {
			shown.news.problem, shown.isLinked = errors.New("couldn't sign in"), false
		},
		"Press n to connect again.": func(shown *muxSnapshot) { shown.news.renewedAt, shown.isLinked = now, false },
		"  Best available  ready, in Iceland": func(shown *muxSnapshot) {
			shown.places[1] = muxPlace{PlaceStatus: mux.PlaceStatus{Name: "Best available", State: mux.Ready}, where: "Iceland"}
		},
		"  Germany         ready, but connections may fail: Your account has no data": func(shown *muxSnapshot) {
			shown.places[0].Problem = exit.ErrNoData
		},
		"ERRORS  none": func(shown *muxSnapshot) { shown.traffic = mux.Status{} },
		"CONNECTIONS  0 live, 0 in total, 0 B received, 0 B sent": func(shown *muxSnapshot) { shown.traffic = mux.Status{} },
	} {
		screen := newTestScreen(now)
		screen.shown.places = screen.shown.places[:2]
		change(&screen.shown)
		screen.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
		if drawn := strings.Join(linesOf(screen), "\n"); !strings.Contains(drawn, "\n"+want) {
			test.Errorf("no line starts with %q:\n%s", want, drawn)
		}
	}
}

func TestRenewingNamesThePlacesWithNobodyElse(test *testing.T) {
	synctest.Test(test, func(test *testing.T) {
		germany, iceland := exittest.NewDevice(nil, "Germany"), exittest.NewDevice(nil, "Best available")
		link := &deviceLink{}
		for _, device := range []*exittest.Device{germany, iceland} {
			device.Join(1)
			link.exits = append(link.exits, exit.New(device, time.Now))
		}
		iceland.RunOut()
		places := []*api.Location{{Name: "Germany", Type: api.LocationTypeCountry, Country: "Germany"}, nil}
		session := &muxSession{places: places, rotation: mux.NewRotation(test.Context(), []string{"Germany", "Best available"})}
		if without := session.renew(test.Context(), link); !slices.Equal(without, []string{"Best available"}) {
			test.Errorf("nobody else was in %q, want only the best available", without)
		}
		// Only the place with somebody new is ready before the next look.
		if states := session.rotation.Status(); states[0].State != mux.Ready || states[1].State != mux.Changing {
			test.Errorf("places = %+v", states)
		}
	})
}

func TestShareLines(test *testing.T) {
	for _, share := range []struct {
		available    int
		wanted, want []int
	}{
		{10, []int{2, 3, 1}, []int{2, 3, 1}},
		{10, []int{50, 2, 50}, []int{4, 2, 4}},
		{2, []int{5, 5, 5}, []int{1, 1, 0}},
		{-3, []int{5}, []int{0}},
	} {
		if got := shareLines(share.available, share.wanted); fmt.Sprint(got) != fmt.Sprint(share.want) {
			test.Errorf("shareLines(%d, %v) = %v, want %v", share.available, share.wanted, got, share.want)
		}
	}
}
