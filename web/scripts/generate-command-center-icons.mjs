// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Generates two deterministic PNG icons without extra dependencies.
// The centered branch motif fits the maskable safe circle; its background
// fills the entire canvas so the OS can crop it into any mask shape.
import {deflateSync} from "node:zlib";
import {writeFileSync} from "node:fs";

function crc32(bytes) {
  let crc = 0xffffffff;
  for (const b of bytes) {
    crc ^= b;
    for (let i = 0; i < 8; i++) {crc = (crc >>> 1) ^ ((crc & 1) ? 0xedb88320 : 0);}
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function chunk(name, body) {
  const type = Buffer.from(name);
  const size = Buffer.alloc(4); size.writeUInt32BE(body.length);
  const crc = Buffer.alloc(4); crc.writeUInt32BE(crc32(Buffer.concat([type, body])));
  return Buffer.concat([size, type, body, crc]);
}

const background = [15, 23, 42];
const panel = [30, 41, 59];
const line = [148, 163, 184];
const accent = [56, 189, 248];
const white = [248, 250, 252];
const nodes = [[0.32, 0.32], [0.32, 0.68], [0.68, 0.32], [0.68, 0.68]];
const segments = [[nodes[0], nodes[1]], [nodes[0], nodes[2]], [nodes[1], nodes[3]], [nodes[2], nodes[3]]];

function distanceToSegment(x, y, a, b) {
  const dx = b[0] - a[0], dy = b[1] - a[1];
  const t = Math.max(0, Math.min(1, ((x - a[0]) * dx + (y - a[1]) * dy) / (dx * dx + dy * dy)));
  return Math.hypot(x - a[0] - t * dx, y - a[1] - t * dy);
}

function sample(x, y) {
  let color = Math.hypot(x - 0.5, y - 0.5) < 0.37 ? panel : background;
  if (segments.some(([a, b]) => distanceToSegment(x, y, a, b) < 0.018)) {color = line;}
  for (const [index, point] of nodes.entries()) {
    const d = Math.hypot(x - point[0], y - point[1]);
    if (d < 0.067) {color = index === 0 || index === 3 ? accent : white;}
    if (d < 0.039) {color = background;}
  }
  return color;
}

function makePNG(size) {
  const raw = Buffer.alloc(size * (1 + 3 * size));
  for (let y = 0; y < size; y++) {
    const offset = y * (1 + 3 * size);
    for (let x = 0; x < size; x++) {
      const rgb = [0, 0, 0];
      for (const oy of [0.25, 0.75]) for (const ox of [0.25, 0.75]) {
        const color = sample((x + ox) / size, (y + oy) / size);
        for (let i = 0; i < 3; i++) {rgb[i] += color[i];}
      }
      for (let i = 0; i < 3; i++) {raw[offset + 1 + x * 3 + i] = Math.round(rgb[i] / 4);}
    }
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0); ihdr.writeUInt32BE(size, 4); ihdr[8] = 8; ihdr[9] = 2;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", deflateSync(raw, {level: 9})), chunk("IEND", Buffer.alloc(0))]);
}

for (const size of [192, 512]) {
  writeFileSync(new URL(`../public/command-center-icon-${size}.png`, import.meta.url), makePNG(size));
}
