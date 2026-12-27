package api

import (
	"context"
	"math"
	"net/http"
	"time"
)

// Device is a device that is signed in to the account, whether or not it shares
// its connection. Hosted proxies aren't among them.
type Device struct {
	ClientID    string `json:"client_id"`
	Name        string `json:"device_name"`
	Description string `json:"description"`
}

// Devices returns the account's devices.
func (client *Client) Devices(ctx context.Context) ([]Device, error) {
	var answer struct {
		Devices []Device `json:"clients"`
	}
	err := client.do(ctx, call{method: http.MethodGet, path: "/network/clients", repeatable: true}, &answer)
	return answer.Devices, err
}

// SharingDay is what one device shared in the last 24 hours.
type SharingDay struct {
	ClientID  string
	Connected bool
	// ConnectedTime is the most that the device can have been connected for, and
	// never more than the 24 hours. URnetwork adds up the time of each
	// connection, and a device that has both IPv4 and IPv6 keeps one for each.
	ConnectedTime time.Duration
	// SharedBytes covers 24 whole hours, which ended one or two hours ago.
	SharedBytes int64
}

// day is the time that a SharingDay covers.
const day = 24 * time.Hour

// SharingDays returns the last 24 hours of every device that shares its
// connection, and when URnetwork put that together, which can be hours ago.
func (client *Client) SharingDays(ctx context.Context) (days []SharingDay, madeAt time.Time, err error) {
	var answer struct {
		CreatedTime time.Time `json:"created_time"`
		Providers   []struct {
			ClientID       string  `json:"client_id"`
			Connected      bool    `json:"connected"`
			ConnectedHours float64 `json:"uptime_last_24h"`
			SharedGiB      float64 `json:"transfer_data_last_24h"`
		} `json:"providers"`
	}
	err = client.do(ctx, call{method: http.MethodGet, path: "/stats/providers", repeatable: true}, &answer)
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, provider := range answer.Providers {
		connectedTime := time.Duration(math.Round(provider.ConnectedHours * float64(time.Hour)))
		days = append(days, SharingDay{
			ClientID:      provider.ClientID,
			Connected:     provider.Connected,
			ConnectedTime: min(connectedTime, day),
			SharedBytes:   int64(math.Round(provider.SharedGiB * (1 << 30))),
		})
	}
	return days, answer.CreatedTime, nil
}

// SharingState is why a device is offered to people or not. URnetwork can add
// others.
type SharingState string

// The states that URnetwork documents.
const (
	SharingFine            SharingState = "none"
	SharingTurnedOff       SharingState = "not_providing"
	SharingNotConnected    SharingState = "not_connected"
	SharingUnclearLocation SharingState = "location_invalid"
	SharingOwnDevicesOnly  SharingState = "network_only"
	SharingWarmingUp       SharingState = "warming_up"
	SharingUnreliable      SharingState = "reliability_low"
	SharingWebsitesFail    SharingState = "egress_failing"
	SharingNeedsUpdate     SharingState = "not_modern"
	SharingSlow            SharingState = "slow"
	SharingLimited         SharingState = "withheld" // by a check against abuse, and URnetwork never says which
)

// SharingStatus is how one device is doing now.
type SharingStatus struct {
	ClientID string
	State    SharingState
	// Offers is how often URnetwork offered the device to people in the last
	// hour.
	Offers int64
}

// SharingStatuses is how an account's devices are doing now.
type SharingStatuses struct {
	// Devices has at most 32 of them. The answer has no more than that.
	Devices []SharingStatus
	// UnpaidBytes is the data of the last settled epoch that earned nothing,
	// because no wallet was connected for it.
	UnpaidBytes int64
}

// SharingStatuses returns how the devices that share their connection are doing.
func (client *Client) SharingStatuses(ctx context.Context) (SharingStatuses, error) {
	var answer struct {
		Providers []struct {
			ClientID    string       `json:"client_id"`
			State       SharingState `json:"reason_code"`
			Appearances struct {
				PerMinute []int64 `json:"appearances_per_minute"`
			} `json:"appearances"`
		} `json:"providers"`
		Provided struct {
			UnpaidBytes int64 `json:"unpaid_byte_count"`
		} `json:"provided"`
	}
	operation := call{method: http.MethodGet, path: "/network/provider-status?format=compact", repeatable: true}
	if err := client.do(ctx, operation, &answer); err != nil {
		return SharingStatuses{}, err
	}
	statuses := SharingStatuses{UnpaidBytes: answer.Provided.UnpaidBytes}
	for _, provider := range answer.Providers {
		status := SharingStatus{ClientID: provider.ClientID, State: provider.State}
		for _, offers := range provider.Appearances.PerMinute {
			status.Offers += offers
		}
		statuses.Devices = append(statuses.Devices, status)
	}
	return statuses, nil
}
