package exit

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"

	"github.com/synmux/ur/internal/api"
)

const (
	// deviceDescription and deviceSpec are what the app and the system would be for
	// one of URnetwork's apps.
	deviceDescription = "ur"
	deviceSpec        = "ur"
	// unreleasedVersion is what a ur that nobody released says that it is.
	unreleasedVersion = "0.0.0"
	// longestGoodbye is how long the SDK gets to end its connections properly.
	longestGoodbye = 5 * time.Second

	// URnetwork's servers for the API and for devices have names that differ only
	// in this.
	apiLabel    = "api"
	deviceLabel = "connect"
)

// sdkNetwork is a Network on URnetwork's SDK. It holds everything that ur knows
// about the SDK, and leaves the rest to the types that tests can use too.
type sdkNetwork struct {
	space *sdk.NetworkSpace
	// running and the addresses are for what goes around the space.
	running     context.Context
	stop        context.CancelFunc
	apiURL      string
	platformURL string
	version     string

	mutex   sync.Mutex
	closers []closer
}

// closer is a part of the SDK that needs a moment to end its connections properly.
type closer interface {
	CloseAndWait(ctx context.Context) error
}

// OpenNetwork gets ready to connect to URnetwork, whose API is at the given URL.
// The end of the context ends everything too.
func OpenNetwork(ctx context.Context, apiURL, version string) (Network, error) {
	platformURL, err := devicesURL(apiURL)
	if err != nil {
		return nil, err
	}
	silenceLogs()
	if version == "" {
		version = unreleasedVersion
	}
	running, stop := context.WithCancel(ctx)
	return &sdkNetwork{
		space:   sdk.NewNetworkSpaceWithUrls(ctx, apiURL, platformURL, connect.DefaultClientStrategySettings()),
		running: running, stop: stop, apiURL: apiURL, platformURL: platformURL, version: version,
	}, nil
}

// devicesURL returns where devices connect to, for the address of an API. Only the
// first part of the name is different: api.example.com and connect.example.com.
func devicesURL(apiURL string) (string, error) {
	parsedURL, err := url.Parse(apiURL)
	if err != nil {
		return "", fmt.Errorf("couldn't read the API address: %w", err)
	}
	label, domain, hasDomain := strings.Cut(parsedURL.Host, ".")
	if start, isAPI := strings.CutSuffix(label, apiLabel); isAPI && hasDomain && (start == "" || strings.HasSuffix(start, "-")) {
		return "wss://" + start + deviceLabel + "." + domain, nil
	}
	return "", fmt.Errorf("ur doesn't know where devices connect for %[1]s. The first part of the name has to be %[2]s or end in -%[2]s, as in %[3]s", parsedURL.Host, apiLabel, api.DefaultBaseURL)
}

// silenceLogs keeps the SDK and what it uses from writing to the terminal, which
// has something else on it.
var silenceLogs = sync.OnceFunc(func() {
	connect.SetDefaultLogger(connect.NewNoopLogger())
	for name, value := range map[string]string{"logtostderr": "false", "alsologtostderr": "false", "stderrthreshold": "FATAL"} {
		_ = flag.Set(name, value) // a flag that doesn't exist any more has nothing to silence
	}
	log.SetOutput(io.Discard)
})

// deviceSettings are what a device starts with.
func deviceSettings() *sdk.DeviceLocalSettings {
	settings := sdk.DefaultDeviceLocalSettings()
	// ur only uses other people's connections. It never offers this one.
	settings.AllowProvider = false
	settings.ProvideExtenderEnabled, settings.DefaultProvideExtender = false, false
	settings.DefaultProvideControlMode = sdk.ProvideControlModeNever
	settings.EnableRpc = false
	settings.DefaultRouteLocal, settings.DefaultOffline = false, false
	settings.DefaultTunnelStarted = true
	return settings
}

// Open starts to connect.
func (network *sdkNetwork) Open(secret string, destination Destination) (Device, error) {
	place, err := connectLocationFor(destination.Place)
	if err != nil {
		return nil, err
	}
	device, err := sdk.NewDeviceLocal(network.space, secret, deviceDescription, deviceSpec, network.version, sdk.NewId(), deviceSettings())
	if err != nil {
		return nil, fmt.Errorf("couldn't prepare a connection to URnetwork: %w", err)
	}
	network.mutex.Lock()
	network.closers = append(network.closers, device)
	network.mutex.Unlock()
	device.SetRouteLocal(false)
	device.SetProvideMode(sdk.ProvideModeNone)
	device.SetProvidePaused(true)
	profile := sdk.DefaultPerformanceProfile()
	profile.ResidentialOnly = destination.ResidentialOnly
	device.SetPerformanceProfile(profile)
	device.SetConnectLocation(place)
	return &sdkDevice{device: device, place: place}, nil
}

// Close ends every connection.
func (network *sdkNetwork) Close() {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	endAll(network.closers, network.stop, network.space.Close)
}

// endAll closes everything, and then what goes around it. After longestGoodbye it leaves
// the rest to itself, because the SDK waits for the space without a limit. That is
// safe: the SDK gives up every connection first and only waits for its workers then, and
// this kind of space keeps no files.
func endAll(open []closer, stop context.CancelFunc, closeSpace func()) {
	ctx, cancel := context.WithTimeout(context.Background(), longestGoodbye)
	defer cancel()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		var closing sync.WaitGroup
		for _, device := range open {
			closing.Go(func() { _ = device.CloseAndWait(ctx) }) // nobody could do anything about it
		}
		closing.Wait()
		stop()
		closeSpace()
	}()
	select {
	case <-ended:
	case <-ctx.Done():
		stop()
	}
}

// connectLocationFor describes a place the way that the SDK wants it.
func connectLocationFor(place *api.Location) (*sdk.ConnectLocation, error) {
	if place == nil {
		return &sdk.ConnectLocation{ConnectLocationId: &sdk.ConnectLocationId{BestAvailable: true}}, nil
	}
	identifiers := make([]*sdk.Id, 4)
	for index, written := range []string{place.ID, place.CityLocationID, place.RegionLocationID, place.CountryLocationID} {
		if written == "" {
			continue // such as the city of a country
		}
		parsed, err := sdk.ParseId(written)
		if err != nil {
			return nil, fmt.Errorf("URnetwork sent a location ID that ur can't read: %w", err)
		}
		identifiers[index] = parsed
	}
	if identifiers[0] == nil {
		return nil, fmt.Errorf("URnetwork sent no ID for %s", place.Name)
	}
	return &sdk.ConnectLocation{
		ConnectLocationId: &sdk.ConnectLocationId{LocationId: identifiers[0]},
		Name:              place.Name,
		LocationType:      sdk.LocationType(place.Type),
		City:              place.City,
		Region:            place.Region,
		Country:           place.Country,
		CountryCode:       place.CountryCode,
		CityLocationId:    identifiers[1],
		RegionLocationId:  identifiers[2],
		CountryLocationId: identifiers[3],
	}, nil
}

// sdkDevice is a Device on URnetwork's SDK.
type sdkDevice struct {
	// device isn't embedded, because it has a DialContext that can use this
	// computer's own way to the Internet.
	device *sdk.DeviceLocal
	place  *sdk.ConnectLocation
}

// DialContext opens a connection through URnetwork, or none at all.
func (connection *sdkDevice) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return connection.device.DialTunnelOnlyContext(ctx, network, address)
}

// People returns those who can carry connections now.
func (connection *sdkDevice) People() []Person {
	connected := connection.device.GetConnectedProviderLocations()
	people := make([]Person, 0, connected.Len())
	for index := range connected.Len() {
		provider := connected.Get(index)
		people = append(people, Person{ID: provider.ClientId.String(), Country: provider.Country})
	}
	return people
}

// Trouble translates what the SDK reports.
func (connection *sdkDevice) Trouble() error {
	if contract := connection.device.GetContractStatus(); contract != nil {
		switch {
		case contract.InsufficientBalance:
			return ErrNoData
		case contract.NoPermission:
			return ErrNotAllowed
		}
	}
	switch connection.device.GetExitFilterStatus() {
	case sdk.ExitFilterStatusUpgradeRequired:
		return ErrNeedsPro
	case sdk.ExitFilterStatusNoResidentialSupply:
		return ErrNoHomes
	}
	return troubleFor(connection.device.GetWindowStatus().StallReason)
}

// troubleFor names one of the SDK's reasons for having nobody.
func troubleFor(stallReason string) error {
	switch stallReason {
	case connect.WindowStallPlatformUnreachable:
		return ErrCutOff
	case connect.WindowStallProvidersUnresponsive:
		return ErrNoAnswer
	case connect.WindowStallRateLimited:
		return ErrTooOften
	case connect.WindowStallAuthFailing:
		return ErrNotAllowed
	case connect.WindowStallDeviceClockWrong:
		return ErrWrongClock
	}
	return nil // it is still looking
}

// Avoid stops using some people until Reconnect.
func (connection *sdkDevice) Avoid(people []Person) {
	for _, person := range people {
		if identifier, err := sdk.ParseId(person.ID); err == nil {
			connection.device.RemoveConnectedProvider(identifier)
		}
	}
}

// Reconnect starts over with anybody.
func (connection *sdkDevice) Reconnect() { connection.device.Reconnect(connection.place) }
