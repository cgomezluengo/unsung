package services

import (
	"context"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

type EmployeeService struct {
	store ports.Store
}

func NewEmployeeService(store ports.Store) *EmployeeService {
	return &EmployeeService{store: store}
}

func (e *EmployeeService) DeliverNotice(ctx context.Context, actor models.ActorContext, personID uuid.UUID, now time.Time) error {
	if actor.Role != models.RoleSystem && actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		return models.ErrForbidden
	}
	if err := e.store.DeliverNotice(ctx, actor, personID, now.UTC(), models.VerbatimNoticeClause); err != nil {
		return err
	}
	subj := personID
	return e.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "notice_delivered",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subj,
		ResourceType:    "person",
		ResourceID:      personID.String(),
		Details:         map[string]any{"clause": models.VerbatimNoticeClause},
		OccurredAt:      now.UTC(),
	})
}

func (e *EmployeeService) SubjectViewLog(ctx context.Context, actor models.ActorContext) ([]models.AuditLog, error) {
	subjectID := actor.PersonID
	if subjectID == uuid.Nil {
		subjectID = actor.ActorID
	}
	return e.store.ListSubjectViewLogs(ctx, actor, subjectID)
}

func (e *EmployeeService) AnnotateClaim(ctx context.Context, actor models.ActorContext, claimID uuid.UUID, body string) error {
	clean := strings.TrimSpace(body)
	if clean == "" {
		return models.ErrInvalidInput
	}
	subjectID := actor.PersonID
	if subjectID == uuid.Nil {
		subjectID = actor.ActorID
	}
	ann := models.ClaimAnnotation{
		ID:        uuid.New(),
		ClaimID:   claimID,
		PersonID:  subjectID,
		Body:      clean,
		CreatedAt: time.Now().UTC(),
	}
	if err := e.store.SaveClaimAnnotation(ctx, actor, ann); err != nil {
		return err
	}
	return e.store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "claim_annotated_by_employee",
		ActorID:         actor.ActorID,
		ActorRole:       actor.Role,
		ImpersonatedBy:  actor.ImpersonatedBy,
		SubjectPersonID: &subjectID,
		ResourceType:    "impact_claim",
		ResourceID:      claimID.String(),
		OccurredAt:      ann.CreatedAt,
	})
}

func (e *EmployeeService) OwnEvidence(ctx context.Context, actor models.ActorContext) (map[string]any, error) {
	subjectID := actor.PersonID
	if subjectID == uuid.Nil {
		subjectID = actor.ActorID
	}
	person, err := e.store.GetPerson(ctx, actor, subjectID)
	if err != nil {
		return nil, err
	}
	signals, err := e.store.ListSignalsByPerson(ctx, actor, subjectID)
	if err != nil {
		return nil, err
	}
	var readout *models.ImpactReadout
	if ro, err := e.store.GetLatestReadout(ctx, actor, subjectID); err == nil {
		readout = &ro
	}
	viewLog, err := e.store.ListSubjectViewLogs(ctx, actor, subjectID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"synthetic_watermark": models.SyntheticWatermark,
		"person":              person,
		"notice_clause":       person.NoticeClause,
		"signals":             signals,
		"readout":             readout,
		"view_log":            viewLog,
	}, nil
}
