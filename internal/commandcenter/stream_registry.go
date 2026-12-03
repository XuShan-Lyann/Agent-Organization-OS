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

import "sync"

const (
	maxEventStreamsPerActor   = 8
	maxEventStreamsPerProject = 32
	maxEventStreamsPerTenant  = 64
	maxEventStreamsTotal      = 128
)

// The registry carries no event contents, credentials or authority. It only
// bounds human observers and broadcasts an advisory, coalesced wakeup. All
// replay and permission decisions remain in the durable Store.Events path.
type eventStreamRegistry struct {
	mu       sync.Mutex
	actors   map[string]int
	tenants  map[string]int
	projects map[string]*eventStreamGroup
	total    int
}

type eventStreamGroup struct {
	count int
	wake  chan struct{}
}

type eventStreamLease struct {
	registry *eventStreamRegistry
	actor    string
	tenant   string
	project  string
	group    *eventStreamGroup
	once     sync.Once
}

func streamProjectKey(tenant, project string) string { return tenant + "\x00" + project }

func (r *eventStreamRegistry) acquire(p Principal, project string) (*eventStreamLease, error) {
	actor := string(p.Kind) + "\x00" + p.TenantID + "\x00" + p.ActorID
	key := streamProjectKey(p.TenantID, project)
	r.mu.Lock()
	defer r.mu.Unlock()
	group := r.projects[key]
	if r.total >= maxEventStreamsTotal || r.actors[actor] >= maxEventStreamsPerActor || r.tenants[p.TenantID] >= maxEventStreamsPerTenant || (group != nil && group.count >= maxEventStreamsPerProject) {
		return nil, ErrStreamLimit
	}
	if r.projects == nil {
		r.projects = make(map[string]*eventStreamGroup)
		r.actors = make(map[string]int)
		r.tenants = make(map[string]int)
	}
	if group == nil {
		group = &eventStreamGroup{wake: make(chan struct{})}
		r.projects[key] = group
	}
	r.total++
	r.actors[actor]++
	r.tenants[p.TenantID]++
	group.count++
	return &eventStreamLease{registry: r, actor: actor, tenant: p.TenantID, project: key, group: group}, nil
}

// Capture the current wake before reading the database. A later insert closes
// this generation, including one that happens during the read. Multiple
// inserts need at most one outstanding notification per observer.
func (l *eventStreamLease) wake() <-chan struct{} {
	l.registry.mu.Lock()
	defer l.registry.mu.Unlock()
	return l.group.wake
}

func (r *eventStreamRegistry) notify(tenant, project string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if group := r.projects[streamProjectKey(tenant, project)]; group != nil {
		close(group.wake)
		group.wake = make(chan struct{})
	}
}

func decrementStreamCount(counts map[string]int, key string) {
	if counts[key] <= 1 {
		delete(counts, key)
	} else {
		counts[key]--
	}
}

func (l *eventStreamLease) release() {
	l.once.Do(func() {
		r := l.registry
		r.mu.Lock()
		defer r.mu.Unlock()
		r.total--
		decrementStreamCount(r.actors, l.actor)
		decrementStreamCount(r.tenants, l.tenant)
		l.group.count--
		if l.group.count == 0 {
			delete(r.projects, l.project)
		}
	})
}
