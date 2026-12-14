package services

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

type ImpactEngine struct {
	store    ports.Store
	identity *IdentityService
}

func NewImpactEngine(store ports.Store) *ImpactEngine {
	return &ImpactEngine{
		store:    store,
		identity: NewIdentityService(store),
	}
}

type ImpactGraph struct {
	FeatureKey     string                `json:"feature_key"`
	WorkSignals    []models.Signal       `json:"work_signals"`
	OutcomeSignals []models.Signal       `json:"outcome_signals"`
	Links          []models.ImpactLink   `json:"links"`
	ProcessSignals []models.ProcessSignal `json:"process_signals,omitempty"`
}

func (e *ImpactEngine) BuildImpactGraph(ctx context.Context, actor models.ActorContext, featureKey string) (ImpactGraph, error) {
	signals, err := e.store.ListSignalsByFeature(ctx, actor, featureKey)
	if err != nil {
		return ImpactGraph{}, err
	}
	links, err := e.store.ListImpactLinksByFeature(ctx, actor, featureKey)
	if err != nil {
		return ImpactGraph{}, err
	}
	graph := ImpactGraph{
		FeatureKey: featureKey,
		Links:      links,
	}
	for _, s := range signals {
		if s.SignalType.IsCustomerOutcomeSignal() || s.Source == models.SourceSlack {
			graph.OutcomeSignals = append(graph.OutcomeSignals, s)
			if s.SignalType == models.SignalCustomerBug {
				if ps, ok := buildProcessSignal(featureKey, s); ok {
					graph.ProcessSignals = append(graph.ProcessSignals, ps)
				}
			}
		} else {
			graph.WorkSignals = append(graph.WorkSignals, s)
		}
	}
	return graph, nil
}

func (e *ImpactEngine) GenerateReadout(ctx context.Context, actor models.ActorContext, personID uuid.UUID, windowStart, windowEnd time.Time) (models.ImpactReadout, error) {
	if err := e.identity.EnsureRosterReviewed(ctx, actor); err != nil {
		return models.ImpactReadout{}, err
	}
	person, err := e.store.GetPerson(ctx, actor, personID)
	if err != nil {
		return models.ImpactReadout{}, err
	}
	if person.Status == models.PersonDeparted {
		return models.ImpactReadout{}, models.ErrDepartedStaff
	}

	personSignals, err := e.store.ListSignalsByPerson(ctx, actor, personID)
	if err != nil {
		return models.ImpactReadout{}, err
	}
	allSignals, err := e.store.ListAllSignals(ctx, actor)
	if err != nil {
		return models.ImpactReadout{}, err
	}

	// Filter person signals by window & exclude poor-hygiene context-only Jira issues from primary claims
	var inWindow []models.Signal
	for _, sig := range personSignals {
		if !windowStart.IsZero() && sig.OccurredAt.Before(windowStart) {
			continue
		}
		if !windowEnd.IsZero() && sig.OccurredAt.After(windowEnd) {
			continue
		}
		if ctxOnly, _ := sig.Metadata["context_only"].(bool); ctxOnly {
			continue
		}
		inWindow = append(inWindow, sig)
	}

	byFeatureAll := make(map[string][]models.Signal)
	for _, sig := range allSignals {
		if sig.FeatureKey != "" {
			key := strings.ToUpper(sig.FeatureKey)
			byFeatureAll[key] = append(byFeatureAll[key], sig)
		}
	}

	readoutID := uuid.New()
	var claims []models.ImpactClaim
	var processSignals []models.ProcessSignal
	seenProcess := make(map[string]bool)

	// Group shipping work signals deterministically by feature key
	shippingByFeature := make(map[string][]models.Signal)
	var unkeyedWork []models.Signal
	var substantiveReviews []models.Signal
	var preventionCatches []models.Signal
	var collabMessages []models.Signal

	for _, sig := range inWindow {
		switch sig.SignalType {
		case models.SignalPRAuthored, models.SignalPRCoAuthored, models.SignalJiraIssue, models.SignalJiraEpic:
			if sig.FeatureKey != "" {
				k := strings.ToUpper(sig.FeatureKey)
				shippingByFeature[k] = append(shippingByFeature[k], sig)
			} else {
				unkeyedWork = append(unkeyedWork, sig)
			}
		case models.SignalPRReviewed, models.SignalReviewComment:
			if sub, _ := sig.Metadata["substantive_review"].(bool); sub {
				substantiveReviews = append(substantiveReviews, sig)
			}
		case models.SignalPreventionCatch:
			preventionCatches = append(preventionCatches, sig)
		case models.SignalSlackMessage:
			if sig.FeatureKey != "" {
				collabMessages = append(collabMessages, sig)
			}
		}
	}

	featureKeys := make([]string, 0, len(shippingByFeature))
	for k := range shippingByFeature {
		featureKeys = append(featureKeys, k)
	}
	sort.Strings(featureKeys)

	for _, fk := range featureKeys {
		workSigs := shippingByFeature[fk]
		sortSignalsDeterministic(workSigs)

		related := byFeatureAll[fk]
		sortSignalsDeterministic(related)

		var outcomeSigs []models.Signal
		roleSet := map[string]bool{}
		for _, ws := range workSigs {
			if r, ok := ws.Metadata["role_label"].(string); ok && r != "" {
				roleSet[r] = true
			} else {
				roleSet["fixed"] = true
			}
		}

		for _, rs := range related {
			if rs.SignalType == models.SignalCustomerBug {
				if ps, ok := buildProcessSignal(fk, rs); ok && !seenProcess[fk] {
					processSignals = append(processSignals, ps)
					seenProcess[fk] = true
				}
				continue
			}
			if rs.SignalType == models.SignalCustomerFeedback || rs.SignalType == models.SignalCustomerEscalation {
				outcomeSigs = append(outcomeSigs, rs)
			} else if rs.Source == models.SourceSlack && rs.FeatureKey != "" {
				outcomeSigs = append(outcomeSigs, rs)
			}
			if r, ok := rs.Metadata["role_label"].(string); ok && r != "" {
				roleSet[r] = true
			}
		}

		chainRoles := sortedKeys(roleSet)
		if len(outcomeSigs) > 0 {
			// Persist explicit ImpactLink(s) in store
			for _, ws := range workSigs {
				for _, osig := range outcomeSigs {
					if err := e.store.SaveImpactLink(ctx, actor, models.ImpactLink{
						ID:                 uuid.New(),
						FeatureKey:         fk,
						WorkSignalID:       ws.ID,
						OutcomeSignalID:    &osig.ID,
						Provenance:         "explicit",
						Confidence:         "high",
						ConfirmationStatus: "proposed",
						RoleLabels:         chainRoles,
					}); err != nil {
						return models.ImpactReadout{}, err
					}
				}
			}
			claimID := uuid.New()
			citations := make([]models.ClaimCitation, 0, len(workSigs)+len(outcomeSigs))
			for _, s := range workSigs {
				citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
			}
			for _, s := range outcomeSigs {
				citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
			}
			claims = append(claims, models.ImpactClaim{
				ID:                 claimID,
				ReadoutID:          readoutID,
				PersonID:           personID,
				TeamID:             person.TeamID,
				Dimension:          "shipping",
				FeatureKey:         fk,
				Status:             "linked",
				Statement:          fmt.Sprintf("Delivered %s (%d work signals) linked explicitly to customer/stakeholder outcome: %q.", fk, len(workSigs), outcomeSigs[0].Summary),
				ChainRoles:         chainRoles,
				ConfirmationStatus: "pending",
				Citations:          citations,
			})
		} else {
			claimID := uuid.New()
			citations := make([]models.ClaimCitation, 0, len(workSigs))
			for _, s := range workSigs {
				citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
			}
			claims = append(claims, models.ImpactClaim{
				ID:                 claimID,
				ReadoutID:          readoutID,
				PersonID:           personID,
				TeamID:             person.TeamID,
				Dimension:          "shipping",
				FeatureKey:         fk,
				Status:             "outcome_pending",
				Statement:          fmt.Sprintf("Shipped foundational work on %s (%d work signals); outcome pending (no customer outcome signal yet).", fk, len(workSigs)),
				ChainRoles:         chainRoles,
				ConfirmationStatus: "pending",
				Citations:          citations,
			})
		}
	}

	if len(unkeyedWork) > 0 {
		sortSignalsDeterministic(unkeyedWork)
		claimID := uuid.New()
		citations := make([]models.ClaimCitation, 0, len(unkeyedWork))
		for _, s := range unkeyedWork {
			citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
		}
		claims = append(claims, models.ImpactClaim{
			ID:                 claimID,
			ReadoutID:          readoutID,
			PersonID:           personID,
			TeamID:             person.TeamID,
			Dimension:          "delivery_flow",
			Status:             "outcome_pending",
			Statement:          fmt.Sprintf("Completed %d unlinked delivery items; outcome pending explicit feature linkage.", len(unkeyedWork)),
			ChainRoles:         []string{"fixed"},
			ConfirmationStatus: "pending",
			Citations:          citations,
		})
	}

	// Substantive reviews only — bare review count never produces mentorship claim
	if len(substantiveReviews) > 0 {
		sortSignalsDeterministic(substantiveReviews)
		claimID := uuid.New()
		citations := make([]models.ClaimCitation, 0, len(substantiveReviews))
		for _, s := range substantiveReviews {
			citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
		}
		claims = append(claims, models.ImpactClaim{
			ID:                 claimID,
			ReadoutID:          readoutID,
			PersonID:           personID,
			TeamID:             person.TeamID,
			Dimension:          "review_mentorship",
			FeatureKey:         substantiveReviews[0].FeatureKey,
			Status:             "linked",
			Statement:          fmt.Sprintf("Provided %d substantive code review signal(s) surfacing architectural or edge-case guidance.", len(substantiveReviews)),
			ChainRoles:         []string{"reviewed"},
			ConfirmationStatus: "pending",
			Citations:          citations,
		})
	}

	if len(preventionCatches) > 0 {
		sortSignalsDeterministic(preventionCatches)
		claimID := uuid.New()
		citations := make([]models.ClaimCitation, 0, len(preventionCatches))
		for _, s := range preventionCatches {
			citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
		}
		claims = append(claims, models.ImpactClaim{
			ID:                 claimID,
			ReadoutID:          readoutID,
			PersonID:           personID,
			TeamID:             person.TeamID,
			Dimension:          "prevention",
			FeatureKey:         preventionCatches[0].FeatureKey,
			Status:             "linked",
			Statement:          fmt.Sprintf("Pre-release prevention catch on %s prevented customer-facing escape.", preventionCatches[0].FeatureKey),
			ChainRoles:         []string{"detected"},
			ConfirmationStatus: "pending",
			Citations:          citations,
		})
	}

	if len(collabMessages) > 0 {
		sortSignalsDeterministic(collabMessages)
		claimID := uuid.New()
		citations := make([]models.ClaimCitation, 0, len(collabMessages))
		for _, s := range collabMessages {
			citations = append(citations, models.ClaimCitation{ClaimID: claimID, SignalID: s.ID, Excerpt: s.Summary, SourceRef: s.SourceRef})
		}
		claims = append(claims, models.ImpactClaim{
			ID:                 claimID,
			ReadoutID:          readoutID,
			PersonID:           personID,
			TeamID:             person.TeamID,
			Dimension:          "cross_team",
			FeatureKey:         collabMessages[0].FeatureKey,
			Status:             "linked",
			Statement:          fmt.Sprintf("Cross-team coordination in public channels supporting %s.", collabMessages[0].FeatureKey),
			ChainRoles:         []string{"reviewed"},
			ConfirmationStatus: "pending",
			Citations:          citations,
		})
	}

	readout := models.ImpactReadout{
		ID:                 readoutID,
		PersonID:           personID,
		TeamID:             person.TeamID,
		WindowStart:        windowStart,
		WindowEnd:          windowEnd,
		SyntheticWatermark: models.SyntheticWatermark,
		ProcessSignals:     processSignals,
		Claims:             claims,
		GeneratedAt:        time.Now().UTC(),
	}
	if err := e.store.SaveReadout(ctx, actor, readout); err != nil {
		return models.ImpactReadout{}, err
	}
	return readout, nil
}

func buildProcessSignal(featureKey string, sig models.Signal) (models.ProcessSignal, bool) {
	knownStr, _ := sig.Metadata["known_internally_at"].(string)
	if knownStr == "" {
		return models.ProcessSignal{}, false
	}
	knownDate := knownStr
	if t, err := time.Parse(time.RFC3339, knownStr); err == nil {
		knownDate = t.Format("2006-01-02")
	}
	return models.ProcessSignal{
		FeatureKey: featureKey,
		Message:    fmt.Sprintf("Process signal (%s): Known internally on %s, reached a customer on %s — process gap, not individual blame.", featureKey, knownDate, sig.OccurredAt.UTC().Format("2006-01-02")),
		SourceRef:  sig.SourceRef,
	}, true
}

func sortSignalsDeterministic(sigs []models.Signal) {
	sort.Slice(sigs, func(i, j int) bool {
		if sigs[i].OccurredAt.Equal(sigs[j].OccurredAt) {
			return sigs[i].ExternalID < sigs[j].ExternalID
		}
		return sigs[i].OccurredAt.Before(sigs[j].OccurredAt)
	})
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
