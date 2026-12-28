package cli

import (
	"errors"
	"fmt"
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
