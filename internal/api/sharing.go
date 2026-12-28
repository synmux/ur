package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"time"
)

// SharingDay is what one device shared in the last 24 hours.
type SharingDay struct {
	ClientID string
	// ConnectedTime is the most that the device can have been connected for, and
	// never more than the 24 hours. URnetwork adds up the time of each
	// connection, and a device that has both IPv4 and IPv6 keeps one for each.
	ConnectedTime time.Duration
	// SharedBytes covers 24 whole hours, which ended one or two hours ago.
	SharedBytes int64
	// Users is how many devices of other people used the connection.
	Users int64
	// Contracts is how often such a device agreed with URnetwork on more data to
	// use.
	Contracts int64
	// Offers is how often URnetwork offered the device to people.
	Offers int64
}

// day is the time that a SharingDay covers.
const day = 24 * time.Hour

// SharingDays returns the last 24 hours of every device that shares its
// connection, and when URnetwork put that together, which can be hours ago.
func (client *Client) SharingDays(ctx context.Context) (days []SharingDay, madeAt time.Time, err error) {
	var answer struct {
		CreatedTime time.Time `json:"created_time"`
		Providers   list[struct {
			ClientID       string  `json:"client_id"`
			ConnectedHours float64 `json:"uptime_last_24h"`
			SharedGiB      float64 `json:"transfer_data_last_24h"`
			Users          int64   `json:"clients_last_24h"`
			Contracts      int64   `json:"contracts_last_24h"`
			Offers         int64   `json:"search_interest_last_24h"`
		}] `json:"providers"`
	}
	err = client.do(ctx, call{method: http.MethodGet, path: "/stats/providers", repeatable: true}, &answer)
	if err != nil {
		return nil, time.Time{}, err
	}
	providers, err := answer.Providers.all("what your devices shared")
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, provider := range providers {
		connectedTime := time.Duration(math.Round(provider.ConnectedHours * float64(time.Hour)))
		days = append(days, SharingDay{
			ClientID:      provider.ClientID,
			ConnectedTime: min(connectedTime, day),
			SharedBytes:   int64(math.Round(provider.SharedGiB * (1 << 30))),
			Users:         provider.Users,
			Contracts:     provider.Contracts,
			Offers:        provider.Offers,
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
	// Reason is more precise than the state, and Explanation says it in a few
	// English sentences.
	Reason      string
	Explanation string
	// Offers is how often URnetwork offered the device to people in the last
	// hour.
	Offers int64
	Checks SharingChecks
	Scores []SharingScore
	// Country is where people find the device. It is nil when URnetwork doesn't
	// know.
	Country *SharingCountry
	// Settled is nil when URnetwork has no figures of a settled epoch.
	Settled *SettledData
	// DecidedTime is when URnetwork worked out all of this except the offers. It
	// does so every 5 minutes at most.
	DecidedTime time.Time
}

// Score returns the score with a name, or nil when URnetwork left it out.
func (status SharingStatus) Score(name string) *SharingScore {
	for _, score := range status.Scores {
		if score.Name == name {
			return &score
		}
	}
	return nil
}

// SharingChecks is what a device must pass before URnetwork offers it to people.
// A device can pass them all and still be SharingLimited.
type SharingChecks struct {
	Connected          bool `json:"connected"`
	HasClearLocation   bool `json:"location_valid"`
	SharesWithEveryone bool `json:"provide_public"`
	IsReliable         bool `json:"reliability_ok"`
	SpeedIsMeasured    bool `json:"speed_test_done"`
	// Websites is "pass", "fail" or "unprobed".
	Websites     string    `json:"egress"`
	WebsitesTime time.Time `json:"egress_measured_at"`
}

// The scores that ur shows. URnetwork can add others.
const (
	ScoreReliability5Minutes = "reliability_5m" // 1 is always connected
	ScoreReliability1Hour    = "reliability_1h"
	ScoreReliability12Hours  = "reliability_12h"
	ScoreWebsites            = "url_checks" // the share of the test pages that loaded
	ScoreSpeed               = "speed_test" // bytes a second
	ScoreDelay               = "latency"    // milliseconds more than expected for the location
	ScoreWeightQuality       = "weight_quality"
	ScoreWeightSpeed         = "weight_speed"
	ScoreTierQuality         = "tier_quality" // 0 is the best
	ScoreTierSpeed           = "tier_speed"
)

// SharingScore is one of the numbers that URnetwork ranks a device by.
type SharingScore struct {
	Name string
	// Value is nil when it isn't measured yet. The two limits are nil when there
	// is none.
	Value, Minimum, Maximum *float64
	Passes                  bool
	// Count and Total are what a share is made of. Others have a total of 0.
	Count, Total int
	// Problem says in English what the device can't do for people because of this
	// score. It is usually empty.
	Problem string
}

// SharingCountry is where a device seems to be.
type SharingCountry struct {
	Name string `json:"country"`
	Code string `json:"country_code"`
	// SeenCode is where websites placed the device when URnetwork last tried. It is
	// empty when URnetwork hasn't.
	SeenCode string `json:"observed_country_code"`
}

// Payout says how the data of a settled epoch was paid.
type Payout string

// The payouts that URnetwork documents.
const (
	PayoutPaid       Payout = "paid"
	PayoutSeparately Payout = "head"   // through a place of the account's own on the subnet
	PayoutUnpaid     Payout = "unpaid" // because no wallet was connected
	PayoutNothing    Payout = "none"   // because there was no data
)

// SettledData is what a device shared in the last epoch that is settled.
type SettledData struct {
	SharedBytes int64  `json:"usage_byte_count"`
	Payout      Payout `json:"payout"`
}

// SharingStatuses is how an account's devices are doing now.
type SharingStatuses struct {
	// Devices has at most 32 of them. The answer has no more than that.
	Devices []SharingStatus
	// IsPartial says that the account has more devices that share.
	IsPartial bool
	// UnpaidBytes is the data of the last settled epoch that earned nothing,
	// because no wallet was connected for it.
	UnpaidBytes int64
}

// SharingStatuses returns how the devices that share their connection are doing.
func (client *Client) SharingStatuses(ctx context.Context) (SharingStatuses, error) {
	return client.sharingStatuses(ctx, "")
}

// notSharing is how URnetwork refuses to give the status of a device that doesn't
// share its connection at all. The specification has these words.
const notSharing = "Provider client not found in this network."

// SharingStatusOf returns how one device that shares its connection is doing, or
// nil when it doesn't share. It is for the devices that SharingStatuses leaves out.
func (client *Client) SharingStatusOf(ctx context.Context, clientID string) (*SharingStatus, error) {
	statuses, err := client.sharingStatuses(ctx, "?client_id="+url.QueryEscape(clientID))
	var refusal *RefusalError
	if errors.As(err, &refusal) && refusal.Message == notSharing {
		return nil, nil
	}
	for _, status := range statuses.Devices {
		if status.ClientID == clientID {
			return &status, nil
		}
	}
	return nil, err
}

func (client *Client) sharingStatuses(ctx context.Context, query string) (SharingStatuses, error) {
	var answer struct {
		IsPartial bool                 `json:"truncated"`
		Providers list[providerStatus] `json:"providers"`
		Provided  struct {
			UnpaidBytes int64 `json:"unpaid_byte_count"`
		} `json:"provided"`
	}
	operation := call{method: http.MethodGet, path: "/network/provider-status" + query, repeatable: true}
	if err := client.do(ctx, operation, &answer); err != nil {
		return SharingStatuses{}, err
	}
	providers, err := answer.Providers.all("how your devices are doing")
	if err != nil {
		return SharingStatuses{}, err
	}
	statuses := SharingStatuses{IsPartial: answer.IsPartial, UnpaidBytes: answer.Provided.UnpaidBytes}
	for _, provider := range providers {
		statuses.Devices = append(statuses.Devices, provider.convert())
	}
	return statuses, nil
}

// providerStatus is a SharingStatus as URnetwork sends it.
type providerStatus struct {
	ClientID    string          `json:"client_id"`
	Reason      string          `json:"reason"`
	State       SharingState    `json:"reason_code"`
	Explanation string          `json:"reason_text"`
	Checks      SharingChecks   `json:"admission"`
	Country     *SharingCountry `json:"country"`
	Settled     *SettledData    `json:"provided"`
	DecidedTime time.Time       `json:"evaluate_time"`
	Appearances struct {
		PerMinute []int64 `json:"appearances_per_minute"`
	} `json:"appearances"`
	Scores []struct {
		Name       string  `json:"name"`
		HasValue   bool    `json:"has_value"`
		Value      float64 `json:"value"`
		HasMinimum bool    `json:"has_minimum"`
		Minimum    float64 `json:"minimum"`
		HasMaximum bool    `json:"has_maximum"`
		Maximum    float64 `json:"maximum"`
		Passes     bool    `json:"passes"`
		Count      int     `json:"count"`
		Total      int     `json:"total"`
		Problem    string  `json:"reason"`
	} `json:"ranking"`
}

func (provider providerStatus) convert() SharingStatus {
	status := SharingStatus{
		ClientID: provider.ClientID, State: provider.State, Reason: provider.Reason, Explanation: provider.Explanation,
		Checks: provider.Checks, Country: provider.Country, Settled: provider.Settled, DecidedTime: provider.DecidedTime,
	}
	for _, offers := range provider.Appearances.PerMinute {
		status.Offers += offers
	}
	for _, sent := range provider.Scores {
		score := SharingScore{Name: sent.Name, Passes: sent.Passes, Count: sent.Count, Total: sent.Total, Problem: sent.Problem}
		// URnetwork sends 0 for a number that a score doesn't have.
		if sent.HasValue {
			score.Value = &sent.Value
		}
		if sent.HasMinimum {
			score.Minimum = &sent.Minimum
		}
		if sent.HasMaximum {
			score.Maximum = &sent.Maximum
		}
		status.Scores = append(status.Scores, score)
	}
	return status
}
