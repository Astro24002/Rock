package account

import (
	"context"
	"errors"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

type SecurityPolicy struct {
	SessionHours, MinPasswordLength, MaxFailedAttempts, LockoutMinutes int
}

var ErrPolicyUnavailable = errors.New("account security policy unavailable")

type SecurityReader interface {
	AccountSecurity(context.Context) (SecurityPolicy, error)
}

func DefaultSecurityPolicy() SecurityPolicy {
	return SecurityPolicy{SessionHours: 24, MinPasswordLength: 8, MaxFailedAttempts: 5, LockoutMinutes: 15}
}

// Standalone stores use the baseline. A configured source must never silently
// downgrade policy on read failure or malformed settings.
func Security(ctx context.Context, store any) (SecurityPolicy, error) {
	reader, ok := store.(SecurityReader)
	if !ok {
		return DefaultSecurityPolicy(), nil
	}
	p, err := reader.AccountSecurity(ctx)
	if err != nil || p.SessionHours < 1 || p.SessionHours > 24 || p.MinPasswordLength < 8 || p.MinPasswordLength > 64 || p.MaxFailedAttempts < 1 || p.MaxFailedAttempts > 5 || p.LockoutMinutes < 15 || p.LockoutMinutes > 1440 {
		return SecurityPolicy{}, ErrPolicyUnavailable
	}
	return p, nil
}

func (p SecurityPolicy) ValidatePassword(password string) error {
	if !utf8.ValidString(password) || len(password) > MaxPasswordBytes || utf8.RuneCountInString(password) < p.MinPasswordLength {
		return ErrInvalidInput
	}
	var letter, digit bool
	for _, v := range password {
		letter = letter || unicode.IsLetter(v)
		digit = digit || unicode.IsDigit(v)
	}
	if !letter || !digit {
		return ErrInvalidInput
	}
	return nil
}

type Client struct{ Device, IP, RequestID string }
type clientKey struct{}

func WithClient(ctx context.Context, client Client) context.Context {
	return context.WithValue(ctx, clientKey{}, client)
}
func ClientFrom(ctx context.Context) Client { v, _ := ctx.Value(clientKey{}).(Client); return v }

// The SQL store serializes outcomes by credential generation. The small Store
// interface remains usable by the standalone challenge and bootstrap tests.
type LoginStore interface {
	RecordLoginAttempt(context.Context, uuid.UUID, int, bool, SecurityPolicy, time.Time) error
	RotatePassword(context.Context, Session, string, *[32]byte) error
}
