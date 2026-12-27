// Package mum is what ur has to say about your mum. It is a joke, and nothing
// else in ur needs it.
package mum

import (
	"math/rand/v2"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

const (
	frameInterval = time.Second / 30
	// After a pause, such as when the computer slept, the show goes on from
	// where it was.
	longestStep = 100 * time.Millisecond
)

// Screen shows the answer until the user gives up.
type Screen struct {
	ended <-chan struct{}
	show  *show
	last  time.Time
}

// NewScreen returns a screen that also goes away when the channel is closed.
func NewScreen(ended <-chan struct{}) *Screen {
	return &Screen{ended: ended, show: newShow(rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())))}
}

// Comebacks returns how often the user has been told.
func (screen *Screen) Comebacks() int { return screen.show.count() }

type frameMessage time.Time

func nextFrame() tea.Cmd {
	return tea.Tick(frameInterval, func(now time.Time) tea.Msg { return frameMessage(now) })
}

// Init starts the show.
func (screen *Screen) Init() tea.Cmd {
	return tea.Batch(nextFrame(), func() tea.Msg {
		<-screen.ended
		return tea.Quit()
	})
}

// Update answers to a key, the mouse, a new size or the time.
func (screen *Screen) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		screen.show.resize(message.Width, message.Height)
	case tea.ColorProfileMsg:
		screen.show.hasColours = message.Profile > colorprofile.ASCII
	case tea.KeyPressMsg:
		switch name := message.String(); name {
		case "q", "Q", "ctrl+c":
			return screen, tea.Quit
		default:
			screen.show.press(name, message.Text)
		}
	case tea.MouseMotionMsg:
		screen.show.point(message.X, message.Y)
	case tea.MouseClickMsg:
		screen.show.click(message.X, message.Y)
	case frameMessage:
		now := time.Time(message)
		if !screen.last.IsZero() {
			screen.show.advance(min(now.Sub(screen.last), longestStep).Seconds())
		}
		screen.last = now
		return screen, nextFrame()
	}
	return screen, nil
}

// View draws the show.
func (screen *Screen) View() tea.View {
	view := tea.NewView("")
	view.AltScreen = true
	view.MouseMode = tea.MouseModeAllMotion
	view.WindowTitle = "no u"
	if screen.show.width > 0 && screen.show.height > 0 {
		drawn := screen.show.draw()
		if screen.show.hasColours {
			view.SetContent(drawn.String())
		} else {
			view.SetContent(drawn.plain())
		}
	}
	return view
}
