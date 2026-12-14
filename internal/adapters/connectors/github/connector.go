package github

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

var coAuthorRe = regexp.MustCompile(`(?im)^Co-authored-by:\s*(.+?)\s*$`)
var angleHandleRe = regexp.MustCompile(`<([^>]+)>`)

type Connector struct{}

func NewConnector() *Connector {
	return &Connector{}
}

func (c *Connector) Manifest() models.ConnectorManifest {
	return models.ConnectorManifest{
		Source:      models.SourceGitHub,
		DisplayName: "GitHub (Read-Only Fixtures)",
		ReadOnly:    true,
		Boundary:    "Public/org pull requests, reviews, and review comments only; no write scopes.",
		Scopes: []models.ScopeDoc{
			{Scope: "pull_requests:read", Description: "Read pull request titles, links, and co-author trailers", ReadOnly: true},
			{Scope: "metadata:read", Description: "Read repository and PR metadata for explicit feature keys", ReadOnly: true},
			{Scope: "contents:read", Description: "Read review comment excerpts and pre-release catch notes", ReadOnly: true},
		},
	}
}

type fixturePayload struct {
	Repository     string          `json:"repository"`
	PullRequests   []prFixture     `json:"pull_requests"`
	Reviews        []reviewFixture `json:"reviews"`
	ReviewComments []commentFixture `json:"review_comments"`
}

type prFixture struct {
	Number     int       `json:"number"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	Author     string    `json:"author"`
	FeatureKey string    `json:"feature_key"`
	URL        string    `json:"url"`
	CreatedAt  time.Time `json:"created_at"`
}

type reviewFixture struct {
	ID                   string    `json:"id"`
	PRNumber             int       `json:"pr_number"`
	Reviewer             string    `json:"reviewer"`
	FeatureKey           string    `json:"feature_key"`
	State                string    `json:"state"`
	CatchesPreReleaseBug bool      `json:"catches_pre_release_bug"`
	Body                 string    `json:"body"`
	URL                  string    `json:"url"`
	SubmittedAt          time.Time `json:"submitted_at"`
}

type commentFixture struct {
	ID         string    `json:"id"`
	PRNumber   int       `json:"pr_number"`
	Author     string    `json:"author"`
	FeatureKey string    `json:"feature_key"`
	Body       string    `json:"body"`
	URL        string    `json:"url"`
	CreatedAt  time.Time `json:"created_at"`
}

func (c *Connector) IngestFixtures(
	_ context.Context,
	raw []byte,
	_ models.SourceConfig,
	resolver func(source models.SourceName, externalID string) (*models.Person, error),
	retentionDays int,
) (ports.IngestOutput, error) {
	var payload fixturePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ports.IngestOutput{}, fmt.Errorf("%w: parse github fixtures: %v", models.ErrInvalidInput, err)
	}
	if retentionDays <= 0 {
		retentionDays = models.DefaultRetentionDays
	}
	var out ports.IngestOutput

	for _, pr := range payload.PullRequests {
		extID := fmt.Sprintf("gh-pr-%d", pr.Number)
		if pr.Number <= 0 || strings.TrimSpace(pr.Title) == "" || strings.TrimSpace(pr.URL) == "" || strings.TrimSpace(pr.Author) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed PR fixture: missing number, title, author, or url"})
			continue
		}
		person, err := resolver(models.SourceGitHub, pr.Author)
		if err != nil {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: fmt.Sprintf("resolve author %q: %v", pr.Author, err)})
			continue
		}
		if person == nil {
			continue
		}
		coAuthors := parseCoAuthors(pr.Body)
		meta := map[string]any{
			"repository": payload.Repository,
			"pr_number":  pr.Number,
			"role_label": "fixed",
		}
		if len(coAuthors) > 0 {
			meta["co_authors"] = coAuthors
		}
		occ := pr.CreatedAt.UTC()
		out.Signals = append(out.Signals, models.Signal{
			ID:             uuid.New(),
			PersonID:       &person.ID,
			TeamID:         person.TeamID,
			Source:         models.SourceGitHub,
			SignalType:     models.SignalPRAuthored,
			ExternalID:     extID,
			SourceRef:      pr.URL,
			Summary:        fmt.Sprintf("PR #%d: %s", pr.Number, strings.TrimSpace(pr.Title)),
			FeatureKey:     strings.TrimSpace(pr.FeatureKey),
			Metadata:       meta,
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})
		for _, ca := range coAuthors {
			handle := extractHandle(ca)
			if handle == "" {
				continue
			}
			coPerson, err := resolver(models.SourceGitHub, handle)
			if err != nil || coPerson == nil {
				out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID + "-coauthor-" + handle, Reason: fmt.Sprintf("resolve co-author %q: %v", handle, err)})
				continue
			}
			out.Signals = append(out.Signals, models.Signal{
				ID:             uuid.New(),
				PersonID:       &coPerson.ID,
				TeamID:         coPerson.TeamID,
				Source:         models.SourceGitHub,
				SignalType:     models.SignalPRCoAuthored,
				ExternalID:     fmt.Sprintf("%s-coauthor-%s", extID, handle),
				SourceRef:      pr.URL,
				Summary:        fmt.Sprintf("Co-authored PR #%d: %s", pr.Number, strings.TrimSpace(pr.Title)),
				FeatureKey:     strings.TrimSpace(pr.FeatureKey),
				Metadata:       map[string]any{"repository": payload.Repository, "pr_number": pr.Number, "role_label": "fixed"},
				OccurredAt:     occ,
				RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
			})
		}
	}

	for _, rev := range payload.Reviews {
		extID := "gh-rev-" + rev.ID
		if strings.TrimSpace(rev.ID) == "" || strings.TrimSpace(rev.Reviewer) == "" || strings.TrimSpace(rev.URL) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed review fixture"})
			continue
		}
		person, err := resolver(models.SourceGitHub, rev.Reviewer)
		if err != nil {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: fmt.Sprintf("resolve reviewer %q: %v", rev.Reviewer, err)})
			continue
		}
		if person == nil {
			continue
		}
		substantive := isSubstantiveReview(rev.Body) || rev.CatchesPreReleaseBug
		sigType := models.SignalPRReviewed
		roleLabel := "reviewed"
		if rev.CatchesPreReleaseBug {
			sigType = models.SignalPreventionCatch
			roleLabel = "detected"
		}
		occ := rev.SubmittedAt.UTC()
		out.Signals = append(out.Signals, models.Signal{
			ID:         uuid.New(),
			PersonID:   &person.ID,
			TeamID:     person.TeamID,
			Source:     models.SourceGitHub,
			SignalType: sigType,
			ExternalID: extID,
			SourceRef:  rev.URL,
			Summary:    truncateExcerpt(fmt.Sprintf("Review (%s) on PR #%d: %s", rev.State, rev.PRNumber, strings.TrimSpace(rev.Body)), 240),
			FeatureKey: strings.TrimSpace(rev.FeatureKey),
			Metadata: map[string]any{
				"pr_number":               rev.PRNumber,
				"state":                   rev.State,
				"substantive_review":      substantive,
				"catches_pre_release_bug": rev.CatchesPreReleaseBug,
				"role_label":              roleLabel,
			},
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})
	}

	for _, rc := range payload.ReviewComments {
		extID := "gh-rc-" + rc.ID
		if strings.TrimSpace(rc.ID) == "" || strings.TrimSpace(rc.Author) == "" || strings.TrimSpace(rc.URL) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed review comment fixture"})
			continue
		}
		person, err := resolver(models.SourceGitHub, rc.Author)
		if err != nil {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: fmt.Sprintf("resolve commenter %q: %v", rc.Author, err)})
			continue
		}
		if person == nil {
			continue
		}
		substantive := isSubstantiveReview(rc.Body)
		occ := rc.CreatedAt.UTC()
		out.Signals = append(out.Signals, models.Signal{
			ID:         uuid.New(),
			PersonID:   &person.ID,
			TeamID:     person.TeamID,
			Source:     models.SourceGitHub,
			SignalType: models.SignalReviewComment,
			ExternalID: extID,
			SourceRef:  rc.URL,
			Summary:    truncateExcerpt(fmt.Sprintf("Review comment on PR #%d: %s", rc.PRNumber, strings.TrimSpace(rc.Body)), 240),
			FeatureKey: strings.TrimSpace(rc.FeatureKey),
			Metadata: map[string]any{
				"pr_number":          rc.PRNumber,
				"substantive_review": substantive,
				"role_label":         "reviewed",
			},
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})
	}

	return out, nil
}

func parseCoAuthors(body string) []string {
	matches := coAuthorRe.FindAllStringSubmatch(body, -1)
	var out []string
	for _, m := range matches {
		if len(m) > 1 {
			val := strings.TrimSpace(m[1])
			if val != "" {
				out = append(out, val)
			}
		}
	}
	return out
}

func extractHandle(trailer string) string {
	m := angleHandleRe.FindStringSubmatch(trailer)
	if len(m) > 1 {
		h := strings.TrimSpace(m[1])
		if idx := strings.Index(h, "@"); idx > 0 {
			return h[:idx]
		}
		return h
	}
	return ""
}

func isSubstantiveReview(body string) bool {
	clean := strings.TrimSpace(strings.ToLower(body))
	if len(clean) < 25 {
		return false
	}
	switch clean {
	case "lgtm", "looks good", "looks good to me", "+1", "ship it", "approved":
		return false
	}
	return true
}

func truncateExcerpt(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}
