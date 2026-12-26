// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

(() => {
  const csrf = document.querySelector('meta[name="csrf-token"]')?.getAttribute("content") ?? "";
  const statusEl = document.getElementById("status-msg");
  const vaultBadge = document.getElementById("vault-badge");
  const streamBadge = document.getElementById("stream-badge");
  const deliveriesList = document.getElementById("deliveries-list");
  const workspaceList = document.getElementById("workspace-list");
  const ccctlOutput = document.getElementById("ccctl-output");
  const form = document.getElementById("profile-form");

  function setStatus(msg) {
    statusEl.textContent = msg;
  }

  async function apiPost(path, payload) {
    const res = await fetch(path, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-CSRF-Token": csrf,
      },
      body: JSON.stringify(payload),
    });
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
  }

  async function refreshState() {
    const res = await fetch("/api/state");
    if (!res.ok) return;
    const state = await res.json();
    vaultBadge.textContent = `Vault: ${state.vault_backend}`;
    streamBadge.textContent = `Stream: ${state.stream_status}`;
    if (state.active_profile) {
      for (const [k, v] of Object.entries(state.active_profile)) {
        const input = form.elements.namedItem(k);
        if (input && typeof v === "string" && !input.value) {
          input.value = v;
        }
      }
    }
    deliveriesList.replaceChildren();
    for (const item of state.deliveries || []) {
      const li = document.createElement("li");
      const label = document.createElement("span");
      label.textContent = `[${item.kind}] ${item.title} (${item.state})`;
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "secondary";
      btn.textContent = "Open";
      btn.addEventListener("click", async () => {
        try {
          const out = await apiPost("/api/open-workbench", { target: item.path });
          setStatus(`Validated workbench URL: ${out.url}`);
        } catch (err) {
          setStatus(err.message);
        }
      });
      li.append(label, btn);
      deliveriesList.append(li);
    }
    workspaceList.replaceChildren();
    for (const entry of state.local_entries || []) {
      const li = document.createElement("li");
      const tag = entry.protected ? " [protected]" : entry.is_dir ? "/" : "";
      li.textContent = `${entry.name}${tag}`;
      workspaceList.append(li);
    }
  }

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const data = Object.fromEntries(new FormData(form).entries());
    const secret = data.secret || "";
    delete data.secret;
    try {
      await apiPost("/api/profile", { profile: { ...data, authMode: "bearer" }, secret });
      form.elements.namedItem("secret").value = "";
      setStatus("Profile saved and desktop device registered.");
      await refreshState();
    } catch (err) {
      setStatus(err.message);
    }
  });

  document.getElementById("open-wb-btn").addEventListener("click", async () => {
    try {
      const out = await apiPost("/api/open-workbench", { target: "/command-center" });
      setStatus(`Workbench: ${out.url}`);
    } catch (err) {
      setStatus(err.message);
    }
  });

  document.getElementById("poll-btn").addEventListener("click", async () => {
    try {
      await apiPost("/api/deliveries/poll", { limit: 20 });
      await refreshState();
      setStatus("Deliveries refreshed.");
    } catch (err) {
      setStatus(err.message);
    }
  });

  for (const btn of document.querySelectorAll("[data-ccctl]")) {
    btn.addEventListener("click", async () => {
      const command = btn.getAttribute("data-ccctl");
      try {
        const out = await apiPost("/api/ccctl", { command });
        ccctlOutput.textContent = out.stdout || out.stderr || JSON.stringify(out, null, 2);
      } catch (err) {
        ccctlOutput.textContent = err.message;
      }
    });
  }

  refreshState();
  setInterval(refreshState, 5000);
})();
