package httpapi

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"sync"
	"time"

	"github.com/dchest/captcha"
	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/account"
)

// The single Rock server keeps only short-lived challenges. Restarting it
// invalidates them; the database credential version arbitrates concurrent logins.
type loginHandlers struct {
	handlers
	mu      sync.Mutex
	pending map[[32]byte]initialChange
}

type initialChange struct {
	proof    *account.InitialLogin
	expires  time.Time
	attempts int
	answer   []byte
}

func pictureCaptcha() (answer, png []byte, err error) {
	digits := captcha.RandomDigits(5)
	var image bytes.Buffer
	if _, err := captcha.NewImage(rand.Text(), digits, 150, 48).WriteTo(&image); err != nil {
		return nil, nil, err
	}
	for i := range digits {
		digits[i] += '0'
	}
	return digits, image.Bytes(), nil
}

func (h *loginHandlers) challenge(c *gin.Context, change initialChange, code string) {
	now := h.accounts.Clock.Now()
	if !now.Before(change.expires) || change.attempts <= 0 {
		writeError(c, 401, "CHANGE_EXPIRED", "sign in again")
		return
	}
	token := rand.Text()
	digits, image, err := pictureCaptcha()
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "cannot render captcha")
		return
	}
	change.answer = digits
	h.mu.Lock()
	for key, entry := range h.pending {
		if !now.Before(entry.expires) {
			delete(h.pending, key)
		}
	}
	if len(h.pending) >= 1024 {
		h.mu.Unlock()
		writeError(c, 429, "LOGIN_RATE_LIMITED", "too many pending sign-ins")
		return
	}
	h.pending[account.HashSession(token)] = change
	h.mu.Unlock()
	data := gin.H{"change_token": token, "captcha_png": image, "expires_at": change.expires}
	if code == "" {
		writeSuccess(c, 200, data)
		return
	}
	c.JSON(403, gin.H{"request_id": requestIDFrom(c), "error": errorDetail{Code: code, Message: "change the initial password before signing in"}, "data": data})
}

func (h *loginHandlers) initialPassword(c *gin.Context) {
	var input struct {
		Token    string `json:"change_token"`
		Captcha  string `json:"captcha"`
		Password string `json:"new_password"`
		Refresh  bool   `json:"refresh"`
	}
	if !h.loginInput(c, &input) {
		return
	}
	// Consume before checking the answer. Retries always get a fresh token and image.
	key := account.HashSession(input.Token)
	h.mu.Lock()
	change, ok := h.pending[key]
	delete(h.pending, key)
	h.mu.Unlock()
	if !ok || !h.accounts.Clock.Now().Before(change.expires) {
		writeError(c, 401, "CHANGE_EXPIRED", "sign in again")
		return
	}
	if input.Refresh {
		h.challenge(c, change, "")
		return
	}
	if subtle.ConstantTimeCompare([]byte(input.Captcha), change.answer) != 1 {
		change.attempts--
		h.challenge(c, change, "INVALID_CAPTCHA")
		return
	}
	value, raw, err := h.accounts.CompleteInitialLogin(c.Request.Context(), change.proof, input.Password)
	if errors.Is(err, account.ErrInvalidInput) {
		h.challenge(c, change, "INVALID_NEW_PASSWORD")
		return
	}
	if errors.Is(err, account.ErrInvalidCredentials) {
		writeError(c, 401, "CHANGE_EXPIRED", "sign in again")
		return
	}
	h.finishLogin(c, value, raw, err)
}
