package api

import (
	"context"
	"errors"
	"net/http"
)

// Balance is an account's plan, and the data that it holds now: its plan's
// data, its free data and any that it bought. Data that has expired or been
// renewed isn't in it, so it says nothing about earlier periods.
type Balance struct {
	// Plan is the plan's name, such as "Pro". Older servers don't send it.
	Plan string
	// TotalBytes is how much there was before any of it was used.
	TotalBytes int64
	// LeftBytes is how much can still be used.
	LeftBytes int64
	// ReservedBytes is set aside for connections that are open. What they don't
	// use comes back when they close.
	ReservedBytes int64
}

// UsedBytes is how much of the data has been used. URnetwork measures the other
// amounts one after another, so for a moment they can add up to more than the
// total. Its own apps show that as nothing used too.
func (balance Balance) UsedBytes() int64 {
	return max(0, balance.TotalBytes-balance.LeftBytes-balance.ReservedBytes)
}

// Balance returns the account's plan and data.
func (client *Client) Balance(ctx context.Context) (Balance, error) {
	var answer struct {
		Plan          string `json:"plan_label"`
		TotalBytes    *int64 `json:"start_balance_byte_count"`
		LeftBytes     *int64 `json:"balance_byte_count"`
		ReservedBytes *int64 `json:"open_transfer_byte_count"`
	}
	err := client.do(ctx, call{method: http.MethodGet, path: "/subscription/balance", repeatable: true}, &answer)
	if err != nil {
		return Balance{}, err
	}
	// Without this check, an answer that leaves an amount out would look like an
	// account that has no data.
	if answer.TotalBytes == nil || answer.LeftBytes == nil || answer.ReservedBytes == nil {
		return Balance{}, errors.New("URnetwork's answer doesn't say how much data you have")
	}
	return Balance{
		Plan:          answer.Plan,
		TotalBytes:    *answer.TotalBytes,
		LeftBytes:     *answer.LeftBytes,
		ReservedBytes: *answer.ReservedBytes,
	}, nil
}
