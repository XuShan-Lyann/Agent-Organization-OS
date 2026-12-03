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
	"database/sql"
	"errors"
	"net/url"
	"sort"
	"strconv"
)

// Cross-device delivery is deliberately content-free. A registered device
// receives a pointer into the same attention projection every other surface
// reads: project, kind, task and the version that made it actionable. Message
// text, artifacts and review notes never travel through delivery, so a lost
// phone or a push provider cannot become a second leak path.

type DevicePlatform string

const (
	PlatformWeb     DevicePlatform = "web"
	PlatformDesktop DevicePlatform = "desktop"
	PlatformMobile  DevicePlatform = "mobile"
)

func validPlatform(platform DevicePlatform) bool {
	return platform == PlatformWeb || platform == PlatformDesktop || platform == PlatformMobile
}

const (
	// MaxDevicesPerActor bounds how many endpoints one human can fan out to, so
	// a compromised session cannot silently register an unbounded push fan-out.
	MaxDevicesPerActor = 20
	// DefaultDeliveryItems bounds one poll; MaxDeliveryItems is the ceiling a
	// client may request.
	DefaultDeliveryItems = 50
	MaxDeliveryItems     = 200
	// MaxDeliveryProjects bounds the project fan-in of a single poll.
	MaxDeliveryProjects = 50
	// DeliveryAckRetention is how long an acknowledgement suppresses a repeat
	// delivery. Longer-lived state would hide a genuinely new version.
	DeliveryAckRetention = 30 * 24 * 60 * 60
)

type Device struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	ActorID     string         `json:"actor_id"`
	Label       string         `json:"label"`
	Platform    DevicePlatform `json:"platform"`
	CreatedAt   int64          `json:"created_at"`
	LastSeenAt  int64          `json:"last_seen_at"`
	RevokedAt   int64          `json:"revoked_at,omitempty"`
}

type RegisterDevice struct {
	ID       string         `json:"id"`
	Label    string         `json:"label"`
	Platform DevicePlatform `json:"platform"`
}

type DeviceList struct {
	WorkspaceID string   `json:"workspace_id"`
	Items       []Device `json:"items"`
}

// Delivery points at an attention item; it never embeds its content.
type Delivery struct {
	ID        string        `json:"id"`
	ProjectID string        `json:"project_id"`
	Kind      AttentionKind `json:"kind"`
	Reason    string        `json:"reason"`
	TaskID    string        `json:"task_id"`
	Title     string        `json:"title"`
	State     State         `json:"state"`
	Version   int64         `json:"version"`
	Actions   []string      `json:"actions"`
	Path      string        `json:"path"`
	UpdatedAt int64         `json:"updated_at"`
}

type DeviceDeliveries struct {
	WorkspaceID string          `json:"workspace_id"`
	DeviceID    string          `json:"device_id"`
	GeneratedAt int64           `json:"generated_at"`
	Counts      AttentionCounts `json:"counts"`
	Items       []Delivery      `json:"items"`
	Truncated   bool            `json:"truncated"`
	SideEffects bool            `json:"side_effects"`
}

type AcknowledgeDeliveries struct {
	IDs []string `json:"ids"`
}

type DeliveryAck struct {
	DeviceID     string `json:"device_id"`
	Acknowledged int64  `json:"acknowledged"`
}

func (s *Store) RegisterDevice(ctx context.Context, p Principal, key, workspace string, in RegisterDevice) (Device, error) {
	if err := authorize(p, Human); err != nil {
		return Device{}, err
	}
	if !validID(workspace) || !validID(in.ID) || !validText(in.Label, 80) || !validPlatform(in.Platform) {
		return Device{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "device.register", struct {
		Workspace string
		Input     RegisterDevice
	}{workspace, in}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, readPermission)
	}, func(tx *sql.Tx) (Device, error) {
		now := s.now().Unix()
		var existing Device
		err := tx.QueryRowContext(ctx, `SELECT id,workspace_id,actor_id,label,platform,created_at,last_seen_at,revoked_at
			FROM cc_device WHERE tenant_id=? AND id=?`, p.TenantID, in.ID).Scan(
			&existing.ID, &existing.WorkspaceID, &existing.ActorID, &existing.Label, &existing.Platform,
			&existing.CreatedAt, &existing.LastSeenAt, &existing.RevokedAt)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_device WHERE tenant_id=? AND workspace_id=? AND actor_id=? AND revoked_at=0`,
				p.TenantID, workspace, p.ActorID).Scan(&count); err != nil {
				return Device{}, err
			}
			if count >= MaxDevicesPerActor {
				return Device{}, ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_device(tenant_id,id,workspace_id,actor_id,label,platform,created_at,last_seen_at,revoked_at)
				VALUES(?,?,?,?,?,?,?,?,0)`, p.TenantID, in.ID, workspace, p.ActorID, in.Label, in.Platform, now, now); err != nil {
				return Device{}, err
			}
			return Device{ID: in.ID, WorkspaceID: workspace, ActorID: p.ActorID, Label: in.Label, Platform: in.Platform, CreatedAt: now, LastSeenAt: now}, nil
		case err != nil:
			return Device{}, err
		}
		// A device id identifies one endpoint for one human. Re-registering it
		// refreshes the label and heartbeat; it may never be re-pointed at another
		// actor or workspace.
		if existing.ActorID != p.ActorID || existing.WorkspaceID != workspace {
			return Device{}, ErrDenied
		}
		if existing.RevokedAt != 0 {
			return Device{}, ErrInvalid
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_device SET label=?,platform=?,last_seen_at=? WHERE tenant_id=? AND id=?`,
			in.Label, in.Platform, now, p.TenantID, in.ID); err != nil {
			return Device{}, err
		}
		existing.Label, existing.Platform, existing.LastSeenAt = in.Label, in.Platform, now
		return existing, nil
	})
}

func (s *Store) Devices(ctx context.Context, p Principal, workspace string) (DeviceList, error) {
	if err := authorize(p, Human); err != nil {
		return DeviceList{}, err
	}
	if !validID(workspace) {
		return DeviceList{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DeviceList{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return DeviceList{}, err
	}
	// Revoked rows are retained for idempotency and audit, but they must not
	// consume the active-device list or hide a live endpoint behind the cap.
	rows, err := tx.QueryContext(ctx, `SELECT id,workspace_id,actor_id,label,platform,created_at,last_seen_at,revoked_at
		FROM cc_device WHERE tenant_id=? AND workspace_id=? AND actor_id=? AND revoked_at=0 ORDER BY created_at,id LIMIT ?`,
		p.TenantID, workspace, p.ActorID, MaxDevicesPerActor)
	if err != nil {
		return DeviceList{}, err
	}
	defer rows.Close()
	out := DeviceList{WorkspaceID: workspace, Items: make([]Device, 0, 4)}
	for rows.Next() {
		var device Device
		if err := rows.Scan(&device.ID, &device.WorkspaceID, &device.ActorID, &device.Label, &device.Platform,
			&device.CreatedAt, &device.LastSeenAt, &device.RevokedAt); err != nil {
			return DeviceList{}, err
		}
		out.Items = append(out.Items, device)
	}
	return out, rows.Err()
}

// RevokeDevice stops delivery to one endpoint without touching any other
// device, token or session. Acknowledgements already stored are left in place
// so a re-registered id cannot replay old items.
func (s *Store) RevokeDevice(ctx context.Context, p Principal, key, workspace, id string) (Device, error) {
	if err := authorize(p, Human); err != nil {
		return Device{}, err
	}
	if !validID(workspace) || !validID(id) {
		return Device{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "device.revoke", struct{ Workspace, ID string }{workspace, id}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, readPermission)
	}, func(tx *sql.Tx) (Device, error) {
		var device Device
		err := tx.QueryRowContext(ctx, `SELECT id,workspace_id,actor_id,label,platform,created_at,last_seen_at,revoked_at
			FROM cc_device WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id).Scan(
			&device.ID, &device.WorkspaceID, &device.ActorID, &device.Label, &device.Platform,
			&device.CreatedAt, &device.LastSeenAt, &device.RevokedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return Device{}, ErrNotFound
		}
		if err != nil {
			return Device{}, err
		}
		if device.ActorID != p.ActorID {
			return Device{}, ErrDenied
		}
		if device.RevokedAt == 0 {
			now := s.now().Unix()
			if _, err := tx.ExecContext(ctx, `UPDATE cc_device SET revoked_at=? WHERE tenant_id=? AND id=?`, now, p.TenantID, id); err != nil {
				return Device{}, err
			}
			device.RevokedAt = now
		}
		return device, nil
	})
}

// Deliveries returns this device's unacknowledged pointers across every project
// in the workspace, ordered newest first. Counts describe the whole pending set
// even when Items is truncated, so a phone can badge the real number.
func (s *Store) Deliveries(ctx context.Context, p Principal, workspace, deviceID string, limit int) (DeviceDeliveries, error) {
	if err := authorize(p, Human); err != nil {
		return DeviceDeliveries{}, err
	}
	if !validID(workspace) || !validID(deviceID) || limit < 0 || limit > MaxDeliveryItems {
		return DeviceDeliveries{}, ErrInvalid
	}
	if limit == 0 {
		limit = DefaultDeliveryItems
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DeviceDeliveries{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return DeviceDeliveries{}, err
	}
	device, err := readDevice(ctx, tx, p, workspace, deviceID)
	if err != nil {
		return DeviceDeliveries{}, err
	}
	muted, err := mutedProjects(ctx, tx, p)
	if err != nil {
		return DeviceDeliveries{}, err
	}
	acked, err := deliveryAcks(ctx, tx, p, deviceID)
	if err != nil {
		return DeviceDeliveries{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id FROM cc_project p
		JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id
		WHERE p.tenant_id=? AND w.workspace_id=? ORDER BY p.id LIMIT ?`, p.TenantID, workspace, MaxDeliveryProjects)
	if err != nil {
		return DeviceDeliveries{}, err
	}
	projects := make([]string, 0, 8)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return DeviceDeliveries{}, err
		}
		projects = append(projects, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return DeviceDeliveries{}, err
	}
	rows.Close()
	if err := tx.Commit(); err != nil {
		return DeviceDeliveries{}, err
	}

	out := DeviceDeliveries{WorkspaceID: workspace, DeviceID: device.ID, GeneratedAt: s.now().Unix(), Items: make([]Delivery, 0, limit), SideEffects: false}
	pending := make([]Delivery, 0, limit+1)
	for _, project := range projects {
		if muted[project] {
			continue
		}
		feed, err := s.Attention(ctx, p, project, AttentionRequest{Limit: MaxAttentionItems})
		if err != nil {
			return DeviceDeliveries{}, err
		}
		for _, item := range feed.Items {
			key := deliveryKey(project, item)
			if _, done := acked[key]; done {
				continue
			}
			pending = append(pending, Delivery{
				ID: key, ProjectID: project, Kind: item.Kind, Reason: item.Reason, TaskID: item.TaskID,
				Title: item.Title, State: item.State, Version: item.Version, Actions: item.Actions,
				Path:      deliveryPath(project, item.TaskID),
				UpdatedAt: item.UpdatedAt,
			})
		}
	}
	sortDeliveries(pending)
	for _, item := range pending {
		switch item.Kind {
		case AttentionApproval:
			out.Counts.Approval++
		case AttentionTakeover:
			out.Counts.Takeover++
		case AttentionAlert:
			out.Counts.Alert++
		}
		out.Counts.Total++
		if len(out.Items) < limit {
			out.Items = append(out.Items, item)
		}
	}
	out.Truncated = len(pending) > len(out.Items)
	return out, nil
}

// AcknowledgeDeliveries records that this device has shown the listed pointers.
// It is idempotent per (device, key) and only ever suppresses future polls: it
// cannot approve, claim or otherwise advance a task.
func (s *Store) AcknowledgeDeliveries(ctx context.Context, p Principal, key, workspace, deviceID string, in AcknowledgeDeliveries) (DeliveryAck, error) {
	if err := authorize(p, Human); err != nil {
		return DeliveryAck{}, err
	}
	if !validID(workspace) || !validID(deviceID) || len(in.IDs) == 0 || len(in.IDs) > MaxDeliveryItems {
		return DeliveryAck{}, ErrInvalid
	}
	for _, id := range in.IDs {
		if !validText(id, 200) {
			return DeliveryAck{}, ErrInvalid
		}
	}
	return mutate(ctx, s, p, key, "device.ack", struct {
		Workspace string
		Device    string
		IDs       []string
	}{workspace, deviceID, in.IDs}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, readPermission)
	}, func(tx *sql.Tx) (DeliveryAck, error) {
		device, err := readDevice(ctx, tx, p, workspace, deviceID)
		if err != nil {
			return DeliveryAck{}, err
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `DELETE FROM cc_delivery_ack WHERE tenant_id=? AND device_id=? AND delivered_at<?`,
			p.TenantID, device.ID, now-DeliveryAckRetention); err != nil {
			return DeliveryAck{}, err
		}
		var added int64
		seen := make(map[string]struct{}, len(in.IDs))
		for _, id := range in.IDs {
			if _, duplicate := seen[id]; duplicate {
				continue
			}
			seen[id] = struct{}{}
			result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cc_delivery_ack(tenant_id,device_id,delivery_key,delivered_at) VALUES(?,?,?,?)`,
				p.TenantID, device.ID, id, now)
			if err != nil {
				return DeliveryAck{}, err
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return DeliveryAck{}, err
			}
			added += changed
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_device SET last_seen_at=? WHERE tenant_id=? AND id=?`, now, p.TenantID, device.ID); err != nil {
			return DeliveryAck{}, err
		}
		return DeliveryAck{DeviceID: device.ID, Acknowledged: added}, nil
	})
}

func readDevice(ctx context.Context, tx *sql.Tx, p Principal, workspace, id string) (Device, error) {
	var device Device
	err := tx.QueryRowContext(ctx, `SELECT id,workspace_id,actor_id,label,platform,created_at,last_seen_at,revoked_at
		FROM cc_device WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id).Scan(
		&device.ID, &device.WorkspaceID, &device.ActorID, &device.Label, &device.Platform,
		&device.CreatedAt, &device.LastSeenAt, &device.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, err
	}
	if device.ActorID != p.ActorID {
		return Device{}, ErrDenied
	}
	if device.RevokedAt != 0 {
		return Device{}, ErrDenied
	}
	return device, nil
}

func mutedProjects(ctx context.Context, tx *sql.Tx, p Principal) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT project_id FROM cc_notification_preference WHERE tenant_id=? AND actor_id=? AND mode='muted'`, p.TenantID, p.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	muted := make(map[string]bool, 4)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		muted[id] = true
	}
	return muted, rows.Err()
}

func deliveryAcks(ctx context.Context, tx *sql.Tx, p Principal, device string) (map[string]struct{}, error) {
	rows, err := tx.QueryContext(ctx, `SELECT delivery_key FROM cc_delivery_ack WHERE tenant_id=? AND device_id=?`, p.TenantID, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	acked := make(map[string]struct{}, 8)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		acked[key] = struct{}{}
	}
	return acked, rows.Err()
}

// deliveryKey is stable for one actionable version of one task. A new review
// round or a new failed execution produces a new key, so it pings again.
func deliveryKey(project string, item AttentionItem) string {
	return string(item.Kind) + ":" + project + ":" + item.TaskID + ":" + strconv.FormatInt(item.Version, 10)
}

// deliveryPath is the only link a client needs; it points back at the same
// workspace screen that already enforces authorization.
func deliveryPath(project, task string) string {
	return "/command-center?project=" + url.QueryEscape(project) + "&task=" + url.QueryEscape(task)
}

func sortDeliveries(items []Delivery) {
	// Newest first, then a deterministic tiebreak so two pollers agree.
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].UpdatedAt != items[j].UpdatedAt {
			return items[i].UpdatedAt > items[j].UpdatedAt
		}
		return items[i].ID < items[j].ID
	})
}
