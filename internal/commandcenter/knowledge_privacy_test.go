// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func privacyResponse(t *testing.T, body string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func requirePrivacyCleared(t *testing.T, got map[string]any, before KnowledgeEntry, version int64) {
	t.Helper()
	refs, ok := got["evidence_refs"].([]any)
	if got["title"] != "" || got["content"] != "" || !ok || len(refs) != 0 || got["status"] != before.Status || got["version"] != float64(version) || got["redacted_by"] != operator.ActorID || got["redaction_reason"] != "privacy" {
		t.Fatalf("privacy response did not preserve state/version and clear content: %+v", got)
	}
	if ts, ok := got["redacted_at"].(float64); !ok || ts <= 0 {
		t.Fatalf("missing redaction fact: %+v", got)
	}
	if before.DecidedBy != "" && (got["decided_by"] != before.DecidedBy || got["decision_reason"] != before.DecisionReason || got["decided_at"] != float64(before.DecidedAt)) {
		t.Fatalf("original decision metadata changed: %+v", got)
	}
}

func TestKnowledgePrivacyRedactionPreservesStatusAcrossLifecycle(t *testing.T) {
	for _, scenario := range []struct{ state, workspace string }{
		{"draft", "active"},
		{"rejected", "active"},
		{"published", "active"},
		{"deprecated", "active"},
		{"draft", "paused"},
		{"published", "archived"},
		{"rejected", "cancelled"},
	} {
		t.Run(scenario.state+"-"+scenario.workspace, func(t *testing.T) {
			s := setup(t)
			reviewer := secondHuman(t, s, "privacy-reviewer", RoleReviewer)
			writer := secondHuman(t, s, "privacy-writer", RoleOperator)
			viewer := secondHuman(t, s, "privacy-viewer", RoleViewer)
			human := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
				switch r.Header.Get("Authorization") {
				case "reviewer":
					return reviewer, nil
				case "writer":
					return writer, nil
				case "viewer":
					return viewer, nil
				case "mock":
					return mock, nil
				default:
					return operator, nil
				}
			})
			const id = "privacy-note"
			const prefix = "/v1/workspaces/default/knowledge/" + id
			const submitBody = `{"id":"privacy-note","kind":"task_summary","title":"Synthetic private title","content":"Synthetic private note","evidence_refs":["synthetic-ref"]}`
			submitted := request(human, http.MethodPost, "/v1/projects/demo/knowledge", "owner", "privacy-submit", submitBody)
			if submitted.Code != 200 {
				t.Fatalf("submit=%d %s", submitted.Code, submitted.Body.String())
			}
			var draft KnowledgeEntry
			if err := json.Unmarshal(submitted.Body.Bytes(), &draft); err != nil {
				t.Fatal(err)
			}
			current := draft
			var decision *DecideKnowledgeEntryInput
			if scenario.state != "draft" {
				in := DecideKnowledgeEntryInput{Version: draft.Version, Approve: scenario.state != "rejected", Reason: "original governance review"}
				decision = &in
				current = okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, reviewer, "privacy-approve", DefaultWorkspace, id, in))
			}
			if scenario.state == "deprecated" {
				current = okVal[KnowledgeEntry](t)(s.DeprecateKnowledgeEntry(ctx, reviewer, "privacy-deprecate", DefaultWorkspace, id, KnowledgeTransitionInput{Version: current.Version, Reason: "original deprecation"}))
			}
			switch scenario.workspace {
			case "paused":
				okVal[Workspace](t)(s.PauseWorkspace(ctx, operator, "privacy-pause", DefaultWorkspace, LifecycleCommand{Version: 1}))
			case "archived":
				okVal[Project](t)(s.ArchiveProject(ctx, operator, "privacy-archive-project", "demo", LifecycleCommand{Version: 1}))
				okVal[Workspace](t)(s.ArchiveWorkspace(ctx, operator, "privacy-archive-workspace", DefaultWorkspace, LifecycleCommand{Version: 1}))
			case "cancelled":
				okVal[Workspace](t)(s.CancelWorkspace(ctx, operator, "privacy-cancel", DefaultWorkspace, LifecycleCommand{Version: 1}))
			}
			raw := fmt.Sprintf(`{"version":%d,"reason":"privacy"}`, current.Version)
			for _, actor := range []string{"reviewer", "writer", "viewer", "mock"} {
				response := request(human, http.MethodPost, prefix+"/redact", actor, "privacy-denied-"+actor, raw)
				if response.Code != 403 {
					t.Errorf("%s redaction status=%d want 403", actor, response.Code)
				}
			}
			stale := request(human, http.MethodPost, prefix+"/redact", "owner", "privacy-stale", fmt.Sprintf(`{"version":%d,"reason":"privacy"}`, current.Version+1))
			if stale.Code != 409 {
				t.Errorf("stale=%d want 409", stale.Code)
			}
			invalid := request(human, http.MethodPost, prefix+"/redact", "owner", "privacy-bad-reason", fmt.Sprintf(`{"version":%d,"reason":"arbitrary text"}`, current.Version))
			if invalid.Code != 400 {
				t.Errorf("invalid reason=%d want 400", invalid.Code)
			}
			response := request(human, http.MethodPost, prefix+"/redact", "owner", "privacy-redact", raw)
			if response.Code != 200 {
				t.Fatalf("owner redaction status=%d body=%s", response.Code, response.Body.String())
			}
			got := privacyResponse(t, response.Body.String())
			requirePrivacyCleared(t, got, current, current.Version+1)
			replay := request(human, http.MethodPost, prefix+"/redact", "owner", "privacy-redact", raw)
			if replay.Code != 200 || replay.Body.String() != response.Body.String() {
				t.Fatalf("redaction receipt changed: %d %s", replay.Code, replay.Body.String())
			}
			// On an active project, historic draft receipts still return the original
			// status/version, with privacy facts and cleared fields.
			if scenario.workspace == "active" {
				r := request(human, http.MethodPost, "/v1/projects/demo/knowledge", "owner", "privacy-submit", submitBody)
				if r.Code != 200 {
					t.Fatalf("submission replay status=%d %s", r.Code, r.Body.String())
				}
				requirePrivacyCleared(t, privacyResponse(t, r.Body.String()), draft, draft.Version)
				if decision != nil {
					result := okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, reviewer, "privacy-approve", DefaultWorkspace, id, *decision))
					blob, _ := json.Marshal(result)
					before := draft
					before.Version++
					if decision.Approve {
						before.Status = "published"
					} else {
						before.Status = "rejected"
					}
					before.DecidedBy = reviewer.ActorID
					before.DecisionReason = decision.Reason
					before.DecidedAt = result.DecidedAt
					requirePrivacyCleared(t, privacyResponse(t, string(blob)), before, before.Version)
				}
				later := request(human, http.MethodPost, prefix+"/decide", "reviewer", "privacy-later", fmt.Sprintf(`{"version":%d,"approve":true,"reason":"cannot publish cleared content"}`, current.Version+1))
				if later.Code != 409 {
					t.Errorf("later decision status=%d want conflict", later.Code)
				}
			}
			listed := request(human, http.MethodGet, "/v1/workspaces/default/knowledge", "owner", "", "")
			var entries []json.RawMessage
			if listed.Code != 200 || json.Unmarshal(listed.Body.Bytes(), &entries) != nil || len(entries) != 1 {
				t.Fatalf("list %d %s", listed.Code, listed.Body.String())
			}
			requirePrivacyCleared(t, privacyResponse(t, string(entries[0])), current, current.Version+1)
			versions := request(human, http.MethodGet, prefix+"/versions", "owner", "", "")
			var snapshots []map[string]any
			if versions.Code != 200 || json.Unmarshal(versions.Body.Bytes(), &snapshots) != nil {
				t.Fatalf("versions %d %s", versions.Code, versions.Body.String())
			}
			if current.PublishedVersion > 0 {
				if len(snapshots) != 1 || snapshots[0]["title"] != "" || snapshots[0]["content"] != "" || snapshots[0]["redacted_at"] == nil || snapshots[0]["revoked_at"] != nil || snapshots[0]["version"] != float64(current.PublishedVersion) {
					t.Fatalf("snapshot redaction changed publication facts: %+v", snapshots)
				}
			} else if len(snapshots) != 0 {
				t.Fatal("redaction created a publication")
			}
		})
	}
}

func TestKnowledgePrivacyRedactionScopeAndAtomicity(t *testing.T) {
	s := setup(t)
	input := NewKnowledgeDraft{ID: "same-privacy-id", Kind: KnowledgeKindTaskSummary, Title: "Synthetic title", Content: "Synthetic private content", EvidenceRefs: []string{"synthetic"}}
	draft := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "privacy-scope-submit", "demo", input))
	okVal[Workspace](t)(s.CreateWorkspace(ctx, operator, "privacy-other-workspace", "other", "Other workspace"))
	okVal[Project](t)(s.CreateProjectInWorkspace(ctx, operator, "privacy-other-project", "other", "other-project", "Other project"))
	other := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "privacy-other-submit", "other-project", input))
	outsider := Principal{TenantID: "other-privacy-tenant", ActorID: operator.ActorID, Kind: Human}
	okVal[Organization](t)(s.CreateOrganization(ctx, outsider, "privacy-other-org", "Other organization"))
	okVal[Project](t)(s.CreateProject(ctx, outsider, "privacy-other-tenant-project", "demo", "Other project"))
	tenant := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, outsider, "privacy-other-tenant-submit", "demo", input))
	redact := KnowledgePrivacyRedaction{Version: draft.Version, Reason: RedactConfidential}
	if _, err := s.db.Exec(`CREATE TRIGGER privacy_synthetic_failure BEFORE UPDATE OF response ON cc_command WHEN OLD.idempotency_key='privacy-scope-submit' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedactKnowledgeEntry(ctx, operator, "privacy-scope-redact", DefaultWorkspace, input.ID, redact); err == nil {
		t.Fatal("expected failure")
	}
	items := okVal[[]KnowledgeEntry](t)(s.KnowledgeEntries(ctx, operator, DefaultWorkspace))
	if len(items) != 1 || items[0].Content != draft.Content || items[0].Version != draft.Version || items[0].RedactedAt != 0 {
		t.Fatal("failed transaction changed entry")
	}
	if _, err := s.db.Exec(`DROP TRIGGER privacy_synthetic_failure`); err != nil {
		t.Fatal(err)
	}
	cleared := okVal[KnowledgeEntry](t)(s.RedactKnowledgeEntry(ctx, operator, "privacy-scope-redact", DefaultWorkspace, input.ID, redact))
	if cleared.RedactedAt == 0 || cleared.Status != draft.Status || cleared.Content != "" || cleared.Version != draft.Version+1 {
		t.Fatal(cleared)
	}
	_, err := s.RedactKnowledgeEntry(ctx, operator, "privacy-scope-redact", DefaultWorkspace, input.ID, KnowledgePrivacyRedaction{Version: draft.Version, Reason: RedactPrivacy})
	requireError(t, err, ErrConflict)
	_, err = s.RedactKnowledgeEntry(ctx, operator, "privacy-scope-again", DefaultWorkspace, input.ID, KnowledgePrivacyRedaction{Version: cleared.Version, Reason: RedactPrivacy})
	requireError(t, err, ErrConflict)
	replay := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "privacy-other-submit", "other-project", input))
	if replay.Content != other.Content || replay.RedactedAt != 0 {
		t.Fatal("other workspace receipt changed")
	}
	replay = okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, outsider, "privacy-other-tenant-submit", "demo", input))
	if replay.Content != tenant.Content || replay.RedactedAt != 0 {
		t.Fatal("other tenant receipt changed")
	}
	// The authorization fence belongs to the real host route too.
	var found bool
	for _, route := range HostRoutes() {
		if route.Path == "/v1/workspaces/{workspace}/knowledge/{entry}/redact" && len(route.Methods) == 1 && route.Methods[0] == http.MethodPost {
			found = true
		}
	}
	if !found {
		t.Fatal("host route missing")
	}
}

func TestMigrationV44PreservesExistingKnowledgeAndSnapshots(t *testing.T) {
	s := setup(t)
	input := NewKnowledgeDraft{ID: "legacy-privacy", Kind: KnowledgeKindTaskSummary, Title: "Synthetic title", Content: "Synthetic content", EvidenceRefs: []string{"synthetic"}}
	d := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "legacy-privacy-submit", "demo", input))
	p := okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, operator, "legacy-privacy-approve", DefaultWorkspace, d.ID, DecideKnowledgeEntryInput{Version: d.Version, Approve: true, Reason: "original review"}))
	for _, table := range []string{"cc_knowledge_entry", "cc_knowledge_entry_version"} {
		for _, column := range []string{"redacted_at", "redacted_by", "redaction_reason"} {
			if _, err := s.db.Exec("ALTER TABLE " + table + " DROP COLUMN " + column); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version=43`); err != nil {
		t.Fatal(err)
	}
	var path string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		reopened := okVal[*Store](t)(Open(path))
		var version int
		if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
			t.Fatal(version, err)
		}
		entries := okVal[[]KnowledgeEntry](t)(reopened.KnowledgeEntries(ctx, operator, DefaultWorkspace))
		snapshots := okVal[[]KnowledgeEntryVersion](t)(reopened.KnowledgeEntryVersions(ctx, operator, DefaultWorkspace, p.ID))
		if len(entries) != 1 || entries[0].Content != p.Content || entries[0].Status != p.Status || entries[0].Version != p.Version || entries[0].RedactedAt != 0 || len(snapshots) != 1 || snapshots[0].Content != p.Content || snapshots[0].RedactedAt != 0 {
			t.Fatal("migration changed existing knowledge data")
		}
		if err := reopened.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
