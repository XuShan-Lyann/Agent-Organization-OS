// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
)

func assertClearedKnowledgeReceipt(t *testing.T, original, got KnowledgeEntry) {
	t.Helper()
	original.Title = ""
	original.Content = ""
	original.EvidenceRefs = []string{}
	if !reflect.DeepEqual(original, got) {
		t.Errorf("receipt not redacted while preserving metadata: got %+v want %+v", got, original)
	}
}

func TestKnowledgeRevocationScrubsHistoricalReceipts(t *testing.T) {
	s := setup(t)
	reviewer := secondHuman(t, s, "kb-receipt-reviewer", RoleReviewer)
	input := NewKnowledgeDraft{ID: "same-id", Kind: KnowledgeKindTaskSummary, Title: "Synthetic confidential title", Content: "Synthetic confidential note", EvidenceRefs: []string{"synthetic-ref"}}
	draft := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, mock, "receipt-submit", "demo", input))
	approve := DecideKnowledgeEntryInput{Version: draft.Version, Approve: true, Reason: "reviewed"}
	published := okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, reviewer, "receipt-approve", DefaultWorkspace, input.ID, approve))
	deprecate := KnowledgeTransitionInput{Version: published.Version, Reason: "superseded"}
	deprecated := okVal[KnowledgeEntry](t)(s.DeprecateKnowledgeEntry(ctx, reviewer, "receipt-deprecate", DefaultWorkspace, input.ID, deprecate))

	// Same entry ID in another workspace must not be altered.
	okVal[Workspace](t)(s.CreateWorkspace(ctx, operator, "receipt-workspace", "other", "Other workspace"))
	okVal[Project](t)(s.CreateProjectInWorkspace(ctx, operator, "receipt-project", "other", "elsewhere", "Other project"))
	other := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "receipt-other", "elsewhere", input))
	// Same entry ID and workspace ID in another tenant must also survive.
	outsider := Principal{TenantID: "other-tenant", ActorID: operator.ActorID, Kind: Human}
	okVal[Organization](t)(s.CreateOrganization(ctx, outsider, "receipt-org", "Other organization"))
	okVal[Project](t)(s.CreateProject(ctx, outsider, "receipt-proj", "demo", "Other project"))
	tenantEntry := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, outsider, "receipt-tenant", "demo", input))

	revoke := KnowledgeTransitionInput{Version: deprecated.Version, Reason: "privacy request"}
	revoked := okVal[KnowledgeEntry](t)(s.RevokeKnowledgeEntry(ctx, operator, "receipt-revoke", DefaultWorkspace, input.ID, revoke))
	assertClearedKnowledgeReceipt(t, draft, okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, mock, "receipt-submit", "demo", input)))
	assertClearedKnowledgeReceipt(t, published, okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, reviewer, "receipt-approve", DefaultWorkspace, input.ID, approve)))
	assertClearedKnowledgeReceipt(t, deprecated, okVal[KnowledgeEntry](t)(s.DeprecateKnowledgeEntry(ctx, reviewer, "receipt-deprecate", DefaultWorkspace, input.ID, deprecate)))
	if got := okVal[KnowledgeEntry](t)(s.RevokeKnowledgeEntry(ctx, operator, "receipt-revoke", DefaultWorkspace, input.ID, revoke)); !reflect.DeepEqual(got, revoked) {
		t.Errorf("revoke receipt changed: %+v", got)
	}
	if got := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "receipt-other", "elsewhere", input)); !reflect.DeepEqual(got, other) {
		t.Errorf("other workspace receipt changed: %+v", got)
	}
	if got := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, outsider, "receipt-tenant", "demo", input)); !reflect.DeepEqual(got, tenantEntry) {
		t.Errorf("other tenant receipt changed: %+v", got)
	}
	changed := input
	changed.Title = "different request"
	_, err := s.SubmitKnowledgeDraft(ctx, mock, "receipt-submit", "demo", changed)
	requireError(t, err, ErrConflict)
	// The response stored in the database itself must be scrubbed, not merely
	// masked while returning it to the caller.
	var unredacted int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND idempotency_key IN ('receipt-submit','receipt-approve','receipt-deprecate') AND (json_extract(response,'$.title')<>'' OR json_extract(response,'$.content')<>'' OR json_array_length(response,'$.evidence_refs')<>0)`, operator.TenantID).Scan(&unredacted); err != nil || unredacted != 0 {
		t.Errorf("unredacted receipts=%d err=%v", unredacted, err)
	}
}

func TestMigrationV43ScrubsPreviouslyRevokedKnowledgeReceipts(t *testing.T) {
	s := setup(t)
	input := NewKnowledgeDraft{ID: "legacy-note", Kind: KnowledgeKindTaskSummary, Title: "Legacy synthetic title", Content: "Legacy synthetic content", EvidenceRefs: []string{"synthetic-ref"}}
	draft := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "legacy-submit", "demo", input))
	approve := DecideKnowledgeEntryInput{Version: draft.Version, Approve: true, Reason: "reviewed"}
	published := okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, operator, "legacy-approve", DefaultWorkspace, input.ID, approve))
	okVal[KnowledgeEntry](t)(s.RevokeKnowledgeEntry(ctx, operator, "legacy-revoke", DefaultWorkspace, input.ID, KnowledgeTransitionInput{Version: published.Version, Reason: "privacy"}))
	// Emulate the v42 bug using genuine historical response snapshots; preserve
	// the command keys and fingerprints, just like an existing affected DB.
	for key, entry := range map[string]KnowledgeEntry{"legacy-submit": draft, "legacy-approve": published} {
		data, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE cc_command SET response=? WHERE tenant_id=? AND idempotency_key=?`, string(data), operator.TenantID, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version=42`); err != nil {
		t.Fatal(err)
	}
	var seq int
	var name, path string
	if err := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		reopened := okVal[*Store](t)(Open(path))
		assertClearedKnowledgeReceipt(t, draft, okVal[KnowledgeEntry](t)(reopened.SubmitKnowledgeDraft(ctx, operator, "legacy-submit", "demo", input)))
		assertClearedKnowledgeReceipt(t, published, okVal[KnowledgeEntry](t)(reopened.DecideKnowledgeEntry(ctx, operator, "legacy-approve", DefaultWorkspace, input.ID, approve)))
		var v int
		if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != currentSchemaVersion {
			t.Errorf("version=%d err=%v", v, err)
		}
		if err := reopened.Close(); err != nil {
			t.Fatal(err)
		}
	}
	raw := okVal[*sql.DB](t)(sql.Open("sqlite", path))
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND idempotency_key IN ('legacy-submit','legacy-approve') AND json_extract(response,'$.content')<>''`, operator.TenantID).Scan(&n); err != nil || n != 0 {
		t.Errorf("legacy unredacted receipts=%d err=%v", n, err)
	}
}

func TestKnowledgeRevocationRollsBackOnReceiptFailure(t *testing.T) {
	s := setup(t)
	input := NewKnowledgeDraft{ID: "rollback-entry", Kind: KnowledgeKindTaskSummary, Title: "Synthetic title", Content: "Synthetic content", EvidenceRefs: []string{"synthetic-ref"}}
	draft := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "rollback-submit", "demo", input))
	approve := DecideKnowledgeEntryInput{Version: draft.Version, Approve: true, Reason: "reviewed"}
	published := okVal[KnowledgeEntry](t)(s.DecideKnowledgeEntry(ctx, operator, "rollback-approve", DefaultWorkspace, input.ID, approve))
	if _, err := s.db.Exec(`CREATE TRIGGER synthetic_receipt_failure BEFORE UPDATE OF response ON cc_command WHEN OLD.idempotency_key='rollback-submit' BEGIN SELECT RAISE(ABORT, 'synthetic receipt failure'); END`); err != nil {
		t.Fatal(err)
	}
	revoke := KnowledgeTransitionInput{Version: published.Version, Reason: "privacy"}
	if _, err := s.RevokeKnowledgeEntry(ctx, operator, "rollback-revoke", DefaultWorkspace, input.ID, revoke); err == nil {
		t.Fatal("expected receipt update failure")
	}
	entries := okVal[[]KnowledgeEntry](t)(s.KnowledgeEntries(ctx, operator, DefaultWorkspace))
	versions := okVal[[]KnowledgeEntryVersion](t)(s.KnowledgeEntryVersions(ctx, operator, DefaultWorkspace, input.ID))
	if len(entries) != 1 || !reflect.DeepEqual(entries[0], published) || len(versions) != 1 || versions[0].RevokedAt != 0 || versions[0].Content != draft.Content {
		t.Fatalf("failed revocation changed the live entry or snapshot: %+v %+v", entries, versions)
	}
	if got := okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "rollback-submit", "demo", input)); !reflect.DeepEqual(got, draft) {
		t.Fatalf("failed revocation changed the draft receipt: %+v", got)
	}
	if _, err := s.db.Exec(`DROP TRIGGER synthetic_receipt_failure`); err != nil {
		t.Fatal(err)
	}
	// A retry with the same idempotency key must execute exactly once after the
	// failed transaction; no failed command receipt may have been committed.
	revoked := okVal[KnowledgeEntry](t)(s.RevokeKnowledgeEntry(ctx, operator, "rollback-revoke", DefaultWorkspace, input.ID, revoke))
	if revoked.Status != KnowledgeStatusRevoked || revoked.Version != published.Version+1 || revoked.Content != "" {
		t.Fatal(revoked)
	}
	assertClearedKnowledgeReceipt(t, draft, okVal[KnowledgeEntry](t)(s.SubmitKnowledgeDraft(ctx, operator, "rollback-submit", "demo", input)))
}
