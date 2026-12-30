package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func accountContext(c *gin.Context) context.Context {
	peer, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		peer = c.Request.RemoteAddr
	}
	client := account.Client{Device: deviceLabel(c.Request.UserAgent()), RequestID: requestIDFrom(c)}
	if ip := net.ParseIP(peer); ip != nil {
		client.IP = ip.String()
	}
	return account.WithClient(c.Request.Context(), client)
}

// User-Agent is an untrusted display hint; only fixed labels leave this function.
func deviceLabel(ua string) string {
	label := func(fallback string, options ...string) string {
		for i := 0; i < len(options); i += 2 {
			if strings.Contains(ua, options[i]) {
				return options[i+1]
			}
		}
		return fallback
	}
	browser := label("Browser", "Edg/", "Edge", "Firefox/", "Firefox", "FxiOS/", "Firefox", "Chrome/", "Chrome", "CriOS/", "Chrome", "Safari/", "Safari")
	platform := label("", "Android", "Android", "iPhone", "iPhone", "iPad", "iPad", "Windows", "Windows", "Macintosh", "macOS", "Linux", "Linux")
	if platform == "" {
		return browser
	}
	return browser + " / " + platform
}

func accountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, account.ErrInvalidSession):
		writeError(c, 401, "AUTHENTICATION_REQUIRED", "login required")
	case errors.Is(err, team.ErrPlatformRoleRequired):
		writeError(c, 403, "PLATFORM_ROLE_REQUIRED", "platform administrator required")
	case errors.Is(err, persistence.ErrSelfDisable):
		writeError(c, 403, "SELF_DISABLE", "cannot disable own account")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "ACCOUNT_NOT_FOUND", "account or session not found")
	case errors.Is(err, persistence.ErrLastAdmin):
		writeError(c, 409, "LAST_PLATFORM_ADMIN", "at least one administrator is required")
	case errors.Is(err, persistence.ErrAccountVersion):
		writeError(c, 409, "CONCURRENT_MODIFICATION", "account changed")
	case errors.Is(err, persistence.ErrOperationIdempotencyConflict):
		writeError(c, 409, "IDEMPOTENCY_CONFLICT", "idempotency key already used")
	case errors.Is(err, account.ErrInvalidInput), errors.Is(err, command.ErrInvalidCommand):
		writeError(c, 422, "INVALID_ACCOUNT_INPUT", "invalid account input or password policy violation")
	default:
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "account service unavailable")
	}
}

type accountLifecycle struct {
	handlers
	repo *persistence.Repository
}

func registerAccountLifecycle(admin, authenticated *gin.RouterGroup, h handlers) {
	repo, _ := h.accountDirectory.(*persistence.Repository)
	a := accountLifecycle{handlers: h, repo: repo}
	ready := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if repo == nil {
			accountError(c, account.ErrPolicyUnavailable)
			c.Abort()
			return
		}
		c.Next()
	}
	users := admin.Group("/users/:id", ready)
	users.GET("", a.detail)
	users.PATCH("", idempotencyKeyMiddleware(), a.update("user.update"))
	users.POST("/reset-password", idempotencyKeyMiddleware(), a.update("user.reset_password"))
	users.POST("/end-protection", idempotencyKeyMiddleware(), a.update("user.end_protection"))
	users.POST("/revoke-sessions", idempotencyKeyMiddleware(), a.update("user.revoke_sessions"))
	sessions := authenticated.Group("/me/sessions", ready)
	sessions.GET("", a.devices)
	sessions.DELETE("/:id", idempotencyKeyMiddleware(), a.revoke)
	sessions.POST("/revoke-others", idempotencyKeyMiddleware(), a.revoke)
}

func (a accountLifecycle) detail(c *gin.Context) {
	id, err := commandPathID(c.Param("id"))
	if err != nil {
		accountError(c, account.ErrInvalidInput)
		return
	}
	detail, err := a.repo.AccountDetail(c.Request.Context(), id, a.clock.Now().UTC())
	if err != nil {
		accountError(c, err)
		return
	}
	writeSuccess(c, 200, detail)
}

func (a accountLifecycle) update(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := commandPathID(c.Param("id"))
		if err != nil {
			accountError(c, account.ErrInvalidInput)
			return
		}
		actor := sessionFrom(c).User.ID
		ctx := accountContext(c)
		var patch persistence.AccountUpdate
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		switch action {
		case "user.update":
			if decodeCommand(c, &patch) != nil || patch.DisplayName == nil && patch.Status == nil && patch.PlatformAdmin == nil {
				accountError(c, account.ErrInvalidInput)
				return
			}
			if patch.DisplayName != nil {
				name := strings.TrimSpace(*patch.DisplayName)
				if name == "" || len(name) > 200 {
					accountError(c, account.ErrInvalidInput)
					return
				}
				patch.DisplayName = &name
			}
		case "user.reset_password", "user.end_protection":
			var input struct {
				ExpectedVersion int  `json:"expected_version"`
				Confirm         bool `json:"confirm"`
			}
			if decodeCommand(c, &input) != nil || !input.Confirm || input.ExpectedVersion < 1 {
				accountError(c, account.ErrInvalidInput)
				return
			}
			patch.ExpectedVersion = input.ExpectedVersion
		default:
			var input struct {
				ExpectedVersion int `json:"expected_version"`
			}
			if decodeCommand(c, &input) != nil {
				accountError(c, account.ErrInvalidInput)
				return
			}
			patch.ExpectedVersion = input.ExpectedVersion
		}
		result, err := a.repo.UpdateAccount(ctx, actor, id, idempotencyKeyFrom(c), action, patch, a.clock.Now().UTC())
		if err != nil {
			accountError(c, err)
			return
		}
		if actor == id && action != "user.update" {
			a.browserCookie(c, "", 0)
		}
		writeSuccess(c, 200, result)
	}
}

func (a accountLifecycle) devices(c *gin.Context) {
	policy, err := account.Security(c.Request.Context(), a.repo)
	if err != nil {
		accountError(c, err)
		return
	}
	raw, _ := c.Cookie(browserCookie)
	list, err := a.repo.AccountDevices(c.Request.Context(), sessionFrom(c).User.ID, account.HashSession(raw), a.clock.Now().UTC())
	if err != nil {
		accountError(c, err)
		return
	}
	writeSuccess(c, 200, gin.H{"items": list, "min_password_length": policy.MinPasswordLength})
}

func (a accountLifecycle) revoke(c *gin.Context) {
	var id uuid.UUID
	if c.Request.Method == http.MethodDelete {
		var err error
		id, err = commandPathID(c.Param("id"))
		if err != nil {
			accountError(c, account.ErrInvalidInput)
			return
		}
	}
	raw, _ := c.Cookie(browserCookie)
	loggedOut, err := a.repo.RevokeAccountDevices(accountContext(c), sessionFrom(c).User.ID, account.HashSession(raw), id, idempotencyKeyFrom(c), a.clock.Now().UTC())
	if err != nil {
		accountError(c, err)
		return
	}
	if loggedOut {
		a.browserCookie(c, "", 0)
	}
	writeSuccess(c, 200, gin.H{"logged_out": loggedOut})
}
