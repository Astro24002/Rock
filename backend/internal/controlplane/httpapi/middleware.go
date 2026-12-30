package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/identity"
	controlscope "rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

const (
	headerRequestID      = "X-Request-ID"
	headerTraceID        = "X-Trace-ID"
	headerTeamID         = "X-Active-Team-Id"
	headerIdempotencyKey = "Idempotency-Key"

	contextRequestID      = "controlplane.request_id"
	contextErrorCode      = "controlplane.error_code"
	contextTraceID        = "controlplane.trace_id"
	contextSession        = "controlplane.session"
	contextScope          = "controlplane.scope"
	contextIdempotencyKey = "controlplane.idempotency_key"

	maxIdempotencyKeyBytes = 255
)

type session struct {
	Principal authn.Principal
	User      identity.User
}

// Check unknown-length bodies before a handler can commit a command based on
// a valid prefix. Endpoint-specific limits still apply to the replayed body.
func limitRequestBody(c *gin.Context) {
	const limit = 4 << 20
	r := c.Request
	if r.ContentLength >= 0 && r.ContentLength <= limit {
		return
	}
	if r.ContentLength < 0 {
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		r.Body.Close()
		if err != nil {
			writeError(c, 400, "INVALID_BODY", "cannot read request body")
			c.Abort()
			return
		}
		if len(body) <= limit {
			r.Body = io.NopCloser(bytes.NewReader(body))
			return
		}
	}
	writeError(c, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body exceeds 4 MiB")
	c.Abort()
}

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := safeCorrelationID(c.Request.Header.Values(headerRequestID))
		if requestID == "" {
			requestID = uuid.NewString()
		}
		traceID := safeCorrelationID(c.Request.Header.Values(headerTraceID))
		if traceID == "" {
			traceID = requestID
		}
		c.Set(contextRequestID, requestID)
		c.Set(contextTraceID, traceID)
		c.Header(headerRequestID, requestID)
		c.Header(headerTraceID, traceID)
		c.Next()
	}
}

func accessLogMiddleware(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		// Only log the registered pattern. Even an unmatched path may contain secrets.
		route, status, code := c.FullPath(), c.Writer.Status(), c.GetString(contextErrorCode)
		level := slog.LevelInfo
		switch {
		case code == "PANIC" || status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelWarn
		case route == "/healthz" || route == "/readyz",
			strings.HasSuffix(route, ".js"), strings.HasSuffix(route, ".css"), strings.HasSuffix(route, ".woff2"):
			level = slog.LevelDebug
		}
		ctx := c.Request.Context()
		if !log.Enabled(ctx, level) {
			return
		}
		if route == "" {
			route = "unmatched"
		}
		attrs := []slog.Attr{slog.String("method", c.Request.Method), slog.String("route", route), slog.Int("status", status),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
			slog.String("request_id", requestIDFrom(c)), slog.String("trace_id", traceIDFrom(c))}
		if code != "" {
			attrs = append(attrs, slog.String("error_code", code))
		}
		log.LogAttrs(ctx, level, "HTTP request", attrs...)
	}
}

func recoveryMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				if !c.Writer.Written() {
					writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
				}
				c.Set(contextErrorCode, "PANIC")
				c.Abort()
			}
		}()
		c.Next()
	}
}

func authenticationMiddleware(authenticator authn.Authenticator, users IdentityQueries, accounts *account.Service, origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		if accounts != nil {
			if len(values) != 0 {
				writeError(c, 401, "AUTHENTICATION_REQUIRED", "email login required")
				c.Abort()
				return
			}
			raw, _ := c.Cookie(browserCookie)
			principal, err := accounts.Authenticate(c.Request.Context(), raw)
			if errors.Is(err, account.ErrInvalidSession) {
				writeError(c, 401, "AUTHENTICATION_REQUIRED", "login required")
				c.Abort()
				return
			}
			if err != nil {
				writeError(c, 500, "INTERNAL_ERROR", "internal server error")
				c.Abort()
				return
			}
			if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && !requireBrowserMutation(c, origin) {
				c.Abort()
				return
			}
			user, err := users.ResolveActiveUser(c.Request.Context(), principal.Subject)
			if err != nil {
				if errors.Is(err, identity.ErrInactive) || errors.Is(err, identity.ErrNotRegistered) {
					writeError(c, 403, "IDENTITY_INACTIVE", "identity is inactive")
				} else {
					writeError(c, 500, "INTERNAL_ERROR", "internal server error")
				}
				c.Abort()
				return
			}
			c.Set(contextSession, session{Principal: principal, User: user})
			c.Header("Cache-Control", "no-store")
			c.Next()
			return
		}
		if len(values) != 1 {
			writeError(c, http.StatusUnauthorized, "AUTHENTICATION_REQUIRED", "authentication is required")
			c.Abort()
			return
		}
		value := values[0]
		parts := strings.Split(value, " ")
		if len(parts) != 2 || parts[0] != "Bearer" || parts[1] == "" || strings.TrimSpace(parts[1]) != parts[1] {
			writeError(c, http.StatusUnauthorized, "AUTHENTICATION_REQUIRED", "authentication is required")
			c.Abort()
			return
		}

		principal, err := authenticator.Authenticate(c.Request.Context(), parts[1])
		if err != nil {
			if errors.Is(err, authn.ErrInvalidToken) {
				writeError(c, http.StatusUnauthorized, "INVALID_IDENTITY_TOKEN", "identity token is invalid")
			} else {
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
			}
			c.Abort()
			return
		}
		user, err := users.ResolveActiveUser(c.Request.Context(), principal.Subject)
		switch {
		case errors.Is(err, identity.ErrNotRegistered):
			writeError(c, http.StatusForbidden, "IDENTITY_NOT_REGISTERED", "identity is not registered")
			c.Abort()
			return
		case errors.Is(err, identity.ErrInactive):
			writeError(c, http.StatusForbidden, "IDENTITY_INACTIVE", "identity is inactive")
			c.Abort()
			return
		case err != nil:
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
			c.Abort()
			return
		}
		c.Set(contextSession, session{Principal: principal, User: user})
		c.Next()
	}
}

func accountProtection(c *gin.Context) {
	if sessionFrom(c).Principal.ProtectedUntil == nil {
		return
	}
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead:
		if !strings.HasSuffix(c.FullPath(), "/ssh-connection") {
			return
		}
	case http.MethodPost:
		if c.FullPath() == "/v1/me/password" {
			return
		}
	}
	writeError(c, http.StatusForbidden, "ACCOUNT_PROTECTED", "账号处于安全保护期，当前仅可读取。")
	c.Abort()
}

func limitTeamScope(s *controlscope.RequestScope, protected bool) {
	if protected && s.MembershipRole != nil {
		viewer := team.RoleViewer
		s.MembershipRole = &viewer
	}
}

func teamScopeMiddleware(resolver TeamScopeResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values(headerTeamID)
		if len(values) > 1 {
			writeError(c, http.StatusBadRequest, "INVALID_TEAM_CONTEXT", "active team context is invalid")
			c.Abort()
			return
		}
		rawTeamID := ""
		if len(values) == 1 {
			rawTeamID = values[0]
		}
		currentSession := sessionFrom(c)
		resolved, err := resolver.ResolveTeam(c.Request.Context(), controlscope.TeamRequest{
			RequestID: requestIDFrom(c), TraceID: traceIDFrom(c), ActorUserID: currentSession.User.ID,
			HeaderTeamID: rawTeamID, PathTeamID: c.Param("team_id"), AuthenticatedAt: currentSession.Principal.AuthenticatedAt,
		})
		switch {
		case errors.Is(err, controlscope.ErrTeamContextRequired):
			writeError(c, http.StatusBadRequest, "TEAM_CONTEXT_REQUIRED", "active team context is required")
		case errors.Is(err, controlscope.ErrInvalidTeamContext):
			writeError(c, http.StatusBadRequest, "INVALID_TEAM_CONTEXT", "active team context is invalid")
		case errors.Is(err, controlscope.ErrTeamAccessDenied):
			writeError(c, http.StatusForbidden, "TEAM_ACCESS_DENIED", "team access is denied")
		case err != nil:
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		default:
			limitTeamScope(&resolved, currentSession.Principal.ProtectedUntil != nil)
			c.Set(contextScope, resolved)
			c.Next()
			return
		}
		c.Abort()
	}
}

func idempotencyKeyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values(headerIdempotencyKey)
		if len(values) != 1 || values[0] == "" || len(values[0]) > maxIdempotencyKeyBytes || strings.TrimSpace(values[0]) != values[0] {
			writeError(c, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "idempotency key is required")
			c.Abort()
			return
		}
		c.Set(contextIdempotencyKey, values[0])
		c.Next()
	}
}

func platformCommandScopeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(contextScope, platformScope(c))
		c.Next()
	}
}

func requireTeamContextHeader() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values(headerTeamID)
		if len(values) == 0 || (len(values) == 1 && strings.TrimSpace(values[0]) == "") {
			writeError(c, http.StatusBadRequest, "TEAM_CONTEXT_REQUIRED", "active team context is required")
			c.Abort()
			return
		}
		if len(values) != 1 {
			writeError(c, http.StatusBadRequest, "INVALID_TEAM_CONTEXT", "active team context is invalid")
			c.Abort()
			return
		}
		c.Next()
	}
}

// Platform administration submits without a team header. An explicit team
// context must never silently escalate, even for a platform administrator.
func membershipScopeMiddleware(resolver TeamScopeResolver) gin.HandlerFunc {
	teamHandler := teamScopeMiddleware(resolver)
	return func(c *gin.Context) {
		if len(c.Request.Header.Values(headerTeamID)) == 0 {
			c.Set(contextScope, platformScope(c))
			c.Next()
			return
		}
		teamHandler(c)
	}
}

func hasActivePlatformAdmin(ctx context.Context, userID uuid.UUID, platformRoles PlatformRoleReader, clock Clock) (bool, error) {
	if platformRoles == nil || clock == nil {
		return false, nil
	}
	now := clock.Now().UTC()
	binding, err := platformRoles.FindEffectivePlatformAdmin(ctx, userID, now)
	if errors.Is(err, team.ErrPlatformRoleRequired) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return binding.UserID == userID && binding.EffectiveAtTime(now), nil
}

func platformScope(c *gin.Context) controlscope.RequestScope {
	currentSession := sessionFrom(c)
	return controlscope.RequestScope{
		RequestID: requestIDFrom(c), TraceID: traceIDFrom(c), ActorUserID: currentSession.User.ID,
		ScopeType: controlscope.ScopePlatform, AuthenticatedAt: currentSession.Principal.AuthenticatedAt.UTC(),
	}
}

func safeCorrelationID(values []string) string {
	if len(values) != 1 {
		return ""
	}
	value := strings.TrimSpace(values[0])
	if value == "" || len(value) > 128 || strings.ContainsAny(value, "\r\n") {
		return ""
	}
	return value
}

func requestIDFrom(c *gin.Context) string {
	value, _ := c.Get(contextRequestID)
	result, _ := value.(string)
	return result
}

func traceIDFrom(c *gin.Context) string {
	value, _ := c.Get(contextTraceID)
	result, _ := value.(string)
	return result
}

func sessionFrom(c *gin.Context) session {
	value, ok := c.Get(contextSession)
	if !ok {
		panic("authenticated session missing")
	}
	result, ok := value.(session)
	if !ok {
		panic("authenticated session has invalid type")
	}
	return result
}

func scopeFrom(c *gin.Context) controlscope.RequestScope {
	value, ok := c.Get(contextScope)
	if !ok {
		panic("request scope missing")
	}
	result, ok := value.(controlscope.RequestScope)
	if !ok {
		panic("request scope has invalid type")
	}
	return result
}

func idempotencyKeyFrom(c *gin.Context) string {
	value, ok := c.Get(contextIdempotencyKey)
	if !ok {
		panic("idempotency key missing")
	}
	result, ok := value.(string)
	if !ok {
		panic("idempotency key has invalid type")
	}
	return result
}
