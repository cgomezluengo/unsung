package services

import (
	"context"
	"fmt"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

type IdentityService struct {
	store ports.Store
}

func NewIdentityService(store ports.Store) *IdentityService {
	return &IdentityService{store: store}
}

func (s *IdentityService) RegisterConfirmed(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID, label string, personID uuid.UUID) error {
	now := time.Now().UTC()
	return s.store.UpsertExternalIdentity(ctx, actor, models.ExternalIdentity{
		ID:           uuid.New(),
		Source:       source,
		ExternalID:   externalID,
		DisplayLabel: label,
		PersonID:     &personID,
		Status:       models.IdentityConfirmed,
		ReviewedBy:   actor.ActorID.String(),
		ReviewedAt:   &now,
	})
}

func (s *IdentityService) RegisterContractor(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID, label string, personID uuid.UUID) error {
	now := time.Now().UTC()
	return s.store.UpsertExternalIdentity(ctx, actor, models.ExternalIdentity{
		ID:           uuid.New(),
		Source:       source,
		ExternalID:   externalID,
		DisplayLabel: label,
		PersonID:     &personID,
		Status:       models.IdentityFlaggedContractor,
		ReviewedBy:   actor.ActorID.String(),
		ReviewedAt:   &now,
	})
}

func (s *IdentityService) RegisterSpecialAccount(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID, label, kind string) error {
	status := models.IdentityExcludedBot
	if kind == "shared_account" {
		status = models.IdentityExcludedShared
	}
	return s.store.UpsertExternalIdentity(ctx, actor, models.ExternalIdentity{
		ID:           uuid.New(),
		Source:       source,
		ExternalID:   externalID,
		DisplayLabel: label,
		Status:       status,
	})
}

func (s *IdentityService) RegisterAmbiguous(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID, label string, candidateIDs []uuid.UUID) error {
	return s.store.UpsertExternalIdentity(ctx, actor, models.ExternalIdentity{
		ID:                 uuid.New(),
		Source:             source,
		ExternalID:         externalID,
		DisplayLabel:       label,
		Status:             models.IdentityPendingReview,
		CandidatePersonIDs: candidateIDs,
	})
}

func (s *IdentityService) Resolve(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID string) (*models.Person, error) {
	ident, err := s.store.ResolveIdentity(ctx, actor, source, externalID)
	if err != nil {
		return nil, err
	}
	switch ident.Status {
	case models.IdentityExcludedBot, models.IdentityExcludedShared:
		return nil, nil
	case models.IdentityPendingReview:
		return nil, models.ErrUnreviewedRoster
	case models.IdentityConfirmed, models.IdentityFlaggedContractor:
		if ident.PersonID == nil {
			return nil, models.ErrUnreviewedRoster
		}
		p, err := s.store.GetPerson(ctx, actor, *ident.PersonID)
		if err != nil {
			return nil, err
		}
		return &p, nil
	default:
		return nil, fmt.Errorf("%w: unknown identity status %s", models.ErrInvalidInput, ident.Status)
	}
}

func (s *IdentityService) Confirm(ctx context.Context, actor models.ActorContext, identityID uuid.UUID, now time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return models.ErrForbidden
	}
	return s.store.ConfirmIdentity(ctx, actor, identityID, actor.ActorID.String(), now)
}

func (s *IdentityService) Correct(ctx context.Context, actor models.ActorContext, identityID, personID uuid.UUID, now time.Time) error {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return models.ErrForbidden
	}
	return s.store.CorrectIdentity(ctx, actor, identityID, personID, actor.ActorID.String(), now)
}

func (s *IdentityService) EnsureRosterReviewed(ctx context.Context, actor models.ActorContext) error {
	pending, err := s.store.HasPendingIdentities(ctx, actor)
	if err != nil {
		return err
	}
	if pending {
		return models.ErrUnreviewedRoster
	}
	return nil
}

func (s *IdentityService) List(ctx context.Context, actor models.ActorContext) ([]models.ExternalIdentity, error) {
	return s.store.ListExternalIdentities(ctx, actor)
}
