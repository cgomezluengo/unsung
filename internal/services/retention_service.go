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

type RetentionService struct {
	store ports.Store
}

func NewRetentionService(store ports.Store) *RetentionService {
	return &RetentionService{store: store}
}

func (r *RetentionService) GetPolicy(ctx context.Context, actor models.ActorContext) (models.RetentionPolicy, error) {
	return r.store.GetRetentionPolicy(ctx, actor)
}

func (r *RetentionService) SetRetentionDays(ctx context.Context, actor models.ActorContext, days int, now time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	if err := r.store.UpdateRetentionDays(ctx, actor, days, now); err != nil {
		return err
	}
	return r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:             uuid.New(),
		EventType:      "retention_policy_updated",
		ActorID:        actor.ActorID,
		ActorRole:      actor.Role,
		ImpersonatedBy: actor.ImpersonatedBy,
		ResourceType:   "retention_policy",
		ResourceID:     "default",
		Details:        map[string]any{"retention_days": days},
		OccurredAt:     now.UTC(),
	})
}

func (r *RetentionService) CreateHold(ctx context.Context, actor models.ActorContext, scopeType string, personID *uuid.UUID, reason string, now time.Time) (models.LitigationHold, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.LitigationHold{}, models.ErrForbidden
	}
	scopeType = strings.TrimSpace(strings.ToLower(scopeType))
	if scopeType != "org" && scopeType != "person" {
		return models.LitigationHold{}, fmt.Errorf("%w: scope_type must be org or person", models.ErrInvalidInput)
	}
	if scopeType == "person" && (personID == nil || *personID == uuid.Nil) {
		return models.LitigationHold{}, fmt.Errorf("%w: person_id required for person hold", models.ErrInvalidInput)
	}
	if strings.TrimSpace(reason) == "" {
		return models.LitigationHold{}, fmt.Errorf("%w: litigation hold reason required", models.ErrInvalidInput)
	}
	hold := models.LitigationHold{
		ID:        uuid.New(),
		ScopeType: scopeType,
		PersonID:  personID,
		Reason:    strings.TrimSpace(reason),
		Active:    true,
		CreatedBy: actor.ActorID,
		CreatedAt: now.UTC(),
	}
	if err := r.store.SaveLitigationHold(ctx, actor, hold); err != nil {
		return models.LitigationHold{}, err
	}
	if err := r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "litigation_hold_created",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: personID,
		ResourceType:    "litigation_hold",
		ResourceID:      hold.ID.String(),
		Details:         map[string]any{"scope_type": scopeType, "reason": hold.Reason},
		OccurredAt:      now.UTC(),
	}); err != nil {
		return models.LitigationHold{}, err
	}
	return hold, nil
}

func (r *RetentionService) ReleaseHold(ctx context.Context, actor models.ActorContext, holdID uuid.UUID, now time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	if err := r.store.ReleaseLitigationHold(ctx, actor, holdID, actor.ActorID, now); err != nil {
		return err
	}
	return r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:             uuid.New(),
		EventType:      "litigation_hold_released",
		ActorID:        actor.ActorID,
		ActorRole:      actor.Role,
		ImpersonatedBy: actor.ImpersonatedBy,
		ResourceType:   "litigation_hold",
		ResourceID:     holdID.String(),
		OccurredAt:     now.UTC(),
	})
}

func (r *RetentionService) ListHolds(ctx context.Context, actor models.ActorContext) ([]models.LitigationHold, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return nil, models.ErrForbidden
	}
	return r.store.ListLitigationHolds(ctx, actor)
}

func (r *RetentionService) RunRoutinePurge(ctx context.Context, actor models.ActorContext, now time.Time) (int, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return 0, models.ErrForbidden
	}
	purged, err := r.store.PurgeExpiredRoutine(ctx, actor, now)
	if err != nil {
		return 0, err
	}
	if err := r.store.ValidateEvidenceInvariant(ctx, models.SystemActor()); err != nil {
		return purged, err
	}
	if err := r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:             uuid.New(),
		EventType:      "routine_retention_purge",
		ActorID:        actor.ActorID,
		ActorRole:      actor.Role,
		ImpersonatedBy: actor.ImpersonatedBy,
		ResourceType:   "retention_policy",
		ResourceID:     "routine_schedule",
		Details:        map[string]any{"purged_count": purged},
		OccurredAt:     now.UTC(),
	}); err != nil {
		return purged, err
	}
	return purged, nil
}

func (r *RetentionService) DisconnectSource(ctx context.Context, actor models.ActorContext, source models.SourceName, now time.Time) (int, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return 0, models.ErrForbidden
	}
	removed, err := r.store.DisconnectSourceCascade(ctx, actor, source)
	if err != nil {
		return 0, err
	}
	if err := r.store.ValidateEvidenceInvariant(ctx, models.SystemActor()); err != nil {
		return removed, err
	}
	if err := r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:             uuid.New(),
		EventType:      "source_disconnected_cascade",
		ActorID:        actor.ActorID,
		ActorRole:      actor.Role,
		ImpersonatedBy: actor.ImpersonatedBy,
		ResourceType:   "source",
		ResourceID:     string(source),
		Details:        map[string]any{"removed_signals": removed},
		OccurredAt:     now.UTC(),
	}); err != nil {
		return removed, err
	}
	return removed, nil
}

func (r *RetentionService) MarkDeparted(ctx context.Context, actor models.ActorContext, personID uuid.UUID, departedAt time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	if err := r.store.MarkPersonDeparted(ctx, actor, personID, departedAt); err != nil {
		return err
	}
	subj := personID
	return r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "person_marked_departed",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subj,
		ResourceType:    "person",
		ResourceID:      personID.String(),
		OccurredAt:      time.Now().UTC(),
	})
}

func (r *RetentionService) DeletePerson(ctx context.Context, actor models.ActorContext, personID uuid.UUID, now time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	if err := r.store.DeletePersonCascade(ctx, actor, personID); err != nil {
		return err
	}
	if err := r.store.ValidateEvidenceInvariant(ctx, models.SystemActor()); err != nil {
		return err
	}
	subj := personID
	return r.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "person_deleted_cascade",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subj,
		ResourceType:    "person",
		ResourceID:      personID.String(),
		OccurredAt:      now.UTC(),
	})
}
