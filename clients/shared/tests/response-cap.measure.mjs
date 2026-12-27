// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import { MAX_RESPONSE_BYTES, SurfaceClient } from "../src/surface-client.ts";

const chunkSize = 64 * 1024;
const offeredBytes = MAX_RESPONSE_BYTES * 2;
let offered = 0;
let pulls = 0;
let cancellations = 0;

const body = new ReadableStream({
  pull(controller) {
    pulls += 1;
    if (offered < offeredBytes) {
      controller.enqueue(new Uint8Array(chunkSize));
      offered += chunkSize;
    } else {
      controller.close();
    }
  },
  cancel() {
    cancellations += 1;
  },
});

const client = new SurfaceClient({
  baseUrl: "https://cc.example.com",
  token: "synthetic-token",
  workspaceId: "ws-1",
  deviceId: "desk-1",
  platform: "desktop",
  fetchImpl: async () => new Response(body, {
    status: 200,
    headers: { "Content-Type": "application/json" },
  }),
});

let errorCode = "";
try {
  await client.getMe();
} catch (error) {
  errorCode = error instanceof Error && "code" in error ? String(error.code) : "unknown";
}

const result = {
  offeredBytes,
  bytesConsumed: offered,
  chunkSize,
  pulls,
  cancellations,
  errorCode,
};
console.log(JSON.stringify(result, null, 2));
if (errorCode !== "response_too_large") {
  throw new Error(`expected response_too_large, got ${errorCode || "success"}`);
}
