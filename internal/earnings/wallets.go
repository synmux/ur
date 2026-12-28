package earnings

import (
	"context"
	"slices"

	"github.com/synmux/ur/internal/api"
)

// Wallets is what an account's wallets hold together.
type Wallets struct {
	api.WalletBalance
	// AnyConnected says that the account has a wallet, whether or not it is paid.
	AnyConnected bool
	// PaidThrough is the last epoch that one of them is paid for. It is 0 when
	// none of them ever is.
	PaidThrough int64
}

// ArePaidIn reports whether one of the wallets receives what is earned in an
// epoch. Without one, sharing earns nothing. It doesn't look at when an agreement
// begins, because URnetwork lists only the newest, and the one before it applies
// until then.
func (wallets Wallets) ArePaidIn(epoch int64) bool {
	return wallets.PaidThrough > 0 && epoch <= wallets.PaidThrough
}

// ReadWallets adds up the wallets that are connected to an account. The balances
// are those of the wallets, so when several accounts use one wallet, they include
// what the other accounts earned. A wallet that was connected before isn't
// included, so the weeks can add up to more.
func ReadWallets(ctx context.Context, client *api.Client) (Wallets, error) {
	connected, err := client.Wallets(ctx)
	if err != nil {
		return Wallets{}, err
	}
	var total Wallets
	var added []string
	for _, wallet := range connected {
		if wallet.Address == "" {
			continue
		}
		total.AnyConnected = true
		total.PaidThrough = max(total.PaidThrough, wallet.PaidThrough())
		// One wallet is usually connected to several devices.
		if slices.Contains(added, wallet.Address) {
			continue
		}
		added = append(added, wallet.Address)
		balance, err := client.WalletBalance(ctx, wallet.Address)
		if err != nil {
			return Wallets{}, err
		}
		total.WalletBalance = total.Add(balance)
	}
	return total, nil
}
