package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// MaximumEpochs is the most settled epochs that URnetwork lists.
const MaximumEpochs = 104

// Epochs is what an account shared and earned in each of URnetwork's epochs,
// which last about a week and end on a Friday. It counts the data in blocks from
// Sunday to Sunday, and a block belongs to the epoch in which it ends.
type Epochs struct {
	// Settled holds the epochs whose earnings are decided, newest first.
	Settled []Epoch
	// Open is the epoch that is going on now. It is nil when URnetwork doesn't
	// say, as before the first epoch is settled.
	Open *OpenEpoch
	// Block is the block that is going on now. It often belongs to the epoch
	// after the open one. It is nil when URnetwork doesn't say.
	Block *OpenBlock
}

// Epoch is an epoch whose earnings are decided.
type Epoch struct {
	Number int64
	End    time.Time
	// Earned is nil when URnetwork doesn't say how much it was.
	Earned *Alpha
	// SharedBytes is the data that the earnings are for.
	SharedBytes int64
}

// OpenEpoch is the epoch that is going on now.
type OpenEpoch struct {
	Number int64
	Start  time.Time
	End    time.Time
	// SharedBytes is the data in the blocks that end in this epoch, so far.
	SharedBytes int64
	// CountedUntil is when URnetwork counted last, some hours ago.
	CountedUntil time.Time
}

// OpenBlock is the block that is going on now.
type OpenBlock struct {
	// Epoch is the number of the epoch that the block belongs to.
	Epoch        int64
	SharedBytes  int64
	CountedUntil time.Time
}

// Epochs returns the newest settled epochs, at most as many as the limit, and
// what has been counted since.
func (client *Client) Epochs(ctx context.Context, limit int) (Epochs, error) {
	var answer struct {
		Epochs list[struct {
			Number      int64   `json:"epoch"`
			EndMillis   int64   `json:"end_millis"`
			ShareBPS    int64   `json:"share_bps"`
			Amount      *string `json:"amount_rao"`
			SharedBytes int64   `json:"served_byte_count"`
		}] `json:"epochs"`
		Open *struct {
			Number             int64 `json:"epoch"`
			StartMillis        int64 `json:"start_millis"`
			EndMillis          int64 `json:"end_millis"`
			SharedBytes        int64 `json:"served_byte_count"`
			CountedUntilMillis int64 `json:"as_of_millis"`
		} `json:"current_epoch"`
		Block *struct {
			Epoch              int64 `json:"epoch"`
			SharedBytes        int64 `json:"served_byte_count"`
			CountedUntilMillis int64 `json:"as_of_millis"`
		} `json:"current_block"`
	}
	path := "/account/epochs?" + url.Values{"limit": {strconv.Itoa(limit)}}.Encode()
	if err := client.do(ctx, call{method: http.MethodGet, path: path, repeatable: true}, &answer); err != nil {
		return Epochs{}, err
	}
	settled, err := answer.Epochs.all("what you have earned")
	if err != nil {
		return Epochs{}, err
	}
	var epochs Epochs
	for _, sent := range settled {
		epoch := Epoch{Number: sent.Number, End: time.UnixMilli(sent.EndMillis), SharedBytes: sent.SharedBytes}
		switch {
		case sent.Amount != nil:
			earned, err := parseAlpha(*sent.Amount)
			if err != nil {
				return Epochs{}, err
			}
			epoch.Earned = &earned
		case sent.ShareBPS == 0 && sent.SharedBytes == 0:
			// The first epochs have only a share of the total, not an amount. It is
			// in whole hundredths of a percent, so a share of 0 can be a small one.
			epoch.Earned = new(Alpha)
		}
		epochs.Settled = append(epochs.Settled, epoch)
	}
	if open := answer.Open; open != nil {
		epochs.Open = &OpenEpoch{
			Number: open.Number, Start: time.UnixMilli(open.StartMillis), End: time.UnixMilli(open.EndMillis),
			SharedBytes: open.SharedBytes, CountedUntil: time.UnixMilli(open.CountedUntilMillis),
		}
	}
	if block := answer.Block; block != nil {
		epochs.Block = &OpenBlock{
			Epoch: block.Epoch, SharedBytes: block.SharedBytes, CountedUntil: time.UnixMilli(block.CountedUntilMillis),
		}
	}
	return epochs, nil
}

// Wallet is a Bittensor wallet that is connected to an account or to one of its
// devices.
type Wallet struct {
	Address string `json:"coldkey_ss58"`
	// Scope says what the wallet's owner agreed that it is paid for. Without
	// that, URnetwork doesn't pay it.
	Scope string `json:"consent_scope"`
	// ThroughEpoch is the last epoch that the owner agreed to. It is 0 when
	// URnetwork doesn't say. An agreement that has run out stays in the list.
	ThroughEpoch int64 `json:"through_epoch"`
}

// PaidThrough returns the last epoch that URnetwork pays the wallet for. It is 0
// for a wallet that is never paid.
func (wallet Wallet) PaidThrough() int64 {
	switch {
	case wallet.Scope == "":
		return 0
	case wallet.ThroughEpoch == 0:
		return math.MaxInt64
	}
	return wallet.ThroughEpoch
}

// Wallets returns every wallet of the account. The same address can be there
// more than once.
func (client *Client) Wallets(ctx context.Context) ([]Wallet, error) {
	var answer struct {
		Wallets list[Wallet] `json:"wallets"`
	}
	err := client.do(ctx, call{method: http.MethodGet, path: "/sn/wallet", repeatable: true}, &answer)
	if err != nil {
		return nil, err
	}
	return answer.Wallets.all("which wallets you have")
}

// WalletBalance is what URnetwork owes and has paid to one wallet, or to several
// together.
type WalletBalance struct {
	// Claimed has been paid to the wallet.
	Claimed Alpha
	// Claimable waits for the wallet's owner to collect it.
	Claimable Alpha
	// Confirming has been decided, but can't be collected yet.
	Confirming Alpha
}

// Add returns two balances together.
func (balance WalletBalance) Add(other WalletBalance) WalletBalance {
	return WalletBalance{
		Claimed:    balance.Claimed + other.Claimed,
		Claimable:  balance.Claimable + other.Claimable,
		Confirming: balance.Confirming + other.Confirming,
	}
}

// WalletBalance returns the balance of the wallet with this address.
func (client *Client) WalletBalance(ctx context.Context, address string) (WalletBalance, error) {
	var answer struct {
		Accounts list[struct {
			// Every amount counts from the beginning.
			Earned  string  `json:"cumulative"`
			Claimed string  `json:"claimed"`
			Pending *string `json:"pending_cumulative"`
		}] `json:"accounts"`
		Unavailable list[struct{}] `json:"unavailable_pools"`
	}
	// Without partial, URnetwork leaves out some of what it can't read without
	// saying so.
	path := "/sn/ledger/account?" + url.Values{"coldkey": {address}, "partial": {"true"}}.Encode()
	if err := client.do(ctx, call{method: http.MethodGet, path: path, repeatable: true}, &answer); err != nil {
		return WalletBalance{}, err
	}
	if !answer.Accounts.found || !answer.Unavailable.found || len(answer.Unavailable.items) > 0 {
		return WalletBalance{}, errors.New("URnetwork can't read all of it right now")
	}
	var balance WalletBalance
	for _, account := range answer.Accounts.items {
		earned, err := parseAlpha(account.Earned)
		if err != nil {
			return WalletBalance{}, err
		}
		claimed, err := parseAlpha(account.Claimed)
		if err != nil {
			return WalletBalance{}, err
		}
		pending := earned
		if account.Pending != nil {
			if pending, err = parseAlpha(*account.Pending); err != nil {
				return WalletBalance{}, err
			}
		}
		balance = balance.Add(WalletBalance{
			Claimed: claimed, Claimable: max(0, earned-claimed), Confirming: max(0, pending-earned),
		})
	}
	return balance, nil
}
