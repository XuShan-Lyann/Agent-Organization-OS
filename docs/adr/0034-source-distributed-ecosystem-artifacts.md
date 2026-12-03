# ADR-0034: Ecosystem artifacts stay source-distributed and reviewable

- Status: Accepted
- Date: 2026-12-01

## Context

Phase 6 adds a remote-connector SDK, portable team templates and a generated
skill registry. Each could be published as a separate package, or could become a
server-side feature that creates records directly. Publishing creates version,
signing, support and supply-chain obligations the project cannot yet meet. A
template-instantiation endpoint would add a second path to create organizations,
tasks and leases, with permission and idempotency semantics that no longer live
in one Store command.

## Decision

- `sdk/adapter` is a source-distributed Go package inside this repository. It
  implements the connector protocol but grants no authority; a human still
  registers the endpoint, pin, token reference and program allowlist. There is
  no published module version or generated binding yet.
- `templates/teams/*.json` is a reviewed format, not an API. Validation checks
  structure, ownership, dependencies and cycles; it does not create records or
  start agents. A human must use the existing project/task commands.
- `skills/registry.json` is generated from `SKILL.md` frontmatter by
  `tools/skillregistry`. The generated index is checked in and `-check` fails on
  drift; it is not hand-edited and does not load or execute a skill.
- These artifacts may be promoted to published packages or instantiation
  endpoints later, but only with a new ADR, a compatibility policy and tests for
  the new authority path.

## Alternatives

- **Publish npm/PyPI/Go modules now.** Rejected: no release cadence, signing or
  support process exists, and a published connector SDK would imply a stability
  guarantee the protocol does not yet have.
- **Add `POST /v1/team-templates/{id}/instantiate`.** Rejected for this
  increment: it would need transactional creation of an organization, project,
  tasks and role bindings, plus idempotency and rollback semantics. The format
  is useful for review before that authority exists.
- **Generate the registry at server startup.** Rejected: the server would parse
  untrusted skill files at runtime, and the checked-in index would no longer be
  reviewable in a diff.

## Consequences

- Users can read, review and run all three artifacts without a network install.
- The project avoids implying package stability, model quality or template
  instantiation that tests do not prove.
- Promotion requires deliberate work: package publication, versioning, signing
  and a new authority path are all still open.
- The skill registry can lag a new `SKILL.md` until the generator is rerun; CI
  or a reviewer must run `-check`.

## Follow-up

- Decide whether `sdk/adapter` gets a semantic version and a published module.
- Design template instantiation as one transactional Store command if it is
  pursued.
- Wire `tools/skillregistry -check` into CI.
