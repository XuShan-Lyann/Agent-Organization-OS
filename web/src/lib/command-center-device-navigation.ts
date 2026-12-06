// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {DeviceDeliveries} from "./command-center";

export type DeliveryTaskPointer = Readonly<{projectID: string; taskID: string}>;

// A delivery is a routing hint from a particular committed read, never an
// authorization or action. Use its structured IDs, not its presentation path.
export function deliveryTaskPointerForView(committedKey: string | undefined, queryKey: string | undefined, workspaceID: string, deviceID: string, data: DeviceDeliveries | undefined, pointerID: string): DeliveryTaskPointer | undefined {
  if (!committedKey || committedKey !== queryKey || !workspaceID || !deviceID || !pointerID || !data ||
      data.workspace_id !== workspaceID || data.device_id !== deviceID || data.side_effects !== false) {return undefined;}
  const pointer = data.items.find((item) => item.id === pointerID);
  return pointer?.project_id && pointer.task_id ? {projectID: pointer.project_id, taskID: pointer.task_id} : undefined;
}
