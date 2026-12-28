package api

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Limits on what URnetwork stores with a proxy.
const (
	MaximumProxyNameLength = 256 // in characters
	MaximumProxyNoteLength = 256 // in bytes
)

// deviceSpec is the kind of device that made a proxy. URnetwork replaces it when
// the proxy is first used.
const deviceSpec = "ur"

// exitClassResidential limits a proxy to exits that URnetwork classes as home
// broadband or mobile connections. It is the only class there is.
const exitClassResidential = "residential"

// ProxyRecord is a hosted proxy as URnetwork lists it.
type ProxyRecord struct {
	ClientID    string       `json:"client_id"`
	Description string       `json:"description"`
	DeviceName  string       `json:"device_name"`
	Note        string       `json:"principal"`
	CreateTime  time.Time    `json:"create_time"`
	Access      *ProxyAccess `json:"proxy_client"`
	Exit        *ProxyExit   `json:"exit"`
}

// ProxyAccess is how to connect to a hosted proxy. The addresses do not always
// include the token that they need.
type ProxyAccess struct {
	Token    string `json:"auth_token"`
	HTTPSURL string `json:"https_proxy_url"`
	SOCKSURL string `json:"socks_proxy_url"`
}

// ProxyExit is where a proxy that has an exit of its own comes out.
type ProxyExit struct {
	CountryCode string `json:"country_code"`
	Region      string `json:"region"`
	City        string `json:"city"`
	Class       string `json:"exit_class"`
}

// IsResidentialOnly reports whether the proxy may only have residential exits.
func (exit ProxyExit) IsResidentialOnly() bool { return exit.Class == exitClassResidential }

// NewProxy describes a hosted proxy to create.
type NewProxy struct {
	Name string
	// Note is free text, returned when listing. URnetwork calls it the principal,
	// gives it no meaning and never changes it.
	Note string
	// Location is where the proxy comes out. Nil means the best available.
	Location *Location
	// ResidentialOnly keeps the proxy to home broadband and mobile connections.
	// URnetwork refuses it without a Pro plan, or when the location has none.
	ResidentialOnly bool
}

type connectLocationID struct {
	LocationID    string `json:"location_id,omitempty"`
	BestAvailable bool   `json:"best_available,omitempty"`
}

type connectLocation struct {
	ConnectLocationID connectLocationID `json:"connect_location_id"`
	Name              string            `json:"name,omitempty"`
	Type              LocationType      `json:"location_type,omitempty"`
	City              string            `json:"city,omitempty"`
	Region            string            `json:"region,omitempty"`
	Country           string            `json:"country,omitempty"`
	CountryCode       string            `json:"country_code,omitempty"`
	CityLocationID    string            `json:"city_location_id,omitempty"`
	RegionLocationID  string            `json:"region_location_id,omitempty"`
	CountryLocationID string            `json:"country_location_id,omitempty"`
}

type deviceState struct {
	Location connectLocation `json:"location"`
}

type proxyConfig struct {
	InitialDeviceState deviceState `json:"initial_device_state"`
	ExitClass          string      `json:"exit_class,omitempty"`
}

type createProxyBody struct {
	Description string      `json:"description"`
	DeviceSpec  string      `json:"device_spec"`
	Principal   string      `json:"principal,omitempty"`
	ProxyConfig proxyConfig `json:"proxy_config"`
}

func newConnectLocation(place *Location) connectLocation {
	if place == nil {
		return connectLocation{ConnectLocationID: connectLocationID{BestAvailable: true}}
	}
	return connectLocation{
		ConnectLocationID: connectLocationID{LocationID: place.ID},
		Name:              place.Name,
		Type:              place.Type,
		City:              place.City,
		Region:            place.Region,
		Country:           place.Country,
		CountryCode:       place.CountryCode,
		CityLocationID:    place.CityLocationID,
		RegionLocationID:  place.RegionLocationID,
		CountryLocationID: place.CountryLocationID,
	}
}

// ProxyList is the hosted proxies on the account.
type ProxyList struct {
	Proxies []ProxyRecord
	// NeedsPro says that the account's plan has no hosted proxies, so those in the
	// list don't work now.
	NeedsPro bool
}

// hostedProxiesNeedPro is what URnetwork says about a plan without hosted proxies.
const hostedProxiesNeedPro = "pro_required"

// ListProxies returns every hosted proxy on the account.
func (client *Client) ListProxies(ctx context.Context) (ProxyList, error) {
	var answer struct {
		Proxies list[ProxyRecord] `json:"clients"`
		Plan    struct {
			HostedProxies string `json:"hosted_proxies"`
		} `json:"plan"`
	}
	err := client.do(ctx, call{method: http.MethodGet, path: "/network/proxies", repeatable: true}, &answer)
	if err != nil {
		return ProxyList{}, err
	}
	proxies, err := answer.Proxies.all("which proxies you have")
	if err != nil {
		return ProxyList{}, err
	}
	return ProxyList{Proxies: proxies, NeedsPro: answer.Plan.HostedProxies == hostedProxiesNeedPro}, nil
}

// CreateProxy creates a hosted proxy. The record it returns has what the answer
// holds, which leaves out the create time.
func (client *Client) CreateProxy(ctx context.Context, wanted NewProxy) (ProxyRecord, error) {
	config := proxyConfig{InitialDeviceState: deviceState{Location: newConnectLocation(wanted.Location)}}
	if wanted.ResidentialOnly {
		config.ExitClass = exitClassResidential
	}
	var answer struct {
		ClientID string       `json:"client_id"`
		Access   *ProxyAccess `json:"proxy_config_result"`
	}
	err := client.do(ctx, call{
		method: http.MethodPost,
		path:   "/network/auth-client",
		body: createProxyBody{
			Description: wanted.Name,
			DeviceSpec:  deviceSpec,
			Principal:   wanted.Note,
			ProxyConfig: config,
		},
		repeatable:     true,
		idempotencyKey: newIdempotencyKey(),
	}, &answer)
	if err != nil {
		return ProxyRecord{}, err
	}
	if answer.ClientID == "" || answer.Access == nil {
		return ProxyRecord{}, &UnknownOutcomeError{Cause: errors.New("URnetwork's answer has no proxy in it")}
	}
	return ProxyRecord{
		ClientID:    answer.ClientID,
		Description: wanted.Name,
		DeviceName:  wanted.Name,
		Note:        wanted.Note,
		Access:      answer.Access,
	}, nil
}

// RemoveProxy removes a hosted proxy for good.
func (client *Client) RemoveProxy(ctx context.Context, clientID string) error {
	return client.removeClient(ctx, clientID)
}

// removeClient removes a hosted proxy or a device. URnetwork accepts a second
// removal for about two days, so a try whose answer was lost can be repeated.
func (client *Client) removeClient(ctx context.Context, clientID string) error {
	var answer struct{}
	return client.do(ctx, call{
		method:     http.MethodPost,
		path:       "/network/remove-client",
		body:       map[string]string{"client_id": clientID},
		repeatable: true,
	}, &answer)
}
