package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestIdentityResolutionCollapsesMultiSourceAndFlagsSpecialAccounts(t *testing.T) {
	store := memory.NewStore()
	svc := services.NewIdentityService(store)
	ctx := context.Background()
	sys := models.SystemActor()

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	jordanID := uuid.MustParse("11111111-1111-1111-1111-111111111110")
	jaimeID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	alexID := uuid.MustParse("11111111-1111-1111-1111-111111111109")

	for _, p := range []models.Person{
		{ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", EmploymentType: models.EmploymentFullTime, Status: models.PersonActive},
		{ID: jordanID, DisplayName: "Jordan Smith", Role: models.RoleEmployee, TeamID: "growth-eng", EmploymentType: models.EmploymentFullTime, Status: models.PersonActive},
		{ID: jaimeID, DisplayName: "Jaime Smith", Role: models.RoleEmployee, TeamID: "core-platform", EmploymentType: models.EmploymentFullTime, Status: models.PersonActive},
		{ID: alexID, DisplayName: "Alex Rivera", Role: models.RoleEmployee, TeamID: "core-platform", EmploymentType: models.EmploymentContractor, Status: models.PersonActive},
	} {
		if err := store.UpsertPerson(ctx, sys, p); err != nil {
			t.Fatalf("upsert person: %v", err)
		}
	}

	if err := svc.RegisterConfirmed(ctx, sys, models.SourceGitHub, "ana-m", "@ana-m", anaID); err != nil {
		t.Fatalf("register github: %v", err)
	}
	if err := svc.RegisterConfirmed(ctx, sys, models.SourceSlack, "U_ANA", "@ana", anaID); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	if err := svc.RegisterSpecialAccount(ctx, sys, models.SourceGitHub, "dependabot[bot]", "dependabot[bot]", "bot"); err != nil {
		t.Fatalf("register bot: %v", err)
	}
	if err := svc.RegisterSpecialAccount(ctx, sys, models.SourceGitHub, "release-shared@acme.example", "release-shared@acme.example", "shared_account"); err != nil {
		t.Fatalf("register shared: %v", err)
	}
	if err := svc.RegisterContractor(ctx, sys, models.SourceGitHub, "alex-contractor", "@alex-contractor", alexID); err != nil {
		t.Fatalf("register contractor: %v", err)
	}
	if err := svc.RegisterAmbiguous(ctx, sys, models.SourceGitHub, "j.smith", "j.smith", []uuid.UUID{jordanID, jaimeID}); err != nil {
		t.Fatalf("register ambiguous: %v", err)
	}

	p1, err := svc.Resolve(ctx, sys, models.SourceGitHub, "ana-m")
	if err != nil || p1 == nil || p1.ID != anaID {
		t.Fatalf("expected Ana from github, got %+v, err=%v", p1, err)
	}
	p2, err := svc.Resolve(ctx, sys, models.SourceSlack, "U_ANA")
	if err != nil || p2 == nil || p2.ID != anaID {
		t.Fatalf("expected Ana from slack, got %+v, err=%v", p2, err)
	}

	// Bots and shared accounts are excluded (nil person, no error)
	botP, err := svc.Resolve(ctx, sys, models.SourceGitHub, "dependabot[bot]")
	if err != nil || botP != nil {
		t.Fatalf("expected nil person for bot, got %+v err=%v", botP, err)
	}
	sharedP, err := svc.Resolve(ctx, sys, models.SourceGitHub, "release-shared@acme.example")
	if err != nil || sharedP != nil {
		t.Fatalf("expected nil person for shared account, got %+v err=%v", sharedP, err)
	}

	// Contractor is explicitly flagged, never silently merged into another person
	identAlex, err := store.ResolveIdentity(ctx, sys, models.SourceGitHub, "alex-contractor")
	if err != nil || identAlex.Status != models.IdentityFlaggedContractor {
		t.Fatalf("expected contractor flagged status, got %+v err=%v", identAlex, err)
	}

	// Ambiguous identity must fail Resolve with ErrUnreviewedRoster (never auto-merge)
	ambP, err := svc.Resolve(ctx, sys, models.SourceGitHub, "j.smith")
	if !errors.Is(err, models.ErrUnreviewedRoster) || ambP != nil {
		t.Fatalf("expected ErrUnreviewedRoster for ambiguous match, got p=%+v err=%v", ambP, err)
	}

	// Gate blocks read-out generation while pending_review exists
	if err := svc.EnsureRosterReviewed(ctx, sys); !errors.Is(err, models.ErrUnreviewedRoster) {
		t.Fatalf("expected EnsureRosterReviewed to fail with ErrUnreviewedRoster, got %v", err)
	}

	// Admin corrects ambiguous match to Jaime Smith -> now reviewed!
	identJ, err := store.ResolveIdentity(ctx, sys, models.SourceGitHub, "j.smith")
	if err != nil {
		t.Fatalf("resolve j.smith: %v", err)
	}
	chroActor := models.ActorContext{ActorID: uuid.MustParse("11111111-1111-1111-1111-111111111105"), Role: models.RoleCHRO}
	if err := svc.Correct(ctx, chroActor, identJ.ID, jaimeID, time.Now().UTC()); err != nil {
		t.Fatalf("correct identity: %v", err)
	}
	if err := svc.EnsureRosterReviewed(ctx, sys); err != nil {
		t.Fatalf("expected roster reviewed after correction, got %v", err)
	}
	resolvedJ, err := svc.Resolve(ctx, sys, models.SourceGitHub, "j.smith")
	if err != nil || resolvedJ == nil || resolvedJ.ID != jaimeID {
		t.Fatalf("expected Jaime after correction, got %+v err=%v", resolvedJ, err)
	}
}
