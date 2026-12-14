# Unsung

Unsung surfaces the impact that normally goes unseen: it links a person's work
to outcomes stakeholders and customers actually cared about, confirmed by their
manager — framed as recognition and retention, never ranking or firing.

**Anti-goals, on purpose:** no rankings, no leaderboards, no per-person export,
no automated firing decisions, no scores. Every claim in a read-out cites the
specific signal it came from — no uncited claims, ever.

## Status: fixture-only MVP implemented (pre-real-workspace)

Issues `06`–`15` from the backlog are implemented and runnable against synthetic
fixture data (`fixtures/acme/`). Real-workspace OAuth onboarding (issue `18`),
semantic matching (issue `16`), and the V2 Burnout Engine (issue `17`) remain
gated per ADR-0002, ADR-0010, and ADR-0012.

## How to self-host

Run the full containerized app + PostgreSQL 16 stack with synthetic Acme
Robotics fixtures:

```bash
docker compose up --build -d
```

Then open [http://localhost:8080](http://localhost:8080) (CHRO default view), or
test specific views and API guardrails:

- Employee self-view & view log: `http://localhost:8080/me?person_id=11111111-1111-1111-1111-111111111101`
- Team aggregate (zero rankings): `http://localhost:8080/views/team?team=core-platform`
- CEO aggregate (aggregate-only): `http://localhost:8080/views/ceo`
- Compliance, retention & holds: `http://localhost:8080/admin/compliance`
- Immutable audit log: `http://localhost:8080/admin/audit`
- Anti-surveillance refusals (`403 Forbidden`): `/api/v1/rankings`, `/api/v1/persons/{id}/export`, `/api/v1/who-to-cut`, `/api/v1/readouts/{id}/bulk-confirm`

Run tests locally (unit + race detector):

```bash
go vet ./...
go test -race ./...
```

Run with PostgreSQL integration tests:

```bash
TEST_DATABASE_URL="postgres://unsung:unsung@localhost:5432/unsung?sslmode=disable" go test -race -v ./internal/adapters/postgres/...
```

## Live demo

Coming soon — a link will go here once a fixture-data instance is live.

## Talk to me

Want a walkthrough? Book time here: `<TODO: cal.com link>` — no cold outreach
happens from this project; this is the only ask-first channel.

## Contributing

Not accepting external PRs yet. Open an issue to discuss ideas or questions in
the meantime.

## License

[GNU Affero General Public License v3.0](LICENSE).
