package account

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type policySource struct {
	policy SecurityPolicy
	err    error
}

func (p policySource) AccountSecurity(context.Context) (SecurityPolicy, error) {
	return p.policy, p.err
}

func TestAccountSecurityFallback(t *testing.T) {
	p, err := Security(t.Context(), struct{}{})
	require.NoError(t, err)
	require.Equal(t, SecurityPolicy{SessionHours: 24, MinPasswordLength: 8, MaxFailedAttempts: 5, LockoutMinutes: 15}, p)
	for _, v := range []string{"abcdefgh", "12345678", "abc1234", "口令12345", strings.Repeat("X", 72) + "1"} {
		require.ErrorIs(t, p.ValidatePassword(v), ErrInvalidInput)
	}
	require.NoError(t, p.ValidatePassword("abcdefg1"))
	p.MinPasswordLength = 12
	strong, err := Security(t.Context(), policySource{policy: p})
	require.NoError(t, err)
	require.ErrorIs(t, strong.ValidatePassword("abcdefg1"), ErrInvalidInput)
	for _, src := range []policySource{{policy: p, err: errors.New("offline")}, {}, {policy: SecurityPolicy{SessionHours: 24, MinPasswordLength: 6, MaxFailedAttempts: 5, LockoutMinutes: 15}}} {
		_, err := Security(t.Context(), src)
		require.ErrorIs(t, err, ErrPolicyUnavailable)
	}
}
