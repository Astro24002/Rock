package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

type handlers struct {
	teams     TeamQueries
	readiness Readiness
	commands  Commands
}

type userDTO struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

type teamMembershipDTO struct {
	TeamID       string `json:"team_id"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	MembershipID string `json:"membership_id"`
	Role         string `json:"role"`
}

func (h handlers) health(c *gin.Context) {
	writeSuccess(c, http.StatusOK, gin.H{"status": "ok"})
}

func (h handlers) ready(c *gin.Context) {
	if err := h.readiness.Ping(c.Request.Context()); err != nil {
		writeError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "service is unavailable")
		return
	}
	writeSuccess(c, http.StatusOK, gin.H{"status": "ready"})
}

func (h handlers) me(c *gin.Context) {
	user := sessionFrom(c).User
	writeSuccess(c, http.StatusOK, userDTO{
		ID: user.ID.String(), Email: user.Email, DisplayName: user.DisplayName, Status: string(user.Status),
	})
}

func (h handlers) myTeams(c *gin.Context) {
	currentSession := sessionFrom(c)
	contexts, err := h.teams.ListEffectiveMemberships(c.Request.Context(), currentSession.User.ID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]teamMembershipDTO, 0, len(contexts))
	for i := range contexts {
		result = append(result, membershipDTO(contexts[i]))
	}
	writeSuccess(c, http.StatusOK, result)
}

func (h handlers) teamContext(c *gin.Context) {
	resolvedScope := scopeFrom(c)
	if resolvedScope.ActiveTeamID == nil || resolvedScope.MembershipID == nil || resolvedScope.MembershipRole == nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	context, err := h.teams.ResolveEffectiveMembership(c.Request.Context(), resolvedScope.ActorUserID, *resolvedScope.ActiveTeamID)
	if errors.Is(err, team.ErrAccessDenied) {
		writeError(c, http.StatusForbidden, "TEAM_ACCESS_DENIED", "team access is denied")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	if context.Membership.ID != *resolvedScope.MembershipID || context.Membership.Role != *resolvedScope.MembershipRole {
		writeError(c, http.StatusForbidden, "TEAM_ACCESS_DENIED", "team access is denied")
		return
	}
	writeSuccess(c, http.StatusOK, membershipDTO(context))
}

func membershipDTO(context team.MembershipContext) teamMembershipDTO {
	return teamMembershipDTO{
		TeamID: context.Team.ID.String(), Slug: context.Team.Slug, Name: context.Team.Name,
		Status: string(context.Team.Status), MembershipID: context.Membership.ID.String(), Role: string(context.Membership.Role),
	}
}

type operationDTO struct {
	OperationID string `json:"operation_id"`
}

type grantMembershipRequest struct {
	UserID      uuid.UUID  `json:"user_id"`
	Role        team.Role  `json:"role"`
	EffectiveAt *time.Time `json:"effective_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

type revokeMembershipRequest struct {
	ExpectedVersion int `json:"expected_version"`
}

func (h handlers) createTeam(c *gin.Context) {
	var input command.CreateTeam
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.commands.CreateTeam(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), input)
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) grantMembership(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input grantMembershipRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var effectiveAt time.Time
	if input.EffectiveAt != nil {
		effectiveAt = *input.EffectiveAt
	}
	op, err := h.commands.GrantMembership(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.GrantMembership{
		TeamID: teamID, UserID: input.UserID, Role: input.Role, EffectiveAt: effectiveAt, ExpiresAt: input.ExpiresAt,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) revokeMembership(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	membershipID, err := commandPathID(c.Param("membership_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input revokeMembershipRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.commands.RevokeMembership(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RevokeMembership{
		TeamID: teamID, MembershipID: membershipID, ExpectedVersion: input.ExpectedVersion,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func decodeCommand(c *gin.Context, value any) error {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON documents")
		}
		return err
	}
	return nil
}

func commandPathID(raw string) (uuid.UUID, error) {
	value, err := uuid.Parse(raw)
	if err != nil || value == uuid.Nil || value.String() != raw {
		return uuid.Nil, errors.New("invalid path UUID")
	}
	return value, nil
}

func writeCommandError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, command.ErrIdempotencyKeyRequired):
		writeError(c, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "idempotency key is required")
	case errors.Is(err, command.ErrInvalidCommand):
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
	case errors.Is(err, authorization.ErrPlatformRoleRequired):
		writeError(c, http.StatusForbidden, "PLATFORM_ROLE_REQUIRED", "platform admin role is required")
	case errors.Is(err, authorization.ErrTeamAdminRequired):
		writeError(c, http.StatusForbidden, "TEAM_ADMIN_REQUIRED", "team admin membership is required")
	case errors.Is(err, identity.ErrUserNotFound):
		writeError(c, http.StatusNotFound, "USER_NOT_FOUND", "target user is not found")
	case errors.Is(err, command.ErrUserInactive):
		writeError(c, http.StatusForbidden, "USER_INACTIVE", "target user is inactive")
	case errors.Is(err, command.ErrTeamNotFound):
		writeError(c, http.StatusNotFound, "TEAM_NOT_FOUND", "target team is not found")
	case errors.Is(err, command.ErrTeamSlugAlreadyExists):
		writeError(c, http.StatusConflict, "TEAM_SLUG_ALREADY_EXISTS", "team slug already exists")
	case errors.Is(err, command.ErrMembershipAlreadyActive):
		writeError(c, http.StatusConflict, "MEMBERSHIP_ALREADY_ACTIVE", "membership is already active")
	case errors.Is(err, command.ErrMembershipNotActive):
		writeError(c, http.StatusConflict, "MEMBERSHIP_NOT_ACTIVE", "membership is not active")
	case errors.Is(err, command.ErrIdempotencyConflict):
		writeError(c, http.StatusConflict, "OPERATION_IDEMPOTENCY_CONFLICT", "idempotency key conflicts with an existing operation")
	case errors.Is(err, command.ErrConcurrentModification):
		writeError(c, http.StatusConflict, "CONCURRENT_MODIFICATION", "command conflicts with current state")
	default:
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
	return true
}
