package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

const browserCookie = "rock_session"

type AccountQueries interface {
	SetDefaultTeam(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	PlatformOverview(context.Context, time.Time) (persistence.PlatformOverview, error)
	ListAccountUsers(context.Context, string, int, time.Time) ([]persistence.AccountUser, error)
	ListAccountTeams(context.Context) ([]team.Team, error)
	ListAccountMemberships(context.Context, uuid.UUID) ([]persistence.AccountMembership, error)
}
type AccountCommands interface {
	CreateUser(context.Context, command.Actor, string, command.CreateUser) (operation.Operation, error)
}

func requireBrowserMutation(c *gin.Context, origin string) bool {
	if origin != "" && (len(c.Request.Header.Values("Origin")) != 1 || c.GetHeader("Origin") != origin) {
		writeError(c, 403, "INVALID_ORIGIN", "configured platform origin required")
		return false
	}
	site := c.GetHeader("Sec-Fetch-Site")
	if c.GetHeader("X-Rock-CSRF") != "1" || (site != "" && site != "same-origin" && site != "none") {
		writeError(c, 403, "INVALID_CSRF", "browser request verification failed")
		return false
	}
	return true
}

func (h handlers) browserCookie(c *gin.Context, raw string, lifetime time.Duration) {
	// Behind TLS termination the browser's HTTPS origin can only tighten cookie policy.
	secure := c.Request.TLS != nil || strings.HasPrefix(h.publicOrigin, "https://") || strings.HasPrefix(c.GetHeader("Origin"), "https://")
	cookie := &http.Cookie{Name: browserCookie, Value: raw, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: int(lifetime.Seconds())}
	if raw == "" {
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(1, 0)
	}
	http.SetCookie(c.Writer, cookie)
}
func (h *loginHandlers) loginInput(c *gin.Context, input any) bool {
	c.Request = c.Request.WithContext(accountContext(c))
	c.Header("Cache-Control", "no-store")
	if h.accounts == nil {
		writeError(c, 503, "LOGIN_UNAVAILABLE", "login is unavailable")
		return false
	}
	if !requireBrowserMutation(c, h.publicOrigin) {
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if decodeCommand(c, input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid login input")
		return false
	}
	return true
}

func (h *loginHandlers) login(c *gin.Context) {
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !h.loginInput(c, &input) {
		return
	}
	value, raw, err := h.accounts.Login(c.Request.Context(), input.Email, input.Password)
	input.Password = ""
	var proof *account.InitialLogin
	if errors.As(err, &proof) {
		c.Set(contextErrorCode, "PASSWORD_CHANGE_REQUIRED")
		h.challenge(c, initialChange{proof: proof, expires: h.accounts.Clock.Now().Add(5 * time.Minute), attempts: 5}, "PASSWORD_CHANGE_REQUIRED")
		return
	}
	h.finishLogin(c, value, raw, err)
}

func (h handlers) finishLogin(c *gin.Context, value account.Session, raw string, err error) {
	if errors.Is(err, account.ErrPolicyUnavailable) {
		accountError(c, err)
		return
	}
	if errors.Is(err, account.ErrInvalidCredentials) {
		writeError(c, 401, "INVALID_CREDENTIALS", "email or password is incorrect")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	if old, err := c.Cookie(browserCookie); err == nil {
		if err := h.accounts.Store.DeleteBrowserSession(c.Request.Context(), account.HashSession(old)); err != nil {
			writeError(c, 500, "INTERNAL_ERROR", "internal server error")
			return
		}
	}
	h.browserCookie(c, raw, value.ExpiresAt.Sub(value.CreatedAt))
	writeSuccess(c, 200, gin.H{"session_id": value.ID, "expires_at": value.ExpiresAt})
}

func (h handlers) setDefaultTeam(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.accountDirectory == nil {
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "account directory unavailable")
		return
	}
	var input struct {
		TeamID uuid.UUID `json:"team_id"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if decodeCommand(c, &input) != nil || input.TeamID == uuid.Nil {
		writeError(c, 400, "INVALID_COMMAND", "team id required")
		return
	}
	err := h.accountDirectory.SetDefaultTeam(c.Request.Context(), sessionFrom(c).User.ID, input.TeamID, h.clock.Now().UTC())
	if errors.Is(err, team.ErrAccessDenied) {
		writeError(c, 403, "TEAM_ACCESS_DENIED", "active membership required")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, 200, gin.H{"team_id": input.TeamID})
}
func (h handlers) browserSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.accounts == nil {
		writeError(c, 401, "AUTHENTICATION_REQUIRED", "login required")
		return
	}
	raw, _ := c.Cookie(browserCookie)
	value, err := h.accounts.Resolve(c.Request.Context(), raw)
	if errors.Is(err, account.ErrInvalidSession) {
		writeError(c, 401, "AUTHENTICATION_REQUIRED", "login required")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, 200, gin.H{"session_id": value.ID, "expires_at": value.ExpiresAt})
}
func (h handlers) logout(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireBrowserMutation(c, h.publicOrigin) {
		return
	}
	if h.accounts != nil {
		if raw, err := c.Cookie(browserCookie); err == nil {
			if err := h.accounts.Store.DeleteBrowserSession(accountContext(c), account.HashSession(raw)); err != nil {
				writeError(c, 500, "INTERNAL_ERROR", "internal server error")
				return
			}
		}
	}
	h.browserCookie(c, "", 0)
	writeSuccess(c, 200, gin.H{"logged_out": true})
}
func (h handlers) changePassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.accounts == nil {
		writeError(c, 503, "LOGIN_UNAVAILABLE", "login is unavailable")
		return
	}
	var input struct {
		Current string `json:"current_password"`
		Next    string `json:"new_password"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid password input")
		return
	}
	old, _ := c.Cookie(browserCookie)
	value, raw, err := h.accounts.ChangePassword(accountContext(c), sessionFrom(c).User, input.Current, input.Next, old)
	input.Current, input.Next = "", ""
	if errors.Is(err, account.ErrInvalidCredentials) {
		writeError(c, 401, "INVALID_CREDENTIALS", "current password is incorrect")
		return
	}
	if err != nil {
		accountError(c, err)
		return
	}
	h.browserCookie(c, raw, value.ExpiresAt.Sub(value.CreatedAt))
	writeSuccess(c, 200, gin.H{"login_required": false, "session_id": value.ID, "expires_at": value.ExpiresAt})
}
func (h handlers) requirePlatformAdmin(c *gin.Context) {
	allowed, err := hasActivePlatformAdmin(c.Request.Context(), sessionFrom(c).User.ID, h.platformRoles, h.clock)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		c.Abort()
		return
	}
	if !allowed {
		writeError(c, 403, "PLATFORM_ROLE_REQUIRED", "platform administrator required")
		c.Abort()
		return
	}
	if h.accountDirectory == nil {
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "user administration unavailable")
		c.Abort()
		return
	}
	c.Next()
}

func (h handlers) adminOverview(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	overview, err := h.accountDirectory.PlatformOverview(c.Request.Context(), h.clock.Now().UTC())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, http.StatusOK, overview)
}

func (h handlers) listAccountUsers(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		var err error
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > 1000000 {
			writeError(c, 400, "INVALID_COMMAND", "invalid offset")
			return
		}
	}
	query := c.Query("q")
	if len(query) > 200 {
		writeError(c, 400, "INVALID_COMMAND", "query is too long")
		return
	}
	role, status := c.Query("role"), c.Query("status")
	if role != "" && role != "platform_admin" && role != "user" || status != "" && status != "active" && status != "disabled" && status != "suspended" {
		accountError(c, account.ErrInvalidInput)
		return
	}
	var values []persistence.AccountUser
	var err error
	if repo, ok := h.accountDirectory.(*persistence.Repository); ok {
		values, err = repo.FilterAccountUsers(c.Request.Context(), query, role, status, offset, h.clock.Now().UTC())
	} else if role == "" && status == "" {
		values, err = h.accountDirectory.ListAccountUsers(c.Request.Context(), query, offset, h.clock.Now().UTC())
	} else {
		accountError(c, account.ErrPolicyUnavailable)
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	more := len(values) > 50
	if more {
		values = values[:50]
	}
	if values == nil {
		values = []persistence.AccountUser{}
	}
	policy, err := account.Security(c.Request.Context(), h.accountDirectory)
	if err != nil {
		accountError(c, err)
		return
	}
	writeSuccess(c, 200, gin.H{"items": values, "has_more": more, "offset": offset, "min_password_length": policy.MinPasswordLength})
}
func (h handlers) listAccountTeams(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	values, err := h.accountDirectory.ListAccountTeams(c.Request.Context())
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]gin.H, 0, len(values))
	for _, value := range values {
		result = append(result, gin.H{"id": value.ID, "name": value.Name, "slug": value.Slug, "status": value.Status, "version": value.ConfigVersion, "note": value.Note})
	}
	writeSuccess(c, 200, result)
}
func (h handlers) listAccountMemberships(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid team")
		return
	}
	values, err := h.accountDirectory.ListAccountMemberships(c.Request.Context(), id)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	if values == nil {
		values = []persistence.AccountMembership{}
	}
	writeSuccess(c, 200, values)
}
func (h handlers) createAccountUser(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.accountCommands == nil {
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "user administration unavailable")
		return
	}
	var input struct {
		TeamID      uuid.UUID   `json:"team_id"`
		Roles       []team.Role `json:"roles"`
		Role        team.Role   `json:"role"`
		Email       string      `json:"email"`
		DisplayName string      `json:"display_name"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid user input")
		return
	}
	if input.Roles != nil && input.Role != "" {
		writeError(c, 400, "INVALID_COMMAND", "specify roles only")
		return
	}
	if input.Roles == nil && input.Role != "" {
		input.Roles = []team.Role{input.Role}
	}
	if input.TeamID == uuid.Nil && len(input.Roles) > 0 || input.TeamID != uuid.Nil && !team.Roles(input.Roles...).Valid() {
		accountError(c, account.ErrInvalidInput)
		return
	}
	op, err := h.accountCommands.CreateUser(accountContext(c), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CreateUser{TeamID: input.TeamID, Role: team.Roles(input.Roles...), Email: input.Email, DisplayName: input.DisplayName})
	if errors.Is(err, account.ErrEmailExists) || op.ErrorCode == "ACCOUNT_EXISTS" {
		writeError(c, 409, "ACCOUNT_EXISTS", "email already exists")
		return
	}
	if errors.Is(err, account.ErrPolicyUnavailable) || errors.Is(err, account.ErrInvalidInput) || errors.Is(err, command.ErrInvalidCommand) || errors.Is(err, team.ErrPlatformRoleRequired) {
		accountError(c, err)
		return
	}
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"operation_id": op.ID, "user_id": op.TargetUserID})
}

// Bound password work by direct peer address; forwarded headers are not trusted.
func loginRateLimit() gin.HandlerFunc {
	return passwordRateLimit(func(c *gin.Context) string {
		peer, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			return c.Request.RemoteAddr
		}
		return peer
	})
}

func passwordRateLimit(key func(*gin.Context) string) gin.HandlerFunc {
	type bucket struct {
		count int
		until time.Time
	}
	var mu sync.Mutex
	entries := map[string]bucket{}
	return func(c *gin.Context) {
		peer := key(c)
		now := time.Now()
		mu.Lock()
		for key, value := range entries {
			if !value.until.After(now) {
				delete(entries, key)
			}
		}
		entry := entries[peer]
		if entry.count >= 10 || entry.count == 0 && len(entries) >= 4096 {
			mu.Unlock()
			c.Header("Retry-After", "300")
			writeError(c, 429, "LOGIN_RATE_LIMITED", "too many login attempts")
			c.Abort()
			return
		}
		if entry.count == 0 {
			entry.until = now.Add(5 * time.Minute)
		}
		entry.count++
		entries[peer] = entry
		mu.Unlock()
		c.Next()
	}
}
