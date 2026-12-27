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
	"github.com/synmux/ur/internal/mux"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/tunnel"
)

const (
	unencryptedNote = "The connection to URnetwork isn't encrypted, so your own network can see which websites you visit. With --http, it is encrypted."
	replacingNote   = "Making new proxies. Connections are interrupted until they are ready."

	// Tearing down one proxy after another would make the interruption longer.
	simultaneousReplacements = 4
	// URnetwork limits how many proxies an account can make in a minute.
	mostCreationAttempts = 4
	longestCreationDelay = 2 * time.Minute
	// saysProxyIsGone is in the refusal to remove a proxy that isn't there.
	saysProxyIsGone = "does not exist"
)

// muxSession is a running `ur mux`: a hosted proxy in each place, and the proxy
// on this computer in front of them.
type muxSession struct {
	app        *App
	purpose    proxy.Purpose
	useHTTP    bool
	places     []*api.Location
	proxies    []proxy.Proxy // one for each place
	rotation   *mux.Rotation
	monitor    *mux.Monitor
	server     *mux.Server
	wantedPort int
	port       int

	// replacing is there to wait for, and the rest to show.
	replacing   sync.WaitGroup
	mutex       sync.Mutex
	isReplacing bool
	replacedAt  time.Time
	note        string
}

// newMuxSession returns a session whose connections all end with the context.
func newMuxSession(
	ctx context.Context, app *App, purpose proxy.Purpose, places []*api.Location, choices muxChoices,
) *muxSession {
	names := make([]string, 0, len(places))
	for _, place := range places {
		names = append(names, placeLabel(place))
	}
	session := &muxSession{
		app: app, purpose: purpose, useHTTP: choices.useHTTP, places: places, proxies: make([]proxy.Proxy, len(places)),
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
		descriptions = append(descriptions, describePlace(place))
	}
	return descriptions
}

// prepare gives every place a proxy: the one from the last time, or a new one.
func (session *muxSession) prepare(ctx context.Context, client *api.Client, fresh bool) error {
	records, err := client.ListProxies(ctx)
	if err != nil {
		return err
	}
	if fresh {
		if records, err = session.removeKept(ctx, client, records); err != nil {
			return err
		}
	}
	existing, err := proxy.FromRecords(records)
	if err != nil {
		return err
	}
	for index, place := range session.places {
		var ready proxy.Proxy
		if kept := proxy.FindKept(records, session.purpose, place, false); len(kept) > 0 {
			ready, err = proxy.FromRecord(kept[0])
		} else {
			wanted := proxy.NewKept(session.purpose, place, false, existing)
			ready, err = session.create(ctx, client, wanted, func(problem string) { session.app.note("%s", problem) })
			if err == nil {
				existing = append(existing, ready)
				session.app.note("Created the proxy %q, which `ur mux` will use again the next time.", wanted.Name)
			}
		}
		if err != nil {
			return err
		}
		if err := session.use(index, ready); err != nil {
			return err
		}
	}
	return nil
}

// removeKept removes the proxies from the last time, and returns the records of
// the others.
func (session *muxSession) removeKept(
	ctx context.Context, client *api.Client, records []api.ProxyRecord,
) ([]api.ProxyRecord, error) {
	for _, place := range session.places {
		for _, kept := range proxy.FindKept(records, session.purpose, place, false) {
			if err := removeOld(ctx, client, kept.ClientID, kept.DeviceName); err != nil {
				return nil, err
			}
			session.app.note("Removed the old proxy %q.", kept.DeviceName)
			records = slices.DeleteFunc(records, func(record api.ProxyRecord) bool { return record.ClientID == kept.ClientID })
		}
	}
	return records, nil
}

// removeOld removes a proxy that is about to be replaced. It is fine if somebody
// else has done that.
func removeOld(ctx context.Context, client *api.Client, clientID, name string) error {
	err := client.RemoveProxy(ctx, clientID)
	var refusal *api.RefusalError
	if err == nil || errors.As(err, &refusal) && strings.Contains(refusal.Message, saysProxyIsGone) {
		return nil
	}
	return failedChange(err, fmt.Sprintf("remove the old proxy %q", name), fmt.Sprintf("the old proxy %q was removed", name))
}

// create makes a proxy. When the account has made too many in the last minute,
// it reports that and tries again.
func (session *muxSession) create(
	ctx context.Context, client *api.Client, wanted api.NewProxy, report func(string),
) (proxy.Proxy, error) {
	for attempt := 1; ; attempt++ {
		record, err := client.CreateProxy(ctx, wanted)
		if err == nil {
			made, err := proxy.FromRecord(record)
			if err != nil {
				return proxy.Proxy{}, fmt.Errorf("the proxy %q was created, but ur %w", wanted.Name, err)
			}
			return made, nil
		}
		delay := creationDelay(err)
		if delay == 0 || attempt == mostCreationAttempts {
			return proxy.Proxy{}, failedChange(err,
				fmt.Sprintf("create the proxy %q", wanted.Name), fmt.Sprintf("the proxy %q was created", wanted.Name))
		}
		report(fmt.Sprintf("URnetwork limits how many proxies you can make in a minute. Trying again in %s.",
			countOf(int(max(delay.Round(time.Second), time.Second)/time.Second), "second")))
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return proxy.Proxy{}, ctx.Err()
		}
	}
}

// creationDelay returns how long to wait before trying to make a proxy again, or
// 0 when waiting wouldn't help.
func creationDelay(err error) time.Duration {
	var refusal *api.RefusalError
	var unknownOutcome *api.UnknownOutcomeError
	if !errors.As(err, &refusal) || errors.As(err, &unknownOutcome) || refusal.RetryAfter > longestCreationDelay {
		return 0
	}
	return refusal.RetryAfter
}

// use sends connections through a proxy.
func (session *muxSession) use(index int, ready proxy.Proxy) error {
	session.proxies[index] = ready
	dialer, err := session.dialer(ready)
	if err != nil {
		return err
	}
	session.rotation.Use(index, dialer)
	return nil
}

func (session *muxSession) dialer(through proxy.Proxy) (tunnel.Dialer, error) {
	switch {
	case session.useHTTP && through.HTTPURL == "":
		return nil, missingURLError(through, session.kind())
	case session.useHTTP:
		return tunnel.NewHTTPS(through.HTTPURL, session.app.TunnelOptions...)
	case through.SOCKSURL == "":
		return nil, errors.New("your plan doesn't include SOCKS. Use `ur mux --http`, which works with every plan")
	}
	return tunnel.NewSOCKS(through.SOCKSURL, session.app.TunnelOptions...)
}

// startReplacing gives every place a new proxy in the background, unless that is
// already going on.
func (session *muxSession) startReplacing(ctx context.Context) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.isReplacing {
		return
	}
	session.isReplacing, session.note = true, replacingNote
	session.replacing.Go(func() {
		session.replaceAll(ctx)
		session.mutex.Lock()
		defer session.mutex.Unlock()
		session.isReplacing, session.note, session.replacedAt = false, "", session.app.Now()
	})
}

func (session *muxSession) replaceAll(ctx context.Context) {
	session.rotation.Suspend()
	// A warning about the sign-in would end up in the middle of the screen.
	quiet := *session.app
	quiet.Stderr = io.Discard
	client, err := quiet.signedInClient(ctx)
	if err != nil {
		for index := range session.places {
			session.rotation.Fail(index, err)
		}
		return
	}
	waiting := make(chan int, len(session.places))
	for index := range session.places {
		waiting <- index
	}
	close(waiting)
	var workers sync.WaitGroup
	for range min(simultaneousReplacements, len(session.places)) {
		workers.Go(func() {
			for index := range waiting {
				if err := session.replace(ctx, client, index); err != nil {
					session.rotation.Fail(index, err)
				}
			}
		})
	}
	workers.Wait()
}

// replace removes the proxy of a place and makes another one. If only the
// removal works, the next attempt finds the old proxy gone, which is fine.
func (session *muxSession) replace(ctx context.Context, client *api.Client, index int) error {
	old := session.proxies[index]
	if err := removeOld(ctx, client, old.ID, old.Name); err != nil {
		return err
	}
	wanted := proxy.NewKept(session.purpose, session.places[index], false, nil)
	wanted.Name = old.Name
	made, err := session.create(ctx, client, wanted, func(problem string) {
		session.mutex.Lock()
		defer session.mutex.Unlock()
		session.note = replacingNote + " " + problem
	})
	if err != nil {
		return err
	}
	return session.use(index, made)
}

// muxSnapshot is what a session looks like at one moment.
type muxSnapshot struct {
	now         time.Time
	places      []mux.PlaceStatus
	traffic     mux.Status
	isReplacing bool
	replacedAt  time.Time
	note        string
}

func (session *muxSession) snapshot() muxSnapshot {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return muxSnapshot{
		now: session.app.Now(), places: session.rotation.Status(), traffic: session.monitor.Status(),
		isReplacing: session.isReplacing, replacedAt: session.replacedAt, note: session.note,
	}
}
