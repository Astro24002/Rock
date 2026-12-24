package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/resources"
)

type secretFields struct {
	d       Dependencies
	mu      sync.Mutex
	pending map[[32]byte]fieldChallenge
}

type fieldTarget struct {
	Session                       [32]byte
	Actor, Team, Member, UID      uuid.UUID
	Namespace, Name, Version, Key string
}

type fieldChallenge struct {
	target  fieldTarget
	answer  []byte
	expires time.Time
}

type fieldInput struct {
	Key       string `json:"key"`
	Version   string `json:"resource_version"`
	Challenge string `json:"challenge"`
	Captcha   string `json:"captcha"`
	Password  string `json:"password"`
}

func readFieldTarget(c *gin.Context, input *fieldInput) (fieldTarget, bool) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	s := scopeFrom(c)
	uid, err := uuid.Parse(c.Param("uid"))
	raw, _ := c.Cookie(browserCookie)
	if raw == "" || s.MembershipID == nil || s.ActiveTeamID == nil || err != nil || uid == uuid.Nil || uid.String() != c.Param("uid") ||
		!resourceLabel.MatchString(c.Param("namespace")) || c.Request.URL.RawQuery != "" || decodeCommand(c, input) != nil || input.Key == "" || len(input.Key) > 253 || input.Version == "" {
		writeError(c, 400, "INVALID_SECRET_FIELD", "请刷新 Secret 后重试。")
		return fieldTarget{}, false
	}
	return fieldTarget{account.HashSession(raw), s.ActorUserID, *s.ActiveTeamID, *s.MembershipID, uid, c.Param("namespace"), c.Param("name"), input.Version, input.Key}, true
}

func fieldError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, resources.ErrChanged):
		writeError(c, 409, "RESOURCE_CHANGED", "Secret 已变更，请刷新详情。")
	case errors.Is(err, resources.ErrRBAC), errors.Is(err, resources.ErrDenied), errors.Is(err, errResourceRole), errors.Is(err, errResourceLogin):
		writeError(c, 403, "SECRET_ACCESS_DENIED", "访问权限已变更，请刷新详情。")
	default:
		writeError(c, 503, "SECRET_UNAVAILABLE", "暂时无法读取此字段。")
	}
}

func (h *secretFields) challenge(c *gin.Context) {
	var input fieldInput
	t, ok := readFieldTarget(c, &input)
	if !ok {
		return
	}
	view, err := h.d.Resources.Configuration(c.Request.Context(), t.Team, t.Namespace, "secrets", t.Name, t.UID)
	if err != nil {
		fieldError(c, err)
		return
	}
	if _, exists := view.Data[t.Key]; !exists || t.Version != view.Version {
		fieldError(c, resources.ErrChanged)
		return
	}
	if err := recheckResourceScope(c, h.d, scopeFrom(c)); err != nil {
		fieldError(c, err)
		return
	}
	digits, image, err := pictureCaptcha()
	if err != nil {
		fieldError(c, err)
		return
	}
	id := rand.Text()
	now := h.d.Accounts.Clock.Now()
	h.mu.Lock()
	for k, v := range h.pending {
		if v.target.Session == t.Session || !now.Before(v.expires) {
			delete(h.pending, k)
		}
	}
	if len(h.pending) >= 1024 {
		h.mu.Unlock()
		writeError(c, 429, "SECRET_CHALLENGE_LIMIT", "验证请求过多，请稍后重试。")
		return
	}
	h.pending[account.HashSession(id)] = fieldChallenge{t, digits, now.Add(2 * time.Minute)}
	h.mu.Unlock()
	writeSuccess(c, 200, gin.H{"challenge": id, "captcha_png": image})
}

// Consume first, even on wrong answers. The login captcha and this proof are not interchangeable.
func (h *secretFields) consume(t fieldTarget, input fieldInput) bool {
	id := account.HashSession(input.Challenge)
	h.mu.Lock()
	entry, ok := h.pending[id]
	delete(h.pending, id)
	h.mu.Unlock()
	return ok && entry.target == t && h.d.Accounts.Clock.Now().Before(entry.expires) && subtle.ConstantTimeCompare(entry.answer, []byte(input.Captcha)) == 1
}

func (h *secretFields) reveal(c *gin.Context) {
	var input fieldInput
	t, ok := readFieldTarget(c, &input)
	if !ok {
		return
	}
	defer func() {
		slog.Info("secret field access", "actor_id", t.Actor, "team_id", t.Team, "secret_uid", t.UID, "status", c.Writer.Status(), "request_id", requestIDFrom(c))
	}()
	ctx := c.Request.Context()
	if !h.consume(t, input) {
		writeError(c, 422, "INVALID_CAPTCHA", "图形验证码错误或已过期，请重新输入。")
		return
	}
	_, err := h.d.Accounts.VerifyPassword(ctx, sessionFrom(c).User, input.Password)
	input.Password = ""
	if err != nil {
		writeError(c, 422, "INVALID_PASSWORD", "登录密码验证失败，请重新输入。")
		return
	}
	value, err := h.d.Resources.SecretField(ctx, t.Team, t.Namespace, t.Name, t.UID, t.Version, t.Key)
	if err == nil {
		err = recheckResourceScope(c, h.d, scopeFrom(c))
	}
	if err != nil {
		fieldError(c, err)
		return
	}
	writeSuccess(c, 200, value)
}
