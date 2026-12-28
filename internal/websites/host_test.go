package websites

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestOnlyKnownAnswersLetAnAddressThrough(test *testing.T) {
	for _, known := range []struct {
		answer error
		want   bool
	}{
		{nil, false},
		{&connect.ProviderDialRefusedError{Reason: connect.SecurityPolicyReasonProviderLocal}, false},
		{&connect.ProviderDialRefusedError{Reason: connect.SecurityPolicyReasonProviderLocalUnknown}, false},
		{&connect.ProviderDialRefusedError{Reason: connect.SecurityPolicyReasonNotPublic}, true},
		{fmt.Errorf("in the way: %w", &connect.ProviderDialRefusedError{Reason: connect.SecurityPolicyReasonNotPublic}), true},
		{&connect.ProviderDialRefusedError{Reason: connect.SecurityPolicyReasonUnknown}, true},
		{errors.New("something else"), true},
	} {
		if got := meansLocal(known.answer); got != known.want {
			test.Errorf("meansLocal(%v) = %t, want %t", known.answer, got, known.want)
		}
	}
}
