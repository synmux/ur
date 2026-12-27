package earnings

import (
	"context"
	"slices"

	"github.com/synmux/ur/internal/api"
)

// Wallets is what an account's wallets hold together.
type Wallets struct {
	api.WalletBalance
	// ArePaid says that at least one of them receives what the account earns.
	// Without one, sharing earns nothing.
	ArePaid bool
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
		total.ArePaid = total.ArePaid || wallet.IsPaid()
		// One wallet is usually connected to several devices.
		if wallet.Address == "" || slices.Contains(added, wallet.Address) {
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
