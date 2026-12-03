# Team templates

Team templates are portable JSON descriptions of a bounded team: roles, a task
DAG, per-task acceptance criteria and an estimated budget. They are reviewable
artifacts, not running agents. Loading a template with the validator does not
create an organization, start a harness or grant permission.

Validate every template from the repository root:

```powershell
go run ./tools/teamtemplate
```

The validator rejects unknown JSON fields, invalid IDs, duplicate roles or
tasks, unknown owners, unknown dependencies, dependency cycles, self-dependencies,
negative budgets, templates without a human or agent role, and roles that are
never assigned work.

## Templates

| File | Shape | Human gates |
| --- | --- | --- |
| `research-delivery.json` | Scope → research → outline → draft → verify → review | Scope and final acceptance |
| `incident-response.json` | Detect → diagnose → patch → verify → postmortem | Severity and postmortem |
| `content-review.json` | Brief → draft → (facts ∥ visuals) → approve | Brief and publication |

## Schema

The machine-readable JSON Schema is [`../team-schema.json`](../team-schema.json).
The Go validator in `internal/teamtemplate` is authoritative for cross-field
rules such as acyclicity and role assignment; JSON Schema alone cannot express
all of them.

### Optional read-only collaboration contracts

The `openagent.team/v1` task format also supports these optional fields:

| Field | Meaning |
| --- | --- |
| `evidence_mode` | Declared evidence boundary: `fixture`, `artifact` or `live`. It does not enable live execution. |
| `produces` | Array of output declarations with an `id` and optional interface terms in `provides`. |
| `consumes` | Array of inputs identifying `artifact_id`, `producer`, `evidence_mode` and optional `requires` interface terms. |
| `acceptance_criteria` | Array of criteria with an explicit `id`, `expected` outcome and optional `flow` / `action`. |

Omitting `consumes` means no input boundary was declared; `"consumes": []`
explicitly declares no inputs. `"consumes": null` is invalid. Go JSON encoding
preserves the distinction when a template is saved and loaded again. Existing
templates can omit all four fields. The Go validator checks producer uniqueness,
upstream reachability, interface coverage and declared evidence boundaries;
these checks are planning diagnostics, not approval or runtime authorization.

Regression tests in `internal/teamtemplate/serialization_test.go` cover the
three repository templates, a synthetic contract and field/enum alignment with
the machine-readable schema.

## Status

This increment defines and validates the format. There is no REST endpoint that
instantiates a template into Command Center records yet. Until that exists, a
template is a reviewed plan that a human must create through the existing
project/task API.
