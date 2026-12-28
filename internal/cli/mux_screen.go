package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/synmux/ur/internal/mux"
)

const (
	screenRefreshInterval = 250 * time.Millisecond
	// A column that is too wide loses its end, but not more than this leaves.
	narrowestColumn = 8
	screenIndent    = "  "
)

var (
	quietStyle    = lipgloss.NewStyle().Faint(true)
	readyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	changingStyle = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	failedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Red)

	renewKey = key.NewBinding(key.WithKeys("n", "N"), key.WithHelp("n", "new addresses"))
	quitKey  = key.NewBinding(key.WithKeys("q", "Q", "ctrl+c"), key.WithHelp("q", "quit"))
)

// muxScreen is the live display of `ur mux`.
type muxScreen struct {
	// heading and introduction stay the same.
	heading      string
	introduction string
	explain      func(error) string
	look         func() muxSnapshot
	renew        func()
	// ended is closed when the display must go.
	ended <-chan struct{}

	shown         muxSnapshot
	width, height int
}

type refreshMessage struct{}

// showMuxScreen shows the display until the user quits or the context ends.
func (app *App) showMuxScreen(ctx context.Context, session *muxSession) error {
	screen := &muxScreen{
		heading: session.describePort(),
		explain: app.explainPlace,
		look:    session.snapshot,
		renew:   func() { session.startRenewing(ctx) },
		ended:   ctx.Done(),
		shown:   session.snapshot(),
	}
	screen.introduction = "Point your programs at " + session.localURL() + "."
	if err := app.runScreen(screen); err != nil {
		return fmt.Errorf("couldn't show what goes on: %w", err)
	}
	return nil
}

// runScreen shows a display until it quits. It has to do that by itself when
// the context ends.
func (app *App) runScreen(screen tea.Model) error {
	options := []tea.ProgramOption{
		tea.WithInput(app.Stdin), tea.WithOutput(app.Stderr),
		tea.WithoutSignalHandler(), // the signals end the context
	}
	_, err := tea.NewProgram(screen, append(options, app.ScreenOptions...)...).Run()
	return err
}

// Init starts the refreshing.
func (screen *muxScreen) Init() tea.Cmd {
	return tea.Batch(refreshLater(), func() tea.Msg {
		<-screen.ended
		return tea.Quit()
	})
}

func refreshLater() tea.Cmd {
	return tea.Tick(screenRefreshInterval, func(time.Time) tea.Msg { return refreshMessage{} })
}

// Update answers to a key, a new size or the time.
func (screen *muxScreen) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		screen.width, screen.height = message.Width, message.Height
	case tea.KeyPressMsg:
		switch {
		case key.Matches(message, quitKey):
			return screen, tea.Quit
		case key.Matches(message, renewKey):
			screen.renew()
			screen.shown = screen.look()
		}
	case refreshMessage:
		screen.shown = screen.look()
		return screen, refreshLater()
	}
	return screen, nil
}

// View draws the display.
func (screen *muxScreen) View() tea.View {
	view := tea.NewView(screen.draw())
	view.AltScreen = true
	return view
}

// screenSection is a part of the display that can be too long for it.
type screenSection struct {
	heading string
	// items are shown from the first one on. Each can have several lines.
	items []string
}

func (screen *muxScreen) draw() string {
	if screen.width <= 0 || screen.height <= 0 {
		return "" // the size isn't known yet
	}
	top := []string{headingStyle.Render(screen.wrap(screen.heading, 0)), quietStyle.Render(screen.wrap(screen.introduction, 0))}
	bottom := []string{""}
	if news := screen.describeNews(); news != "" {
		bottom = append(bottom, news)
	}
	bottom = append(bottom, screen.describeKeys())
	body := top
	available := screen.height - lineCount(top) - lineCount(bottom)
	for _, section := range fitSections([]screenSection{screen.places(), screen.connections(), screen.failures()}, available) {
		body = append(body, "", section.heading)
		body = append(body, section.items...)
	}

	lines := strings.Split(strings.Join(body, "\n"), "\n")
	keys := strings.Split(strings.Join(bottom, "\n"), "\n")
	// The keys stay at the bottom, whatever the size.
	room := max(screen.height-len(keys), 0)
	lines = lines[:min(len(lines), room)]
	lines = append(lines, make([]string, room-len(lines))...)
	lines = append(lines, keys[max(len(keys)-screen.height, 0):]...)
	for index, line := range lines {
		lines[index] = ansi.Truncate(line, screen.width, "…")
	}
	return strings.Join(lines, "\n")
}

// wrap breaks a text into lines, and indents all but the first.
func (screen *muxScreen) wrap(long string, indent int) string {
	wrapped := ansi.Wrap(long, max(screen.width-indent, narrowestColumn), "")
	return strings.ReplaceAll(wrapped, "\n", "\n"+strings.Repeat(" ", indent))
}

func (screen *muxScreen) places() screenSection {
	states := make([]string, 0, len(screen.shown.places))
	widestName, widestState := 0, 0
	for _, place := range screen.shown.places {
		state := screen.describeState(place)
		states = append(states, state)
		widestName = max(widestName, lipgloss.Width(place.Name))
		widestState = max(widestState, lipgloss.Width(state))
	}
	// A long name loses its end before a state does, down to half of the width.
	available := screen.width - len(screenIndent) - len(columnGap)
	widestName = min(widestName, max(available-min(widestState, available/2), narrowestColumn))
	section := screenSection{heading: headingStyle.Render("LOCATIONS")}
	for index, place := range screen.shown.places {
		name := ansi.Truncate(place.Name, widestName, "…")
		name = screenIndent + name + strings.Repeat(" ", widestName-lipgloss.Width(name)) + columnGap
		section.items = append(section.items, name+screen.wrap(states[index], lipgloss.Width(name)))
	}
	return section
}

func (screen *muxScreen) describeState(place muxPlace) string {
	switch {
	case place.State == mux.Changing:
		return changingStyle.Render("connecting")
	case place.State == mux.Failed:
		return failedStyle.Render("out of use: ") + screen.explain(place.Problem)
	case place.Problem != nil:
		return changingStyle.Render("ready, but connections may fail: ") + screen.explain(place.Problem)
	case place.where != "":
		return readyStyle.Render("ready") + ", in " + place.where
	}
	return readyStyle.Render("ready")
}

func (screen *muxScreen) connections() screenSection {
	traffic := screen.shown.traffic
	section := screenSection{heading: screen.wrap(headingStyle.Render("CONNECTIONS")+screenIndent+fmt.Sprintf(
		"%d live, %d in total, %s received, %s sent",
		len(traffic.Connections), traffic.Total, formatBytes(traffic.Received), formatBytes(traffic.Sent),
	), len(screenIndent))}
	if len(traffic.Connections) == 0 {
		return section
	}
	headings := []string{"WEBSITE", "LOCATION", "TIME", "RECEIVED", "SENT"}
	rows := make([][]string, 0, len(traffic.Connections))
	for _, connection := range slices.Backward(traffic.Connections) {
		row := []string{connection.Target, connection.Place, formatElapsed(screen.shown.now.Sub(connection.Started)), "connecting", ""}
		if connection.Open {
			row[3], row[4] = formatBytes(connection.Received), formatBytes(connection.Sent)
		}
		rows = append(rows, row)
	}
	widths := fitColumns(columnWidths(headings, rows), screen.width-len(screenIndent))
	section.heading += "\n" + quietStyle.Render(screenIndent+alignRow(headings, widths))
	for _, row := range rows {
		for column, cell := range row {
			row[column] = ansi.Truncate(cell, widths[column], "…")
		}
		section.items = append(section.items, screenIndent+alignRow(row, widths))
	}
	return section
}

func (screen *muxScreen) failures() screenSection {
	section := screenSection{heading: headingStyle.Render("ERRORS")}
	if len(screen.shown.traffic.Failures) == 0 {
		section.heading += screenIndent + "none"
	}
	for _, failure := range slices.Backward(screen.shown.traffic.Failures) {
		moment := screenIndent + formatTime(failure.Last, screen.shown.now) + columnGap
		section.items = append(section.items, moment+screen.wrap(describeMuxFailure(failure), len(moment)))
	}
	return section
}

// describeNews says how it went after the user pressed n, or why to press it.
func (screen *muxScreen) describeNews() string {
	news := screen.shown.news
	style, description := readyStyle, ""
	switch {
	case news.isRenewing:
		style, description = changingStyle, "Looking for other addresses. Connections are interrupted until there are some."
	case news.problem != nil:
		style, description = failedStyle, screen.explain(news.problem)+" Press n to try again."
	case !screen.shown.isLinked:
		style, description = failedStyle, "Press n to connect again."
	case len(news.sameAddresses) > 0:
		style, description = changingStyle, "There was nobody else in "+strings.Join(news.sameAddresses, "; ")+
			", so websites can see the same addresses again. The other locations have new ones."
		if len(news.sameAddresses) == len(screen.shown.places) {
			description = "There was nobody else, so websites can see the same addresses again."
		}
	case !news.renewedAt.IsZero():
		// They can have an address in common with the ones before, which nobody can tell.
		description = "Connections go through other people since " + formatTime(news.renewedAt, screen.shown.now) +
			", so websites should see new addresses."
	default:
		return ""
	}
	return style.Render(screen.wrap(description, 0))
}

func (screen *muxScreen) describeKeys() string {
	keys := help.New()
	keys.Styles = help.Styles{ShortKey: headingStyle, ShortSeparator: quietStyle, Ellipsis: quietStyle}
	keys.SetWidth(screen.width)
	return keys.ShortHelpView([]key.Binding{renewKey, quitKey})
}

// lineCount returns how many lines some texts take, one below the other.
func lineCount(texts []string) int {
	count := len(texts)
	for _, counted := range texts {
		count += strings.Count(counted, "\n")
	}
	return count
}

// shareLines divides lines between sections that want some. What a section
// doesn't need goes to the others.
func shareLines(available int, wanted []int) []int {
	shares := make([]int, len(wanted))
	for ; available > 0; available-- {
		poorest := -1
		for index, share := range shares {
			if share < wanted[index] && (poorest < 0 || share < shares[poorest]) {
				poorest = index
			}
		}
		if poorest < 0 {
			break
		}
		shares[poorest]++
	}
	return shares
}

// fewestLines is what a section needs for an item and for how many others there are.
const fewestLines = 2

// fitSections cuts the items of sections to some lines. It leaves out a section that
// would have a heading without any of its items, except for the first one.
func fitSections(sections []screenSection, available int) []screenSection {
	fitting := sections[:1]
	shares, _ := shareSections(fitting, available)
	for _, section := range sections[1:] {
		more := append(slices.Clone(fitting), section)
		if moreShares, isEnough := shareSections(more, available); isEnough {
			fitting, shares = more, moreShares
		}
	}
	for index, share := range shares {
		fitting[index].items = fitItems(fitting[index].items, share)
	}
	return fitting
}

// shareSections divides lines between the items of sections, and reports whether each
// section gets enough.
func shareSections(sections []screenSection, available int) (shares []int, isEnough bool) {
	wanted := make([]int, len(sections))
	for index, section := range sections {
		available -= 1 + lineCount([]string{section.heading}) // with an empty line above
		wanted[index] = lineCount(section.items)
	}
	shares, isEnough = shareLines(available, wanted), available >= 0
	for index, share := range shares {
		isEnough = isEnough && share >= min(wanted[index], fewestLines)
	}
	return shares, isEnough
}

// fitItems returns the first items, as many as fit into some lines, and says how
// many are left out. The last one that it returns can lose its end.
func fitItems(items []string, available int) []string {
	if lineCount(items) <= available {
		return items
	}
	if available <= 0 {
		return nil
	}
	var fitting []string
	room := available - 1 // for the last line
	for index, item := range items {
		if index == len(items)-1 {
			room++ // because there are no others to count
		}
		lines := strings.Split(item, "\n")
		if len(lines) > room {
			if room > 0 {
				fitting = append(fitting, strings.Join(lines[:room], "\n")+"…"+ansi.ResetStyle)
			}
			break
		}
		fitting = append(fitting, item)
		room -= len(lines)
	}
	if left := len(items) - len(fitting); left > 0 {
		fitting = append(fitting, quietStyle.Render(fmt.Sprintf("%s… and %d more", screenIndent, left)))
	}
	return fitting
}

// fitColumns makes the widest columns narrower until a row fits.
func fitColumns(widths []int, available int) []int {
	total := len(columnGap) * (len(widths) - 1)
	for _, width := range widths {
		total += width
	}
	for ; total > available; total-- {
		widest := slices.Index(widths, slices.Max(widths))
		if widths[widest] <= narrowestColumn {
			break
		}
		widths[widest]--
	}
	return widths
}

// formatElapsed shows how long something has taken, as minutes and seconds.
func formatElapsed(elapsed time.Duration) string {
	seconds := int(max(elapsed, 0) / time.Second)
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}
