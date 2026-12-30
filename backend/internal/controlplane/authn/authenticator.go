package authn

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrInvalidToken = errors.New("invalid identity token")

type Principal struct {
	ProtectedUntil  *time.Time
	Subject         uuid.UUID
	Email           string
	AuthenticatedAt time.Time
	ExpiresAt       time.Time
}

type Authenticator interface {
	Authenticate(context.Context, string) (Principal, error)
}
