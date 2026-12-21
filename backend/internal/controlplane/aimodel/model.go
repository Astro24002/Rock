package aimodel

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
)

var (
	ErrNotFound   = errors.New("model configuration not found")
	ErrUnverified = errors.New("model binding has not passed verification")
	ErrNameExists = errors.New("model configuration name already exists")
	ErrInProgress = errors.New("model check already in progress")
	ErrNoWork     = errors.New("no model check work")
	ErrLeaseLost  = errors.New("model check lease lost")
)

type Provider struct {
	ID           uuid.UUID `json:"id"`
	TeamID       uuid.UUID `json:"team_id"`
	OwnerUserID  uuid.UUID `json:"owner_user_id"`
	Name         string    `json:"name"`
	Protocol     string    `json:"protocol"`
	AuthMode     string    `json:"auth_mode"`
	Endpoint     string    `json:"endpoint"`
	CredentialID uuid.UUID `json:"credential_id"`
	CreatedAt    time.Time `json:"created_at"`
}

type Binding struct {
	ID                   uuid.UUID `json:"id"`
	ProviderID           uuid.UUID `json:"provider_id"`
	TeamID               uuid.UUID `json:"team_id"`
	OwnerUserID          uuid.UUID `json:"owner_user_id"`
	EnvironmentVersionID uuid.UUID `json:"environment_version_id"`
	Name                 string    `json:"name"`
	Tool                 string    `json:"tool"`
	ToolVersion          string    `json:"tool_version"`
	Model                string    `json:"model"`
	CreatedAt            time.Time `json:"created_at"`
}

func ValidName(value string) bool {
	return regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`).MatchString(value)
}
func ValidProtocol(protocol, auth string) bool {
	return (protocol == "openai_responses" && auth == "bearer") || (protocol == "anthropic_messages" && (auth == "api_key" || auth == "bearer"))
}
func Compatible(tool, protocol string) bool {
	return (tool == "codex" && protocol == "openai_responses") || (tool == "claude_code" && protocol == "anthropic_messages")
}
func (b Binding) Validate() error {
	if len(b.ToolVersion) > 80 {
		return errors.New("invalid model tool version")
	}
	if b.ProviderID == uuid.Nil || b.EnvironmentVersionID == uuid.Nil || !ValidName(b.Name) || (b.Tool != "codex" && b.Tool != "claude_code") || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[a-zA-Z0-9.+-]{0,48})$`).MatchString(b.ToolVersion) || len(b.Model) > 200 || strings.TrimSpace(b.Model) != b.Model || !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/+-]*$`).MatchString(b.Model) {
		return errors.New("invalid model binding")
	}
	return nil
}

type Configuration struct {
	Provider Provider `json:"provider"`
	Binding  Binding  `json:"binding"`
}
type Result struct {
	Authentication bool `json:"authentication"`
	Streaming      bool `json:"streaming"`
	ToolCall       bool `json:"tool_call"`
	ErrorHandling  bool `json:"error_handling"`
	CLIReady       bool `json:"cli_ready"`
	CleanupReady   bool `json:"cleanup_ready"`
}

func (r Result) Passed() bool {
	return r.Authentication && r.Streaming && r.ToolCall && r.ErrorHandling && r.CLIReady && r.CleanupReady
}

type Check struct {
	ID                uuid.UUID `json:"id"`
	BindingID         uuid.UUID `json:"binding_id"`
	RequestedByUserID uuid.UUID `json:"requested_by_user_id"`
	Status            string    `json:"status"`
	Phase             string    `json:"phase"`
	ErrorCode         string    `json:"error_code,omitempty"`
	Result            Result    `json:"result"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}
type Claim struct{ MessageID, Token, CheckID uuid.UUID }
type Input struct {
	Claim         Claim `json:"-"`
	Check         Check
	Configuration Configuration
	Version       devenvironment.Version
}
type Failure struct{ Code string }

func (e *Failure) Error() string { return e.Code }
func Fail(code string) error {
	switch code {
	case "MODEL_PROBE_EXECUTION_FAILED", "MODEL_PROBE_RESULT_UNAVAILABLE", "MODEL_PROBE_RESULT_INVALID", "MODEL_CONFIGURATION_INVALID", "MODEL_CONFIGURATION_UNAVAILABLE", "MODEL_OVERRIDE_NOT_ALLOWED", "MODEL_CLI_UNAVAILABLE", "MODEL_CLI_VERSION_MISMATCH", "MODEL_CLI_REQUEST_FAILED", "MODEL_CLI_RESPONSE_INVALID", "MODEL_PROTOCOL_INVALID", "MODEL_ENDPOINT_UNAVAILABLE", "MODEL_AUTHENTICATION_FAILED", "MODEL_REQUEST_REJECTED", "MODEL_RESPONSE_INVALID", "MODEL_STREAM_INVALID", "MODEL_TOOL_CALL_INVALID", "MODEL_TOOL_RESULT_INVALID", "MODEL_ERROR_HANDLING_INVALID", "MODEL_CHECK_TIMEOUT", "MODEL_CHECK_INCOMPLETE", "MODEL_CHECK_NOT_AUTHORIZED", "MODEL_CREDENTIAL_UNAVAILABLE", "MODEL_IMAGE_UNAVAILABLE", "MODEL_CHECK_CLEANUP_FAILED", "MODEL_CHECK_START_FAILED", "MODEL_CONFIGURATION_FAILED", "MODEL_PROBE_FAILED", "MODEL_CHECK_FAILED":
	default:
		code = "MODEL_CHECK_FAILED"
	}
	return &Failure{code}
}

type Store interface {
	ClaimModelCheck(context.Context, time.Time, time.Duration) (Claim, error)
	LoadModelCheck(context.Context, Claim) (Input, error)
	ObserveModelCheck(context.Context, Claim, string, time.Time) error
	FinishModelCheck(context.Context, Claim, Result, string, time.Time) error
	WithWorkspaceExecutionLock(context.Context, uuid.UUID, func() error) error
}
type Checker interface {
	CheckModel(context.Context, Input, func(string) error) (Result, error)
}
type Worker struct {
	Store    Store
	Provider Checker
}

func (w Worker) RunOnce(ctx context.Context) error {
	c, err := w.Store.ClaimModelCheck(ctx, time.Now().UTC(), 3*time.Minute)
	if err != nil {
		return err
	}
	return w.Store.WithWorkspaceExecutionLock(ctx, c.CheckID, func() error {
		in, err := w.Store.LoadModelCheck(ctx, c)
		if err != nil && !errors.Is(err, ErrLeaseLost) {
			if cleaner, ok := w.Provider.(interface {
				CleanupModel(context.Context, uuid.UUID) error
			}); ok {
				clean, cancel := context.WithTimeout(ctx, 25*time.Second)
				cleanupErr := cleaner.CleanupModel(clean, c.CheckID)
				cancel()
				if cleanupErr != nil {
					err = Fail("MODEL_CHECK_CLEANUP_FAILED")
				}
			}
		}
		var result Result
		if err == nil {
			in.Claim = c
			run, cancel := context.WithTimeout(ctx, 2*time.Minute)
			result, err = w.Provider.CheckModel(run, in, func(phase string) error { return w.Store.ObserveModelCheck(run, c, phase, time.Now().UTC()) })
			if run.Err() != nil && ctx.Err() == nil {
				err = Fail("MODEL_CHECK_TIMEOUT")
			}
			cancel()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		code := ""
		if err != nil {
			var failure *Failure
			if !errors.As(err, &failure) {
				return err
			}
			code = failure.Code
		}
		if code == "" && !result.Passed() {
			code = "MODEL_CHECK_INCOMPLETE"
		}
		return w.Store.FinishModelCheck(ctx, c, result, code, time.Now().UTC())
	})
}
