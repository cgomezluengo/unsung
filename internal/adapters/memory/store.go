package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
)

type Store struct {
	mu          sync.RWMutex
	persons     map[uuid.UUID]models.Person
	identities  map[uuid.UUID]models.ExternalIdentity
	sourceCfgs  map[models.SourceName]models.SourceConfig
	signals     map[uuid.UUID]models.Signal
	impactLinks map[uuid.UUID]models.ImpactLink
	readouts    map[uuid.UUID]models.ImpactReadout
	feedback    []models.ClaimFeedback
	annotations map[uuid.UUID][]models.ClaimAnnotation
	auditLogs   []models.AuditLog
	holds       map[uuid.UUID]models.LitigationHold
	policy      models.RetentionPolicy
}

func NewStore() *Store {
	return &Store{
		persons:     make(map[uuid.UUID]models.Person),
		identities:  make(map[uuid.UUID]models.ExternalIdentity),
		sourceCfgs:  make(map[models.SourceName]models.SourceConfig),
		signals:     make(map[uuid.UUID]models.Signal),
		impactLinks: make(map[uuid.UUID]models.ImpactLink),
		readouts:    make(map[uuid.UUID]models.ImpactReadout),
		annotations: make(map[uuid.UUID][]models.ClaimAnnotation),
		holds:       make(map[uuid.UUID]models.LitigationHold),
		policy: models.RetentionPolicy{
			RetentionDays:     models.DefaultRetentionDays,
			DepartedGraceDays: models.DefaultDepartedGraceDay,
			UpdatedAt:         time.Now().UTC(),
		},
	}
}

func canReadPersonData(actor models.ActorContext, personID uuid.UUID, teamID string) bool {
	switch actor.Role {
	case models.RoleSystem, models.RoleCHRO, models.RoleAdmin:
		return true
	case models.RoleManager:
		return actor.TeamID != "" && actor.TeamID == teamID
	case models.RoleEmployee:
		return actor.PersonID != uuid.Nil && actor.PersonID == personID
	case models.RoleCEO:
		return false
	default:
		return false
	}
}

func (s *Store) UpsertPerson(_ context.Context, _ models.ActorContext, person models.Person) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if person.CreatedAt.IsZero() {
		person.CreatedAt = time.Now().UTC()
	}
	s.persons[person.ID] = person
	return nil
}

func (s *Store) GetPerson(_ context.Context, _ models.ActorContext, id uuid.UUID) (models.Person, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.persons[id]
	if !ok {
		return models.Person{}, models.ErrNotFound
	}
	return p, nil
}

func (s *Store) ListPersons(_ context.Context, actor models.ActorContext) ([]models.Person, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.Person, 0, len(s.persons))
	for _, p := range s.persons {
		if actor.Role == models.RoleManager && p.TeamID != actor.TeamID {
			continue
		}
		if actor.Role == models.RoleEmployee && p.ID != actor.PersonID {
			continue
		}
		if actor.Role == models.RoleCEO {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DisplayName < out[j].DisplayName
	})
	return out, nil
}

func (s *Store) DeliverNotice(_ context.Context, _ models.ActorContext, personID uuid.UUID, deliveredAt time.Time, clause string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.persons[personID]
	if !ok {
		return models.ErrNotFound
	}
	t := deliveredAt.UTC()
	p.NoticeDeliveredAt = &t
	p.NoticeClause = clause
	s.persons[personID] = p
	return nil
}

func (s *Store) MarkPersonDeparted(_ context.Context, _ models.ActorContext, personID uuid.UUID, departedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.persons[personID]
	if !ok {
		return models.ErrNotFound
	}
	t := departedAt.UTC()
	p.Status = models.PersonDeparted
	p.DepartedAt = &t
	s.persons[personID] = p
	return nil
}

func (s *Store) DeletePersonCascade(_ context.Context, _ models.ActorContext, personID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.persons[personID]; !ok {
		return models.ErrNotFound
	}
	removedSignals := make(map[uuid.UUID]struct{})
	for id, sig := range s.signals {
		if sig.PersonID != nil && *sig.PersonID == personID {
			removedSignals[id] = struct{}{}
			delete(s.signals, id)
		}
	}
	s.cascadeRemoveDependentArtifactsLocked(removedSignals, &personID)
	for id, ident := range s.identities {
		if ident.PersonID != nil && *ident.PersonID == personID {
			ident.PersonID = nil
			s.identities[id] = ident
		}
	}
	delete(s.persons, personID)
	return nil
}

func (s *Store) cascadeRemoveDependentArtifactsLocked(removedSignals map[uuid.UUID]struct{}, removedPerson *uuid.UUID) {
	for id, link := range s.impactLinks {
		if _, ok := removedSignals[link.WorkSignalID]; ok {
			delete(s.impactLinks, id)
			continue
		}
		if link.OutcomeSignalID != nil {
			if _, ok := removedSignals[*link.OutcomeSignalID]; ok {
				delete(s.impactLinks, id)
			}
		}
	}
	for rID, ro := range s.readouts {
		if removedPerson != nil && ro.PersonID == *removedPerson {
			delete(s.readouts, rID)
			continue
		}
		keptClaims := make([]models.ImpactClaim, 0, len(ro.Claims))
		for _, cl := range ro.Claims {
			keptCitations := make([]models.ClaimCitation, 0, len(cl.Citations))
			for _, cit := range cl.Citations {
				if _, removed := removedSignals[cit.SignalID]; !removed {
					keptCitations = append(keptCitations, cit)
				}
			}
			if len(keptCitations) == 0 {
				delete(s.annotations, cl.ID)
				continue
			}
			cl.Citations = keptCitations
			keptClaims = append(keptClaims, cl)
		}
		if len(keptClaims) == 0 {
			delete(s.readouts, rID)
		} else {
			ro.Claims = keptClaims
			s.readouts[rID] = ro
		}
	}
}

func (s *Store) UpsertExternalIdentity(_ context.Context, _ models.ActorContext, ident models.ExternalIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, existing := range s.identities {
		if existing.Source == ident.Source && existing.ExternalID == ident.ExternalID {
			ident.ID = id
			s.identities[id] = ident
			return nil
		}
	}
	if ident.ID == uuid.Nil {
		ident.ID = uuid.New()
	}
	s.identities[ident.ID] = ident
	return nil
}

func (s *Store) ResolveIdentity(_ context.Context, _ models.ActorContext, source models.SourceName, externalID string) (models.ExternalIdentity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ident := range s.identities {
		if ident.Source == source && ident.ExternalID == externalID {
			return ident, nil
		}
	}
	return models.ExternalIdentity{}, models.ErrNotFound
}

func (s *Store) ListExternalIdentities(_ context.Context, _ models.ActorContext) ([]models.ExternalIdentity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.ExternalIdentity, 0, len(s.identities))
	for _, ident := range s.identities {
		out = append(out, ident)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].ExternalID < out[j].ExternalID
	})
	return out, nil
}

func (s *Store) ConfirmIdentity(_ context.Context, _ models.ActorContext, identityID uuid.UUID, reviewedBy string, reviewedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ident, ok := s.identities[identityID]
	if !ok {
		return models.ErrNotFound
	}
	if ident.PersonID == nil && len(ident.CandidatePersonIDs) > 0 {
		pID := ident.CandidatePersonIDs[0]
		ident.PersonID = &pID
	}
	if ident.PersonID == nil {
		return fmt.Errorf("%w: no person assigned to confirm", models.ErrInvalidInput)
	}
	t := reviewedAt.UTC()
	ident.Status = models.IdentityConfirmed
	ident.ReviewedBy = reviewedBy
	ident.ReviewedAt = &t
	s.identities[identityID] = ident
	return nil
}

func (s *Store) CorrectIdentity(_ context.Context, _ models.ActorContext, identityID uuid.UUID, personID uuid.UUID, reviewedBy string, reviewedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ident, ok := s.identities[identityID]
	if !ok {
		return models.ErrNotFound
	}
	if _, ok := s.persons[personID]; !ok {
		return models.ErrNotFound
	}
	t := reviewedAt.UTC()
	ident.PersonID = &personID
	ident.Status = models.IdentityConfirmed
	ident.ReviewedBy = reviewedBy
	ident.ReviewedAt = &t
	s.identities[identityID] = ident
	return nil
}

func (s *Store) HasPendingIdentities(_ context.Context, _ models.ActorContext) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ident := range s.identities {
		if ident.Status == models.IdentityPendingReview {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) UpsertSourceConfig(_ context.Context, _ models.ActorContext, cfg models.SourceConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	s.sourceCfgs[cfg.Source] = cfg
	return nil
}

func (s *Store) GetSourceConfig(_ context.Context, _ models.ActorContext, source models.SourceName) (models.SourceConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg, ok := s.sourceCfgs[source]
	if !ok {
		return models.SourceConfig{}, models.ErrNotFound
	}
	return cfg, nil
}

func (s *Store) ListSourceConfigs(_ context.Context, _ models.ActorContext) ([]models.SourceConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.SourceConfig, 0, len(s.sourceCfgs))
	for _, cfg := range s.sourceCfgs {
		out = append(out, cfg)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Source < out[j].Source
	})
	return out, nil
}

func (s *Store) SaveSignal(_ context.Context, _ models.ActorContext, sig models.Signal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sig.SignalType.IsCustomerOutcomeSignal() && sig.PersonID != nil {
		return fmt.Errorf("%w: customer signals must attach to features, never persons", models.ErrInvalidInput)
	}
	if sig.ID == uuid.Nil {
		sig.ID = uuid.New()
	}
	if sig.CreatedAt.IsZero() {
		sig.CreatedAt = time.Now().UTC()
	}
	for id, existing := range s.signals {
		if existing.Source == sig.Source && existing.ExternalID == sig.ExternalID {
			sig.ID = id
			s.signals[id] = sig
			return nil
		}
	}
	s.signals[sig.ID] = sig
	return nil
}

func (s *Store) ListSignalsByPerson(_ context.Context, actor models.ActorContext, personID uuid.UUID) ([]models.Signal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.persons[personID]
	if !ok {
		return nil, models.ErrNotFound
	}
	if !canReadPersonData(actor, p.ID, p.TeamID) {
		return nil, models.ErrForbidden
	}
	out := make([]models.Signal, 0)
	for _, sig := range s.signals {
		if sig.PersonID != nil && *sig.PersonID == personID {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OccurredAt.Equal(out[j].OccurredAt) {
			return out[i].ExternalID < out[j].ExternalID
		}
		return out[i].OccurredAt.Before(out[j].OccurredAt)
	})
	return out, nil
}

func (s *Store) ListSignalsByFeature(_ context.Context, _ models.ActorContext, featureKey string) ([]models.Signal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.Signal, 0)
	for _, sig := range s.signals {
		if strings.EqualFold(sig.FeatureKey, featureKey) {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].OccurredAt.Before(out[j].OccurredAt)
	})
	return out, nil
}

func (s *Store) ListAllSignals(_ context.Context, actor models.ActorContext) ([]models.Signal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.Signal, 0, len(s.signals))
	for _, sig := range s.signals {
		if sig.PersonID == nil {
			out = append(out, sig)
			continue
		}
		if canReadPersonData(actor, *sig.PersonID, sig.TeamID) {
			out = append(out, sig)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].OccurredAt.Before(out[j].OccurredAt)
	})
	return out, nil
}

func (s *Store) DisconnectSourceCascade(_ context.Context, _ models.ActorContext, source models.SourceName) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removedSignals := make(map[uuid.UUID]struct{})
	for id, sig := range s.signals {
		if sig.Source == source {
			removedSignals[id] = struct{}{}
			delete(s.signals, id)
		}
	}
	s.cascadeRemoveDependentArtifactsLocked(removedSignals, nil)
	if cfg, ok := s.sourceCfgs[source]; ok {
		cfg.Enabled = false
		cfg.UpdatedAt = time.Now().UTC()
		s.sourceCfgs[source] = cfg
	}
	return len(removedSignals), nil
}

func (s *Store) SaveImpactLink(_ context.Context, _ models.ActorContext, link models.ImpactLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if link.Provenance != "explicit" {
		return fmt.Errorf("%w: only explicit provenance allowed in MVP", models.ErrInvalidInput)
	}
	if _, ok := s.signals[link.WorkSignalID]; !ok {
		return models.ErrEvidenceInvariant
	}
	if link.OutcomeSignalID != nil {
		if _, ok := s.signals[*link.OutcomeSignalID]; !ok {
			return models.ErrEvidenceInvariant
		}
	}
	if link.ID == uuid.Nil {
		link.ID = uuid.New()
	}
	if link.CreatedAt.IsZero() {
		link.CreatedAt = time.Now().UTC()
	}
	s.impactLinks[link.ID] = link
	return nil
}

func (s *Store) ListImpactLinksByFeature(_ context.Context, _ models.ActorContext, featureKey string) ([]models.ImpactLink, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.ImpactLink, 0)
	for _, link := range s.impactLinks {
		if strings.EqualFold(link.FeatureKey, featureKey) {
			out = append(out, link)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (s *Store) SaveReadout(_ context.Context, _ models.ActorContext, readout models.ImpactReadout) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cl := range readout.Claims {
		if len(cl.Citations) == 0 {
			return fmt.Errorf("%w: claim %q has zero citations", models.ErrEvidenceInvariant, cl.Statement)
		}
		for _, cit := range cl.Citations {
			if _, ok := s.signals[cit.SignalID]; !ok {
				return fmt.Errorf("%w: dangling signal %s", models.ErrEvidenceInvariant, cit.SignalID)
			}
		}
	}
	if readout.ID == uuid.Nil {
		readout.ID = uuid.New()
	}
	if readout.GeneratedAt.IsZero() {
		readout.GeneratedAt = time.Now().UTC()
	}
	s.readouts[readout.ID] = readout
	return nil
}

func (s *Store) GetLatestReadout(_ context.Context, actor models.ActorContext, personID uuid.UUID) (models.ImpactReadout, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.persons[personID]
	if !ok {
		return models.ImpactReadout{}, models.ErrNotFound
	}
	if !canReadPersonData(actor, p.ID, p.TeamID) {
		return models.ImpactReadout{}, models.ErrForbidden
	}
	var latest *models.ImpactReadout
	for _, ro := range s.readouts {
		if ro.PersonID != personID {
			continue
		}
		if latest == nil || ro.GeneratedAt.After(latest.GeneratedAt) {
			copyRO := ro
			latest = &copyRO
		}
	}
	if latest == nil {
		return models.ImpactReadout{}, models.ErrNotFound
	}
	for i := range latest.Claims {
		latest.Claims[i].Annotations = append([]models.ClaimAnnotation(nil), s.annotations[latest.Claims[i].ID]...)
	}
	return *latest, nil
}

func (s *Store) GetClaim(_ context.Context, actor models.ActorContext, claimID uuid.UUID) (models.ImpactClaim, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ro := range s.readouts {
		for _, cl := range ro.Claims {
			if cl.ID == claimID {
				if !canReadPersonData(actor, cl.PersonID, cl.TeamID) {
					return models.ImpactClaim{}, models.ErrForbidden
				}
				cl.Annotations = append([]models.ClaimAnnotation(nil), s.annotations[cl.ID]...)
				return cl, nil
			}
		}
	}
	return models.ImpactClaim{}, models.ErrNotFound
}

func (s *Store) ValidateEvidenceInvariant(_ context.Context, _ models.ActorContext) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ro := range s.readouts {
		for _, cl := range ro.Claims {
			if len(cl.Citations) == 0 {
				return fmt.Errorf("%w: claim %s has no citations", models.ErrEvidenceInvariant, cl.ID)
			}
			for _, cit := range cl.Citations {
				if _, ok := s.signals[cit.SignalID]; !ok {
					return fmt.Errorf("%w: claim %s cites missing signal %s", models.ErrEvidenceInvariant, cl.ID, cit.SignalID)
				}
			}
		}
	}
	return nil
}

func (s *Store) SaveClaimFeedback(_ context.Context, _ models.ActorContext, fb models.ClaimFeedback) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fb.Verdict != "accurate" && fb.Verdict != "wrong" {
		return fmt.Errorf("%w: verdict must be accurate or wrong", models.ErrInvalidInput)
	}
	if fb.Verdict == "wrong" && strings.TrimSpace(fb.Reason) == "" {
		return fmt.Errorf("%w: rejection reason is required", models.ErrInvalidInput)
	}
	found := false
	for rID, ro := range s.readouts {
		for i := range ro.Claims {
			if ro.Claims[i].ID == fb.ClaimID {
				ro.Claims[i].ConfirmationStatus = fb.Verdict
				ro.Claims[i].CorrectionReason = fb.Reason
				s.readouts[rID] = ro
				fb.ReadoutID = ro.ID
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		return models.ErrNotFound
	}
	if fb.ID == uuid.Nil {
		fb.ID = uuid.New()
	}
	if fb.OccurredAt.IsZero() {
		fb.OccurredAt = time.Now().UTC()
	}
	s.feedback = append(s.feedback, fb)
	return nil
}

func (s *Store) ListClaimFeedback(_ context.Context, _ models.ActorContext) ([]models.ClaimFeedback, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.ClaimFeedback, len(s.feedback))
	copy(out, s.feedback)
	return out, nil
}

func (s *Store) SaveClaimAnnotation(_ context.Context, actor models.ActorContext, ann models.ClaimAnnotation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(ann.Body) == "" {
		return fmt.Errorf("%w: annotation body is required", models.ErrInvalidInput)
	}
	for _, ro := range s.readouts {
		for _, cl := range ro.Claims {
			if cl.ID == ann.ClaimID {
				if actor.Role == models.RoleEmployee && cl.PersonID != actor.PersonID {
					return models.ErrForbidden
				}
				if ann.ID == uuid.Nil {
					ann.ID = uuid.New()
				}
				if ann.CreatedAt.IsZero() {
					ann.CreatedAt = time.Now().UTC()
				}
				ann.PersonID = cl.PersonID
				ann.TeamID = cl.TeamID
				s.annotations[ann.ClaimID] = append(s.annotations[ann.ClaimID], ann)
				return nil
			}
		}
	}
	return models.ErrNotFound
}

func (s *Store) ListAnnotationsByClaim(_ context.Context, _ models.ActorContext, claimID uuid.UUID) ([]models.ClaimAnnotation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.ClaimAnnotation, len(s.annotations[claimID]))
	copy(out, s.annotations[claimID])
	return out, nil
}

func (s *Store) AppendAuditLog(_ context.Context, entry models.AuditLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.ID == uuid.Nil {
		entry.ID = uuid.New()
	}
	if entry.OccurredAt.IsZero() {
		entry.OccurredAt = time.Now().UTC()
	}
	s.auditLogs = append(s.auditLogs, entry)
	return nil
}

func (s *Store) ListAuditLogs(_ context.Context, actor models.ActorContext) ([]models.AuditLog, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return nil, models.ErrForbidden
	}
	out := make([]models.AuditLog, len(s.auditLogs))
	copy(out, s.auditLogs)
	sort.Slice(out, func(i, j int) bool {
		return out[i].OccurredAt.After(out[j].OccurredAt)
	})
	return out, nil
}

func (s *Store) ListSubjectViewLogs(_ context.Context, actor models.ActorContext, subjectPersonID uuid.UUID) ([]models.AuditLog, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if actor.Role == models.RoleEmployee && actor.PersonID != subjectPersonID {
		return nil, models.ErrForbidden
	}
	out := make([]models.AuditLog, 0)
	for _, entry := range s.auditLogs {
		if entry.SubjectPersonID != nil && *entry.SubjectPersonID == subjectPersonID && entry.EventType == "readout_viewed" {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].OccurredAt.After(out[j].OccurredAt)
	})
	return out, nil
}

func (s *Store) GetRetentionPolicy(_ context.Context, _ models.ActorContext) (models.RetentionPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policy, nil
}

func (s *Store) UpdateRetentionDays(_ context.Context, _ models.ActorContext, days int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if days <= 0 || days > models.DefaultRetentionDays {
		return models.ErrRetentionIncrease
	}
	if days > s.policy.RetentionDays {
		return models.ErrRetentionIncrease
	}
	s.policy.RetentionDays = days
	s.policy.UpdatedAt = now.UTC()
	return nil
}

func (s *Store) SaveLitigationHold(_ context.Context, _ models.ActorContext, hold models.LitigationHold) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hold.ID == uuid.Nil {
		hold.ID = uuid.New()
	}
	if hold.CreatedAt.IsZero() {
		hold.CreatedAt = time.Now().UTC()
	}
	hold.Active = true
	s.holds[hold.ID] = hold
	return nil
}

func (s *Store) ReleaseLitigationHold(_ context.Context, _ models.ActorContext, holdID uuid.UUID, releasedBy uuid.UUID, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.holds[holdID]
	if !ok {
		return models.ErrNotFound
	}
	t := now.UTC()
	h.Active = false
	h.ReleasedBy = &releasedBy
	h.ReleasedAt = &t
	s.holds[holdID] = h
	return nil
}

func (s *Store) ListLitigationHolds(_ context.Context, _ models.ActorContext) ([]models.LitigationHold, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.LitigationHold, 0, len(s.holds))
	for _, h := range s.holds {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (s *Store) isHeldLocked(personID *uuid.UUID) bool {
	for _, h := range s.holds {
		if !h.Active {
			continue
		}
		if h.ScopeType == "org" {
			return true
		}
		if h.ScopeType == "person" && personID != nil && h.PersonID != nil && *h.PersonID == *personID {
			return true
		}
	}
	return false
}

func (s *Store) PurgeExpiredRoutine(_ context.Context, _ models.ActorContext, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowUTC := now.UTC()
	if s.isHeldLocked(nil) {
		return 0, nil
	}
	removedSignals := make(map[uuid.UUID]struct{})
	for id, sig := range s.signals {
		if s.isHeldLocked(sig.PersonID) {
			continue
		}
		if !sig.RetentionUntil.After(nowUTC) {
			removedSignals[id] = struct{}{}
			delete(s.signals, id)
		}
	}
	s.cascadeRemoveDependentArtifactsLocked(removedSignals, nil)

	// Departed staff grace period (30 days): remove per-person readouts unless held
	grace := time.Duration(s.policy.DepartedGraceDays) * 24 * time.Hour
	purgedCount := len(removedSignals)
	for pID, p := range s.persons {
		if p.Status == models.PersonDeparted && p.DepartedAt != nil && nowUTC.Sub(*p.DepartedAt) >= grace {
			if s.isHeldLocked(&pID) {
				continue
			}
			for rID, ro := range s.readouts {
				if ro.PersonID == pID {
					for _, cl := range ro.Claims {
						delete(s.annotations, cl.ID)
					}
					delete(s.readouts, rID)
					purgedCount++
				}
			}
		}
	}
	return purgedCount, nil
}
