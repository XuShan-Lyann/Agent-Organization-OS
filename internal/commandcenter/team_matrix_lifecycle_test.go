// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import "testing"

func TestTeamMatrixPlanningAvailabilityFollowsCatalogLifecycle(t *testing.T) {
	s := setup(t)
	workspace := DefaultWorkspace
	role := matrixRole(t, s, workspace, "availability-role", 10)
	team := okVal[Team](t)(s.CreateTeam(ctx, operator, "create-availability-team", workspace, NewTeam{ID: "availability-team", Name: "Planning team"}))
	input := matrixInput("demo", mock.ActorID, role.ID, 0, true)
	cell := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "availability-cell", workspace, team.ID, input))
	assertAvailability := func(want bool) {
		t.Helper()
		view := okVal[TeamMatrix](t)(s.TeamMatrix(ctx, operator, workspace))
		if len(view.Assignments) != 1 || view.Assignments[0].AvailableForPlanning != want || !view.Assignments[0].Active || view.Assignments[0].Version != cell.Version {
			t.Fatalf("availability=%+v want=%t", view.Assignments, want)
		}
	}
	assertAvailability(true)
	// The original operation receipt must be bound to its exact payload.
	_, err := s.SetTeamAssignment(ctx, operator, "availability-cell", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, cell.Version, false))
	requireError(t, err, ErrConflict)
	paused := okVal[Workspace](t)(s.PauseWorkspace(ctx, operator, "matrix-pause-workspace", workspace, LifecycleCommand{Version: 1}))
	assertAvailability(false)
	_, err = s.SetTeamAssignment(ctx, operator, "availability-paused", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, cell.Version, true))
	requireError(t, err, ErrLifecycle)
	resumed := okVal[Workspace](t)(s.ResumeWorkspace(ctx, operator, "matrix-resume-workspace", workspace, LifecycleCommand{Version: paused.Version}))
	assertAvailability(true)
	inactive := false
	_ = okVal[AgentRole](t)(s.UpdateRole(ctx, operator, "matrix-deactivate-role", workspace, role.ID, UpdateAgentRole{Name: role.Name, Objective: role.Objective, MaxBudget: role.MaxBudget, Version: role.Version, Active: &inactive}))
	assertAvailability(false)
	_, err = s.SetTeamAssignment(ctx, operator, "availability-inactive-role", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, cell.Version, true))
	requireError(t, err, ErrConflict)
	// Retiring a planning record is allowed even after its references cease
	// to admit new planning work; the inactive record remains auditable.
	_ = okVal[Project](t)(s.PauseProject(ctx, operator, "matrix-pause-for-retirement", "demo", LifecycleCommand{Version: 1}))
	_ = okVal[Workspace](t)(s.PauseWorkspace(ctx, operator, "matrix-pause-workspace-for-retirement", workspace, LifecycleCommand{Version: resumed.Version}))
	retired := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "availability-retired", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, cell.Version, false)))
	if retired.Active || retired.Version != cell.Version+1 {
		t.Fatalf("retired assignment=%+v", retired)
	}
}

func TestTeamMatrixTerminalLifecycleKeepsAssignmentsReadOnly(t *testing.T) {
	for _, terminal := range []LifecycleState{LifecycleArchived, LifecycleCancelled} {
		t.Run(string(terminal), func(t *testing.T) {
			s := setup(t)
			const workspace = DefaultWorkspace
			role := matrixRole(t, s, workspace, "historical-role", 10)
			team := okVal[Team](t)(s.CreateTeam(ctx, operator, "historical-team", workspace, NewTeam{ID: "historical", Name: "Historical"}))
			cell := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "historical-create", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, 0, true)))

			if terminal == LifecycleArchived {
				_ = okVal[Project](t)(s.ArchiveProject(ctx, operator, "matrix-archive-project", "demo", LifecycleCommand{Version: 1}))
			} else {
				_ = okVal[Project](t)(s.CancelProject(ctx, operator, "matrix-cancel-project", "demo", LifecycleCommand{Version: 1}))
			}
			input := matrixInput("demo", mock.ActorID, role.ID, cell.Version, false)
			_, err := s.SetTeamAssignment(ctx, operator, "historical-retire-project", workspace, team.ID, input)
			requireError(t, err, ErrLifecycle)

			if terminal == LifecycleArchived {
				_ = okVal[Workspace](t)(s.ArchiveWorkspace(ctx, operator, "matrix-archive-workspace", workspace, LifecycleCommand{Version: 1}))
			} else {
				_ = okVal[Workspace](t)(s.CancelWorkspace(ctx, operator, "matrix-cancel-workspace", workspace, LifecycleCommand{Version: 1}))
			}
			_, err = s.SetTeamAssignment(ctx, operator, "historical-retire-workspace", workspace, team.ID, input)
			requireError(t, err, ErrLifecycle)

			view := okVal[TeamMatrix](t)(s.TeamMatrix(ctx, operator, workspace))
			if len(view.Assignments) != 1 || !view.Assignments[0].Active || view.Assignments[0].AvailableForPlanning || view.Assignments[0].Version != cell.Version {
				t.Fatalf("terminal lifecycle changed assignment history: %+v", view.Assignments)
			}
		})
	}
}
