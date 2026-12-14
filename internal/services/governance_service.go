package services

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

const bulkSequentialThreshold = 5
const bulkSequentialWindow = 15 * time.Minute

type viewRecord struct {
	subjectID uuid.UUID
	at        time.Time
}

type GovernanceService struct {
	store      ports.Store
	mu         sync.Mutex
	recentView map[uuid.UUID][]viewRecord
}

func NewGovernanceService(store ports.Store) *GovernanceService {
	return &GovernanceService{
		store:      store,
		recentView: make(map[uuid.UUID][]viewRecord),
	}
}

func (g *GovernanceService) ViewReadout(ctx context.Context, actor models.ActorContext, personID uuid.UUID, now time.Time) (models.ImpactReadout, error) {
	if actor.Role == models.RoleCEO {
		return models.ImpactReadout{}, models.ErrForbidden
	}
	ro, err := g.store.GetLatestReadout(ctx, actor, personID)
	if err != nil {
		return models.ImpactReadout{}, err
	}
	if err := g.RecordReadoutView(ctx, actor, ro, now); err != nil {
		return models.ImpactReadout{}, err
	}
	return ro, nil
}

func (g *GovernanceService) RecordReadoutView(ctx context.Context, actor models.ActorContext, ro models.ImpactReadout, now time.Time) error {
	nowUTC := now.UTC()
	subjectID := ro.PersonID
	if err := g.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "readout_viewed",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subjectID,
		ResourceType:    "impact_readout",
		ResourceID:      ro.ID.String(),
		OccurredAt:      nowUTC,
	}); err != nil {
		return err
	}

	distinctCount := g.trackAndCountDistinct(actor.ActorID, subjectID, nowUTC)
	if distinctCount >= bulkSequentialThreshold && actor.Role != models.RoleSystem && actor.Role != models.RoleEmployee {
		return g.store.AppendAuditLog(ctx, models.AuditLog{
			ID:             uuid.New(),
			EventType:      "bulk_sequential_view_flag",
			ActorID:        actor.ActorID,
			ActorRole:      actor.Role,
			ImpersonatedBy: actor.ImpersonatedBy,
			ResourceType:   "audit_alert",
			ResourceID:     actor.ActorID.String(),
			Details: map[string]any{
				"distinct_subjects": distinctCount,
				"window_minutes":    15,
				"note":              "Sequential individual read-out access pattern flagged for CHRO/admin review (anti-manual-ranking control)",
			},
			OccurredAt: nowUTC,
		})
	}
	return nil
}

func (g *GovernanceService) trackAndCountDistinct(actorID, subjectID uuid.UUID, now time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now.Add(-bulkSequentialWindow)
	var kept []viewRecord
	distinct := make(map[uuid.UUID]struct{})
	for _, rec := range g.recentView[actorID] {
		if !rec.at.Before(cutoff) {
			kept = append(kept, rec)
			distinct[rec.subjectID] = struct{}{}
		}
	}
	kept = append(kept, viewRecord{subjectID: subjectID, at: now})
	distinct[subjectID] = struct{}{}
	g.recentView[actorID] = kept
	return len(distinct)
}

func (g *GovernanceService) GetTeamAggregate(ctx context.Context, actor models.ActorContext, teamID string) (models.TeamAggregate, error) {
	switch actor.Role {
	case models.RoleCHRO, models.RoleAdmin, models.RoleCEO, models.RoleSystem:
	case models.RoleManager:
		if actor.TeamID != teamID {
			return models.TeamAggregate{}, models.ErrForbidden
		}
	default:
		return models.TeamAggregate{}, models.ErrForbidden
	}

	sys := models.SystemActor()
	persons, err := g.store.ListPersons(ctx, sys)
	if err != nil {
		return models.TeamAggregate{}, err
	}

	agg := models.TeamAggregate{
		TeamID:             teamID,
		DimensionCounts:    make(map[string]int),
		SyntheticWatermark: models.SyntheticWatermark,
	}
	featureSet := make(map[string]bool)
	seenProcess := make(map[string]bool)

	for _, p := range persons {
		if p.TeamID != teamID || p.Status != models.PersonActive {
			continue
		}
		if p.Role == models.RoleEmployee || p.Role == models.RoleManager {
			agg.ActiveContributors++
		}
		ro, err := g.store.GetLatestReadout(ctx, sys, p.ID)
		if err != nil {
			continue
		}
		for _, ps := range ro.ProcessSignals {
			if !seenProcess[ps.FeatureKey] {
				agg.ProcessSignals = append(agg.ProcessSignals, ps)
				seenProcess[ps.FeatureKey] = true
			}
		}
		for _, cl := range ro.Claims {
			agg.DimensionCounts[cl.Dimension]++
			if cl.Status == "outcome_pending" {
				agg.OutcomePendingCount++
			}
			if cl.FeatureKey != "" && cl.Status == "linked" {
				featureSet[cl.FeatureKey] = true
			}
		}
	}
	for fk := range featureSet {
		agg.LinkedFeatures = append(agg.LinkedFeatures, fk)
	}
	sort.Strings(agg.LinkedFeatures)
	return agg, nil
}

func (g *GovernanceService) GetOrgAggregate(ctx context.Context, actor models.ActorContext) (models.OrgAggregate, error) {
	if actor.Role != models.RoleCEO && actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return models.OrgAggregate{}, models.ErrForbidden
	}
	sys := models.SystemActor()
	persons, err := g.store.ListPersons(ctx, sys)
	if err != nil {
		return models.OrgAggregate{}, err
	}
	teamSet := make(map[string]bool)
	for _, p := range persons {
		if p.Status == models.PersonActive && (p.Role == models.RoleEmployee || p.Role == models.RoleManager) {
			teamSet[p.TeamID] = true
		}
	}
	teamIDs := make([]string, 0, len(teamSet))
	for t := range teamSet {
		teamIDs = append(teamIDs, t)
	}
	sort.Strings(teamIDs)

	org := models.OrgAggregate{
		SyntheticWatermark: models.SyntheticWatermark,
	}
	featureSet := make(map[string]bool)
	for _, tid := range teamIDs {
		tAgg, err := g.GetTeamAggregate(ctx, actor, tid)
		if err != nil {
			return models.OrgAggregate{}, err
		}
		org.Teams = append(org.Teams, tAgg)
		org.TotalContributors += tAgg.ActiveContributors
		org.OutcomePendingCount += tAgg.OutcomePendingCount
		for _, fk := range tAgg.LinkedFeatures {
			featureSet[fk] = true
		}
	}
	org.LinkedFeatureCount = len(featureSet)
	return org, nil
}

func (g *GovernanceService) ListAuditLogs(ctx context.Context, actor models.ActorContext) ([]models.AuditLog, error) {
	return g.store.ListAuditLogs(ctx, actor)
}
