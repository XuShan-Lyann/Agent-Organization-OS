// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	WebhookPrefix         = HostPrefix + "/webhooks"
	WebhookSecretPrefix   = "ccwhk_"
	MaxWebhooksPerProject = 20
	MaxWebhookNameBytes   = 100
	WebhookRateLimit      = 60
	maxWebhookTaskBudget  = 1_000_000_000
)

type WebhookAuthMode string

const (
	WebhookAuthBearer WebhookAuthMode = "bearer_token"
	WebhookAuthHMAC   WebhookAuthMode = "hmac_sha256"
)

type WebhookAction string

const (
	WebhookActionTaskCreate  WebhookAction = "task.create"
	WebhookActionMessageSend WebhookAction = "message.send"
)

var webhookActionOrder = []WebhookAction{WebhookActionTaskCreate, WebhookActionMessageSend}

func (a WebhookAction) valid() bool {
	for _, candidate := range webhookActionOrder {
		if a == candidate {
			return true
		}
	}
	return false
}

type Webhook struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"project_id"`
	WorkspaceID    string          `json:"workspace_id"`
	Name           string          `json:"name"`
	AuthMode       WebhookAuthMode `json:"auth_mode"`
	Hint           string          `json:"hint,omitempty"`
	CredentialRef  string          `json:"credential_ref,omitempty"`
	AllowedActions []WebhookAction `json:"allowed_actions"`
	MaxTaskBudget  int64           `json:"max_task_budget"`
	CreatedBy      string          `json:"created_by"`
	Enabled        bool            `json:"enabled"`
	CreatedAt      int64           `json:"created_at"`
	DisabledAt     int64           `json:"disabled_at,omitempty"`
	LastDeliveryAt int64           `json:"last_delivery_at,omitempty"`

	// The creator's host-account incarnation is internal credential provenance.
	// It is not serialized to API clients; authenticateWebhook re-checks it so
	// disabling or deleting the account also stops its webhooks.
	creatorHostProvider string
	creatorHostSubject  string
	creatorHostName     string
}

func (w Webhook) Allows(action WebhookAction) bool {
	for _, candidate := range w.AllowedActions {
		if candidate == action {
			return true
		}
	}
	return false
}

type NewWebhook struct {
	ID             string          `json:"id,omitempty"`
	Name           string          `json:"name"`
	AuthMode       WebhookAuthMode `json:"auth_mode"`
	CredentialRef  string          `json:"credential_ref,omitempty"`
	AllowedActions []WebhookAction `json:"allowed_actions"`
	MaxTaskBudget  int64           `json:"max_task_budget"`
}

// CreatedWebhook carries the one-time plaintext bearer secret when auth_mode is
// bearer_token. The secret is omitted on idempotent replay and for hmac_sha256
// webhooks (which reference an external secret via SecretResolver).
type CreatedWebhook struct {
	Webhook Webhook `json:"webhook"`
	Secret  string  `json:"secret,omitempty"`
}

type WebhookDelivery struct {
	Sequence   int64  `json:"sequence"`
	WebhookID  string `json:"webhook_id"`
	ProjectID  string `json:"project_id"`
	DeliveryID string `json:"delivery_id"`
	EventType  string `json:"event_type"`
	Outcome    string `json:"outcome"`
	Action     string `json:"action,omitempty"`
	TargetID   string `json:"target_id,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

func canonicalWebhookActions(in []WebhookAction) ([]WebhookAction, error) {
	if len(in) == 0 {
		return nil, ErrInvalid
	}
	seen := make(map[WebhookAction]bool, len(in))
	for _, action := range in {
		if !action.valid() {
			return nil, ErrInvalid
		}
		seen[action] = true
	}
	out := make([]WebhookAction, 0, len(seen))
	for _, action := range webhookActionOrder {
		if seen[action] {
			out = append(out, action)
		}
	}
	return out, nil
}

func encodeWebhookActions(actions []WebhookAction) (string, error) {
	data, err := json.Marshal(actions)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeWebhookActions(value string) ([]WebhookAction, error) {
	var actions []WebhookAction
	if err := json.Unmarshal([]byte(value), &actions); err != nil {
		return nil, err
	}
	return canonicalWebhookActions(actions)
}

func newWebhookSecret() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return WebhookSecretPrefix + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func verifyHMACSHA256(secret, body []byte, signatureHeader string) bool {
	if len(secret) == 0 || !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	providedHex := strings.TrimPrefix(signatureHeader, "sha256=")
	provided, err := hex.DecodeString(providedHex)
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(expected, provided)
}

// CreateWebhook registers an inbound webhook trigger scoped to one project.
// Operators and owners may create webhooks; every inbound delivery re-checks
// the creator's current workspace membership, write permission and host account.
func (s *Store) CreateWebhook(ctx context.Context, p Principal, key, project string, in NewWebhook) (CreatedWebhook, error) {
	if err := authorize(p, Human); err != nil {
		return CreatedWebhook{}, err
	}
	id := strings.TrimSpace(in.ID)
	credRef := strings.TrimSpace(in.CredentialRef)
	if !validID(project) || !validText(in.Name, MaxWebhookNameBytes) || (id != "" && !validID(id)) {
		return CreatedWebhook{}, ErrInvalid
	}
	actions, err := canonicalWebhookActions(in.AllowedActions)
	if err != nil {
		return CreatedWebhook{}, err
	}
	allowsTaskCreate := false
	for _, action := range actions {
		if action == WebhookActionTaskCreate {
			allowsTaskCreate = true
		}
	}
	if allowsTaskCreate {
		if in.MaxTaskBudget < 1 || in.MaxTaskBudget > maxWebhookTaskBudget {
			return CreatedWebhook{}, ErrInvalid
		}
	} else if in.MaxTaskBudget != 0 {
		return CreatedWebhook{}, ErrInvalid
	}
	switch in.AuthMode {
	case WebhookAuthBearer:
		if credRef != "" {
			return CreatedWebhook{}, ErrInvalid
		}
	case WebhookAuthHMAC:
		if !validID(credRef) {
			return CreatedWebhook{}, ErrInvalid
		}
		// Without a host secret store an HMAC webhook can never authenticate a
		// delivery. Reject it at creation instead of accepting a record that only
		// fails later with a 503.
		if s.secrets == nil {
			return CreatedWebhook{}, ErrSecretStoreUnavailable
		}
	default:
		return CreatedWebhook{}, ErrInvalid
	}
	encodedActions, err := encodeWebhookActions(actions)
	if err != nil {
		return CreatedWebhook{}, err
	}
	normalized := NewWebhook{
		ID:             id,
		Name:           strings.TrimSpace(in.Name),
		AuthMode:       in.AuthMode,
		CredentialRef:  credRef,
		AllowedActions: actions,
		MaxTaskBudget:  in.MaxTaskBudget,
	}
	if s.actorVerifier != nil && (!validText(p.HostProvider, 500) || !validText(p.HostSubject, 500) || !validText(p.HostName, 100)) {
		// A webhook must retain the host account that created it; otherwise it
		// could outlive the account and keep creating tasks or messages.
		return CreatedWebhook{}, ErrDenied
	}
	var secret string
	record, replayed, err := mutateReplay(ctx, s, p, key, "webhook.create", map[string]any{"project": project, "webhook": normalized},
		func(tx *sql.Tx) error {
			if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
				return err
			}
			return requireProjectActive(ctx, tx, p, project)
		},
		func(tx *sql.Tx) (Webhook, error) {
			workspace, err := projectWorkspace(ctx, tx, p, project)
			if err != nil {
				return Webhook{}, err
			}
			active, err := countValue(ctx, tx, `SELECT COUNT(*) FROM cc_webhook WHERE tenant_id=? AND project_id=? AND enabled=1`, p.TenantID, project)
			if err != nil {
				return Webhook{}, err
			}
			if active >= MaxWebhooksPerProject {
				return Webhook{}, ErrWebhookLimit
			}
			webhookID := normalized.ID
			if webhookID == "" {
				rawID, err := newID()
				if err != nil {
					return Webhook{}, err
				}
				webhookID = "wh_" + rawID[:16]
			}
			var secretHash, hint string
			if normalized.AuthMode == WebhookAuthBearer {
				secret, err = newWebhookSecret()
				if err != nil {
					return Webhook{}, err
				}
				secretHash = sha256Hex([]byte(secret))
				hint = secret[len(secret)-4:]
			}
			now := s.now().Unix()
			webhook := Webhook{
				ID:             webhookID,
				ProjectID:      project,
				WorkspaceID:    workspace,
				Name:           normalized.Name,
				AuthMode:       normalized.AuthMode,
				Hint:           hint,
				CredentialRef:  normalized.CredentialRef,
				AllowedActions: actions,
				MaxTaskBudget:  normalized.MaxTaskBudget,
				CreatedBy:      p.ActorID,
				Enabled:        true,
				CreatedAt:      now,

				creatorHostProvider: p.HostProvider,
				creatorHostSubject:  p.HostSubject,
				creatorHostName:     p.HostName,
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_webhook(tenant_id,project_id,id,workspace_id,name,auth_mode,secret_hash,hint,credential_ref,allowed_actions,max_task_budget,created_by,creator_host_provider,creator_host_subject,creator_host_name,enabled,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?)`,
				p.TenantID, project, webhook.ID, workspace, webhook.Name, webhook.AuthMode, secretHash, hint, webhook.CredentialRef, encodedActions, webhook.MaxTaskBudget, webhook.CreatedBy, webhook.creatorHostProvider, webhook.creatorHostSubject, webhook.creatorHostName, webhook.CreatedAt); err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return Webhook{}, ErrConflict
				}
				return Webhook{}, err
			}
			detail, _ := json.Marshal(map[string]any{"auth_mode": webhook.AuthMode, "allowed_actions": webhook.AllowedActions, "max_task_budget": webhook.MaxTaskBudget})
			if err := s.governanceEvent(ctx, tx, p, workspace, webhook.ID, "webhook.created", string(detail)); err != nil {
				return Webhook{}, err
			}
			return webhook, nil
		})
	if err != nil {
		return CreatedWebhook{}, err
	}
	if replayed {
		secret = ""
	}
	return CreatedWebhook{Webhook: record, Secret: secret}, nil
}

func (s *Store) Webhooks(ctx context.Context, p Principal, project string) ([]Webhook, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(project) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return nil, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return nil, err
	}
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,project_id,workspace_id,name,auth_mode,hint,credential_ref,allowed_actions,max_task_budget,created_by,creator_host_provider,creator_host_subject,creator_host_name,enabled,created_at,disabled_at,last_delivery_at FROM cc_webhook WHERE tenant_id=? AND project_id=? ORDER BY created_at DESC,id`, p.TenantID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Webhook, 0)
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		// Same as adapters: the opaque reference is only shown to roles that can
		// create or update the webhook.
		if !roleAllows(role, writePermission) {
			w.CredentialRef = ""
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// DisableWebhook disables an inbound webhook idempotently. Once disabled, all
// subsequent external deliveries fail closed with authentication_required.
func (s *Store) DisableWebhook(ctx context.Context, p Principal, key, project, id string) (Webhook, error) {
	if err := authorize(p, Human); err != nil {
		return Webhook{}, err
	}
	if !validID(project) || !validID(id) {
		return Webhook{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "webhook.disable", map[string]string{"project": project, "id": id},
		func(tx *sql.Tx) error {
			return requireProject(ctx, tx, p, project, writePermission)
		},
		func(tx *sql.Tx) (Webhook, error) {
			w, err := readWebhook(ctx, tx, p.TenantID, project, id)
			if err != nil {
				return Webhook{}, err
			}
			if !w.Enabled {
				return w, nil
			}
			now := s.now().Unix()
			if _, err := tx.ExecContext(ctx, `UPDATE cc_webhook SET enabled=0,disabled_at=? WHERE tenant_id=? AND project_id=? AND id=?`, now, p.TenantID, project, id); err != nil {
				return Webhook{}, err
			}
			w.Enabled = false
			w.DisabledAt = now
			if err := s.governanceEvent(ctx, tx, p, w.WorkspaceID, w.ID, "webhook.disabled", ""); err != nil {
				return Webhook{}, err
			}
			return w, nil
		})
}

func (s *Store) WebhookDeliveries(ctx context.Context, p Principal, project string, after int64, limit int) ([]WebhookDelivery, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(project) || after < 0 || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,webhook_id,project_id,delivery_id,event_type,outcome,action,target_id,error_code,created_at FROM cc_webhook_delivery WHERE tenant_id=? AND project_id=? AND sequence>? ORDER BY sequence LIMIT ?`, p.TenantID, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WebhookDelivery, 0)
	for rows.Next() {
		var d WebhookDelivery
		if err := rows.Scan(&d.Sequence, &d.WebhookID, &d.ProjectID, &d.DeliveryID, &d.EventType, &d.Outcome, &d.Action, &d.TargetID, &d.ErrorCode, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanWebhook(row rowScanner) (Webhook, error) {
	var (
		w       Webhook
		actions string
		enabled int
	)
	err := row.Scan(&w.ID, &w.ProjectID, &w.WorkspaceID, &w.Name, &w.AuthMode, &w.Hint, &w.CredentialRef, &actions, &w.MaxTaskBudget, &w.CreatedBy, &w.creatorHostProvider, &w.creatorHostSubject, &w.creatorHostName, &enabled, &w.CreatedAt, &w.DisabledAt, &w.LastDeliveryAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Webhook{}, ErrNotFound
	}
	if err != nil {
		return Webhook{}, err
	}
	w.Enabled = enabled == 1
	w.AllowedActions, err = decodeWebhookActions(actions)
	return w, err
}

func readWebhook(ctx context.Context, tx *sql.Tx, tenant, project, id string) (Webhook, error) {
	return scanWebhook(tx.QueryRowContext(ctx, `SELECT id,project_id,workspace_id,name,auth_mode,hint,credential_ref,allowed_actions,max_task_budget,created_by,creator_host_provider,creator_host_subject,creator_host_name,enabled,created_at,disabled_at,last_delivery_at FROM cc_webhook WHERE tenant_id=? AND project_id=? AND id=?`, tenant, project, id))
}

var errWebhookSecretUnavailable = errors.New("webhook secret resolver unavailable")

// authenticateWebhook verifies external webhook credentials against an enabled
// webhook record and re-checks that the creating member still holds write
// permission on the target project and that the creator's host account is still
// active. Failures collapse to ErrDenied (unless the host lacks a SecretResolver
// for an hmac_sha256 webhook that already supplied a signature header) so
// callers cannot enumerate webhook IDs.
//
// The record is read and the HMAC verified outside any transaction: a slow
// secret resolver must not hold the single pooled connection. The write
// transaction then re-checks project membership and treats a concurrently
// disabled webhook as denied.
func (s *Store) authenticateWebhook(ctx context.Context, webhookID, bearerSecret, signature string, signedPayload []byte) (Principal, Webhook, error) {
	if !validID(webhookID) {
		return Principal{}, Webhook{}, ErrDenied
	}
	if bearerSecret == "" && signature == "" {
		return Principal{}, Webhook{}, ErrDenied
	}
	var (
		tenant     string
		w          Webhook
		secretHash string
		actions    string
		enabled    int
	)
	err := s.db.QueryRowContext(ctx, `SELECT tenant_id,id,project_id,workspace_id,name,auth_mode,secret_hash,hint,credential_ref,allowed_actions,max_task_budget,created_by,creator_host_provider,creator_host_subject,creator_host_name,enabled,created_at,disabled_at,last_delivery_at FROM cc_webhook WHERE id=?`, webhookID).
		Scan(&tenant, &w.ID, &w.ProjectID, &w.WorkspaceID, &w.Name, &w.AuthMode, &secretHash, &w.Hint, &w.CredentialRef, &actions, &w.MaxTaskBudget, &w.CreatedBy, &w.creatorHostProvider, &w.creatorHostSubject, &w.creatorHostName, &enabled, &w.CreatedAt, &w.DisabledAt, &w.LastDeliveryAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, Webhook{}, ErrDenied
	}
	if err != nil {
		return Principal{}, Webhook{}, err
	}
	w.Enabled = enabled == 1
	if !w.Enabled {
		return Principal{}, Webhook{}, ErrDenied
	}
	if w.AllowedActions, err = decodeWebhookActions(actions); err != nil {
		return Principal{}, Webhook{}, err
	}
	switch w.AuthMode {
	case WebhookAuthBearer:
		if !strings.HasPrefix(bearerSecret, WebhookSecretPrefix) || len(bearerSecret) < 40 || len(bearerSecret) > 200 {
			return Principal{}, Webhook{}, ErrDenied
		}
		computed := sha256Hex([]byte(bearerSecret))
		if subtle.ConstantTimeCompare([]byte(computed), []byte(secretHash)) != 1 {
			return Principal{}, Webhook{}, ErrDenied
		}
	case WebhookAuthHMAC:
		if signature == "" {
			return Principal{}, Webhook{}, ErrDenied
		}
		if s.secrets == nil {
			return Principal{}, Webhook{}, errWebhookSecretUnavailable
		}
		sec, err := s.secrets.Resolve(ctx, SecretScope{TenantID: tenant, WorkspaceID: w.WorkspaceID, ActorID: w.CreatedBy}, w.CredentialRef)
		if err != nil || len(sec.WebhookSecret) == 0 {
			return Principal{}, Webhook{}, errWebhookSecretUnavailable
		}
		if !verifyHMACSHA256(sec.WebhookSecret, signedPayload, signature) {
			return Principal{}, Webhook{}, ErrDenied
		}
	default:
		return Principal{}, Webhook{}, ErrDenied
	}
	if s.actorVerifier != nil {
		if !validText(w.creatorHostProvider, 500) || !validText(w.creatorHostSubject, 500) || !validText(w.creatorHostName, 100) {
			return Principal{}, Webhook{}, ErrDenied
		}
		// Re-read the host account that created the webhook. A workspace
		// membership row is not enough: the account may have been disabled,
		// deleted or replaced while the webhook record still exists. The callback
		// runs before the transaction so a slow host lookup cannot hold the pooled
		// connection.
		if err := s.actorVerifier(ctx, w.creatorHostProvider, w.creatorHostSubject, w.creatorHostName); err != nil {
			return Principal{}, Webhook{}, ErrDenied
		}
	}
	p := Principal{TenantID: tenant, ActorID: w.CreatedBy, Kind: Human, HostProvider: w.creatorHostProvider, HostSubject: w.creatorHostSubject, HostName: w.creatorHostName}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Principal{}, Webhook{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, w.ProjectID, writePermission); err != nil {
		if errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound) {
			return Principal{}, Webhook{}, ErrDenied
		}
		return Principal{}, Webhook{}, err
	}
	now := s.now().Unix()
	// The conditional update closes the read/verify window: a webhook disabled
	// while its secret was being verified affects no rows and is treated as
	// denied instead of accepting one more delivery.
	result, err := tx.ExecContext(ctx, `UPDATE cc_webhook SET last_delivery_at=? WHERE tenant_id=? AND project_id=? AND id=? AND enabled=1`, now, tenant, w.ProjectID, w.ID)
	if err != nil {
		return Principal{}, Webhook{}, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return Principal{}, Webhook{}, err
	}
	if changed != 1 {
		return Principal{}, Webhook{}, ErrDenied
	}
	w.LastDeliveryAt = now
	if err := tx.Commit(); err != nil {
		return Principal{}, Webhook{}, err
	}
	return p, w, nil
}

// beginWebhookDelivery checks delivery idempotency and inserts/re-arms a
// delivery audit row. Replaying an "ok" delivery with the same body hash returns
// the stored JSON response without re-running business mutations; reusing a
// delivery ID with a different body hash conflicts.
func (s *Store) beginWebhookDelivery(ctx context.Context, tenant string, w Webhook, deliveryID, eventType, bodyHash string) (sequence int64, replayed []byte, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	var (
		existingSeq   int64
		existingHash  string
		existingEvent string
		outcome       string
		response      string
	)
	err = tx.QueryRowContext(ctx, `SELECT sequence,body_hash,event_type,outcome,response FROM cc_webhook_delivery WHERE tenant_id=? AND project_id=? AND webhook_id=? AND delivery_id=?`,
		tenant, w.ProjectID, w.ID, deliveryID).Scan(&existingSeq, &existingHash, &existingEvent, &outcome, &response)
	if err == nil {
		if existingHash != bodyHash || existingEvent != eventType {
			return 0, nil, ErrConflict
		}
		if outcome == "ok" && response != "" {
			return existingSeq, []byte(response), nil
		}
		if outcome == "started" {
			return 0, nil, ErrConflict
		}
		// Previous attempt failed (e.g. transient quota/validation); allow exact-body retry.
		if err := s.enforceWebhookPolicyTx(ctx, tx, tenant, w); err != nil {
			return 0, nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_webhook_delivery SET outcome='started',error_code='',action='',target_id='',response='',event_type=? WHERE sequence=? AND tenant_id=?`, eventType, existingSeq, tenant); err != nil {
			return 0, nil, err
		}
		if err := tx.Commit(); err != nil {
			return 0, nil, err
		}
		return existingSeq, nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, err
	}
	// A delivery id is client-controlled. Bind the exact payload to the first
	// successful delivery as well, so an identical body cannot be replayed under
	// a fresh delivery id (notably for GitHub, whose signature covers only the
	// body). A different event type for the same body is ambiguous: reject it.
	var (
		bodySeq   int64
		bodyEvent string
		bodyState string
		bodyReply string
	)
	err = tx.QueryRowContext(ctx, `SELECT sequence,event_type,outcome,response FROM cc_webhook_delivery WHERE tenant_id=? AND project_id=? AND webhook_id=? AND body_hash=? ORDER BY sequence DESC LIMIT 1`,
		tenant, w.ProjectID, w.ID, bodyHash).Scan(&bodySeq, &bodyEvent, &bodyState, &bodyReply)
	if err == nil {
		if bodyEvent != eventType {
			return 0, nil, ErrConflict
		}
		if bodyState == "ok" && bodyReply != "" {
			return bodySeq, []byte(bodyReply), nil
		}
		if bodyState == "started" {
			return 0, nil, ErrConflict
		}
		// A previous attempt failed before committing side effects. A fresh
		// delivery id may retry it; the new row keeps the two attempts auditable.
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, err
	}
	if err := s.enforceWebhookPolicyTx(ctx, tx, tenant, w); err != nil {
		return 0, nil, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO cc_webhook_delivery(tenant_id,project_id,webhook_id,delivery_id,event_type,body_hash,outcome,created_at) VALUES(?,?,?,?,?,?,'started',?)`,
		tenant, w.ProjectID, w.ID, deliveryID, eventType, bodyHash, s.now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, nil, ErrConflict
		}
		return 0, nil, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return seq, nil, nil
}

func (s *Store) enforceWebhookPolicyTx(ctx context.Context, tx *sql.Tx, tenant string, w Webhook) error {
	ws := strings.TrimSpace(w.WorkspaceID)
	if ws == "" {
		if err := tx.QueryRowContext(ctx, `SELECT workspace_id FROM cc_project WHERE tenant_id=? AND id=?`, tenant, w.ProjectID).Scan(&ws); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), tenant, ws, PolicyActionWebhookDeliver, PolicyEvalContext{})
}

func (s *Store) finishWebhookDelivery(ctx context.Context, tenant string, sequence int64, action, targetID, errCode, responseJSON string) error {
	if sequence <= 0 {
		return nil
	}
	outcome := "ok"
	if errCode != "" {
		outcome = "error"
		responseJSON = ""
	}
	// The business mutation has already committed when this runs. A client
	// disconnect must not leave the delivery row "started" forever; finalize it
	// on a detached, bounded context and only transition from "started".
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	result, err := s.db.ExecContext(auditCtx, `UPDATE cc_webhook_delivery SET outcome=?,action=?,target_id=?,error_code=?,response=? WHERE tenant_id=? AND sequence=? AND outcome='started'`,
		outcome, action, targetID, errCode, responseJSON, tenant, sequence)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 1 {
		return nil
	}
	// Another writer already finalized this delivery. Treat that as success
	// rather than turning a committed side effect into a 500 on the caller.
	var current string
	err = s.db.QueryRowContext(auditCtx, `SELECT outcome FROM cc_webhook_delivery WHERE tenant_id=? AND sequence=?`, tenant, sequence).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("webhook delivery row not found")
	}
	if err != nil {
		return err
	}
	if current == "started" {
		return errors.New("webhook delivery not finalized")
	}
	return nil
}
