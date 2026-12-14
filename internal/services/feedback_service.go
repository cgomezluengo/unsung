package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

type FeedbackService struct {
	store ports.Store
}

func NewFeedbackService(store ports.Store) *FeedbackService {
	return &FeedbackService{store: store}
}

func (s *FeedbackService) RecordFeedback(ctx context.Context, actor models.ActorContext, claimID uuid.UUID, verdict, reason string) error {
	if actor.Role != models.RoleManager && actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	verdict = strings.TrimSpace(strings.ToLower(verdict))
	reason = strings.TrimSpace(reason)
	if verdict != "accurate" && verdict != "wrong" {
		return fmt.Errorf("%w: verdict must be accurate or wrong", models.ErrInvalidInput)
	}
	if verdict == "wrong" && reason == "" {
		return fmt.Errorf("%w: reason is required when rejecting a claim", models.ErrInvalidInput)
	}

	claim, err := s.store.GetClaim(ctx, actor, claimID)
	if err != nil {
		return err
	}
	if actor.Role == models.RoleManager && claim.TeamID != actor.TeamID {
		return models.ErrForbidden
	}

	now := time.Now().UTC()
	fb := models.ClaimFeedback{
		ID:             uuid.New(),
		ClaimID:        claimID,
		ReadoutID:      claim.ReadoutID,
		Verdict:        verdict,
		Reason:         reason,
		ActorID:        actor.ActorID,
		ImpersonatedBy: actor.ImpersonatedBy,
		OccurredAt:     now,
	}
	if err := s.store.SaveClaimFeedback(ctx, actor, fb); err != nil {
		return err
	}

	subjectID := claim.PersonID
	return s.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "claim_feedback_recorded",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subjectID,
		ResourceType:    "impact_claim",
		ResourceID:      claimID.String(),
		Details: map[string]any{
			"verdict": verdict,
		},
		OccurredAt: now,
	})
}

func (s *FeedbackService) QueryJudgments(ctx context.Context, actor models.ActorContext) ([]models.ClaimFeedback, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleManager {
		return nil, models.ErrForbidden
	}
	return s.store.ListClaimFeedback(ctx, actor)
}
