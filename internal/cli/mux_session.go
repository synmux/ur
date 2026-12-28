package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/credentials"
	"github.com/synmux/ur/internal/location"
	"github.com/synmux/ur/internal/mux"
)

const (
	// placeCheckInterval is how often to look who is there in each place.
	placeCheckInterval = 250 * time.Millisecond
	// failureCheckInterval is how often to look for new failures, and
	// shortestDeviceCheckInterval how often trouble can make ur ask URnetwork
	// whether its device is still there.
	failureCheckInterval        = 500 * time.Millisecond
	shortestDeviceCheckInterval = 30 * time.Second
)

var (
	errDeviceRemoved = errors.New("somebody removed `ur mux` from your devices")
	// errOutdated means that an answer is from before a renewal.
	errOutdated = errors.New("ur has connected again in the meantime")
)

// muxSession is a running `ur mux`: the connections to URnetwork, one for each
// place, and the proxy on this computer in front of them.
type muxSession struct {
	app        *App
	claim      muxClaim
	useHTTP    bool
	places     []*api.Location
	rotation   *mux.Rotation
	monitor    *mux.Monitor
	server     *mux.Server
	wantedPort int
	port       int

	// background is the work to wait for at the end.
	background sync.WaitGroup

	// signIn is for the account that the device is on. The user may sign in to
	// another one in the meantime. Its mutex is held during a renewal, so that there
	// is only one at a time.
	signInMutex sync.Mutex
	signIn      credentials.Token

	mutex sync.Mutex
	// link is nil when the device isn't on the account any more.
	link *muxLink
	news muxNews
	// renewals counts how often a renewal has started.
	renewals int
}

// muxNews is what the user should know about the latest renewal.
type muxNews struct {
	// isRenewing says that one is going on. Only that one changes the places then.
	isRenewing bool
	// renewedAt is when it ended.
	renewedAt time.Time
	// sameAddresses are the places where it found nobody else.
	sameAddresses []string
	// problem is why it failed.
	problem error
}

// newMuxSession returns a session whose connections all end with the context.
func newMuxSession(ctx context.Context, app *App, claim muxClaim, places []*api.Location, choices muxChoices) *muxSession {
	names := make([]string, 0, len(places))
	for _, place := range places {
		names = append(names, placeLabel(place))
	}
	session := &muxSession{
		app: app, claim: claim, useHTTP: choices.useHTTP, places: places,
		rotation: mux.NewRotation(ctx, names), monitor: mux.NewMonitor(app.Now), wantedPort: choices.port,
	}
	if choices.useHTTP {
		session.server = mux.NewHTTP(session.rotation, session.monitor)
	} else {
		session.server = mux.NewSOCKS(session.rotation, session.monitor)
	}
	return session
}

func (session *muxSession) kind() string {
	if session.useHTTP {
		return "HTTP"
	}
	return "SOCKS"
}

// localURL is what the user gives to a program.
func (session *muxSession) localURL() string {
	scheme := "socks5h"
	if session.useHTTP {
		scheme = "http"
	}
	return fmt.Sprintf("%s://127.0.0.1:%d", scheme, session.port)
}

// describePort says what kind of proxy this is, and where it listens.
func (session *muxSession) describePort() string {
	description := fmt.Sprintf("%s proxy listening on port %d of this computer", session.kind(), session.port)
	if session.port != session.wantedPort {
		description += fmt.Sprintf(", because port %d is taken", session.wantedPort)
	}
	return description + "."
}

// descriptions name the places in full.
func (session *muxSession) descriptions() []string {
	descriptions := make([]string, 0, len(session.places))
	for _, place := range session.places {
		if place == nil {
			descriptions = append(descriptions, location.BestAvailable+", usually your own country")
			continue
		}
		descriptions = append(descriptions, placeLabel(place))
	}
	return descriptions
}

// quietClient returns a client for the time when the display is there. A warning
// about the sign-in would end up in the middle of it.
func (session *muxSession) quietClient(ctx context.Context) (*api.Client, error) {
	quiet := *session.app
	quiet.Stderr = io.Discard
	session.signInMutex.Lock()
	defer session.signInMutex.Unlock()
	client, signIn, err := quiet.clientFor(ctx, session.signIn)
	session.signIn = signIn
	return client, err
}

// start connects to URnetwork. It first removes a device that an earlier `ur mux`
// left behind.
func (session *muxSession) start(ctx context.Context, client *api.Client) error {
	if leftover := session.claim.record.leftover(); leftover != "" {
		// It can be on another account, or gone already. Either way, it is no reason
		// not to start.
		_ = removeDevice(ctx, client, leftover)
	}
	link, err := session.connect(ctx, client)
	session.link = link
	return err
}

// end takes the device off the account.
func (session *muxSession) end(ctx context.Context) error {
	if session.link == nil {
		return nil
	}
	return session.disconnect(ctx, session.link)
}

// watchPlaces keeps new connections away from places where nobody is.
func (session *muxSession) watchPlaces(ctx context.Context) {
	ticker := time.NewTicker(placeCheckInterval)
	defer ticker.Stop()
	for {
		session.updatePlaces()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (session *muxSession) updatePlaces() {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.news.isRenewing || session.link == nil {
		return
	}
	for index, current := range session.link.exits {
		if status := current.Status(); status.IsReady {
			session.rotation.Use(index, current)
		} else {
			session.rotation.Pause(index, status.Problem)
		}
	}
}

// startRenewing gives every place other addresses in the background, unless that is
// already going on.
func (session *muxSession) startRenewing(ctx context.Context) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.news.isRenewing {
		return
	}
	session.news = muxNews{isRenewing: true}
	session.renewals++
	session.rotation.Suspend()
	link := session.link
	session.background.Go(func() {
		var news muxNews
		if link == nil {
			link, news.problem = session.connectAgain(ctx)
		} else {
			news.sameAddresses = session.renew(ctx, link)
		}
		session.mutex.Lock()
		defer session.mutex.Unlock()
		session.link, session.news = link, news
		if news.problem == nil {
			session.news.renewedAt = session.app.Now()
			return
		}
		session.failLocked(errDeviceRemoved)
	})
}

// failLocked takes every place out of use.
func (session *muxSession) failLocked(problem error) {
	for index := range session.places {
		session.rotation.Pause(index, problem)
	}
}

// connectAgain connects with a new device.
func (session *muxSession) connectAgain(ctx context.Context) (*muxLink, error) {
	client, err := session.quietClient(ctx)
	if err != nil {
		return nil, err
	}
	return session.connect(ctx, client)
}

// renew looks for other people in every place. It returns the names of the places
// where it found none.
func (session *muxSession) renew(ctx context.Context, link *muxLink) []string {
	hasOthers := make([]bool, len(link.exits))
	var searching sync.WaitGroup
	for index, renewed := range link.exits {
		searching.Go(func() {
			if hasOthers[index] = renewed.Renew(ctx); hasOthers[index] {
				session.rotation.Use(index, renewed)
			}
		})
	}
	searching.Wait()
	var without []string
	for index, place := range session.places {
		if !hasOthers[index] {
			without = append(without, placeLabel(place))
		}
	}
	return without
}

// watchDevice notices when somebody removes the device from the account, such as in
// one of URnetwork's apps. Connections just stop working then, and nothing says why.
// So it asks URnetwork when there is trouble.
func (session *muxSession) watchDevice(ctx context.Context) {
	ticker := time.NewTicker(failureCheckInterval)
	defer ticker.Stop()
	var explained, asked time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		latest := session.latestFailure()
		now := session.app.Now()
		if !latest.After(explained) && !session.hasPlaceFailed() || now.Sub(asked) < shortestDeviceCheckInterval {
			continue
		}
		asked = now
		if session.checkDevice(ctx) == nil {
			explained = latest
		}
	}
}

// latestFailure returns when a connection through a place last failed.
func (session *muxSession) latestFailure() time.Time {
	var latest time.Time
	for _, failure := range session.monitor.Status().Failures {
		if failure.Place != "" && failure.Last.After(latest) {
			latest = failure.Last
		}
	}
	return latest
}

func (session *muxSession) hasPlaceFailed() bool {
	return slices.ContainsFunc(session.rotation.Status(), func(place mux.PlaceStatus) bool { return place.State == mux.Failed })
}

// checkDevice takes every place out of use when the device isn't on the account any
// more. An error means that it couldn't tell.
func (session *muxSession) checkDevice(ctx context.Context) error {
	session.mutex.Lock()
	link, isRenewing, renewals := session.link, session.news.isRenewing, session.renewals
	session.mutex.Unlock()
	if isRenewing {
		return errOutdated // or the answer would be soon
	}
	if link == nil {
		return nil // which everybody knows already
	}
	client, err := session.quietClient(ctx)
	if err != nil {
		return err
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(devices, func(device api.Device) bool { return device.ClientID == link.deviceID }) {
		return nil
	}
	session.mutex.Lock()
	if session.news.isRenewing || session.renewals != renewals {
		session.mutex.Unlock()
		return errOutdated
	}
	session.link = nil
	session.rotation.Suspend()
	session.failLocked(errDeviceRemoved)
	// From here on, the user can connect again, which makes another record.
	session.claim.record.clear()
	session.mutex.Unlock()
	link.network.Close()
	return nil
}

// muxPlace is what a place looks like at one moment.
type muxPlace struct {
	mux.PlaceStatus
	// where is the country behind the best available, once ur knows it.
	where string
}

// muxSnapshot is what a session looks like at one moment.
type muxSnapshot struct {
	now     time.Time
	places  []muxPlace
	traffic mux.Status
	news    muxNews
	// isLinked is false when the device isn't on the account any more.
	isLinked bool
}

func (session *muxSession) snapshot() muxSnapshot {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	shown := muxSnapshot{
		now: session.app.Now(), traffic: session.monitor.Status(), news: session.news, isLinked: session.link != nil,
	}
	for index, status := range session.rotation.Status() {
		place := muxPlace{PlaceStatus: status}
		if status.State == mux.Ready && session.link != nil {
			current := session.link.exits[index].Status()
			place.Problem = current.Problem
			if session.places[index] == nil {
				place.where = strings.Join(current.Countries, ", ")
			}
		}
		shown.places = append(shown.places, place)
	}
	return shown
}
