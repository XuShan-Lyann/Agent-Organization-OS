// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

/** Validates an opaque secret-store reference key without allowing path or control characters. */
export function requireSecretRef(keyRef: string): string {
  const trimmed = keyRef.trim();
  if (!trimmed || /[\s/\\?#\u0000-\u001f\u007f]/.test(trimmed)) {
    throw new Error(`invalid secret reference: ${keyRef}`);
  }
  return trimmed;
}

/**
 * Host-provided secret storage contract (e.g., OS Keychain, Credential Manager,
 * Android Keystore). Clients reference credentials by opaque keyRef rather than
 * persisting raw bearer tokens or session cookies in plaintext configs or URLs.
 */
export interface SecretStorageBridge {
  getSecret(keyRef: string): string | null | Promise<string | null>;
  setSecret?(keyRef: string, secret: string): void | Promise<void>;
  deleteSecret?(keyRef: string): void | Promise<void>;
}

/**
 * Non-persistent in-memory SecretStorageBridge for tests and ephemeral hosts.
 * Redacts all stored values from JSON serialization and string coercion.
 */
export class InMemorySecretStorage implements SecretStorageBridge {
  readonly #secrets = new Map<string, string>();

  getSecret(keyRef: string): string | null {
    const ref = requireSecretRef(keyRef);
    return this.#secrets.get(ref) ?? null;
  }

  setSecret(keyRef: string, secret: string): void {
    const ref = requireSecretRef(keyRef);
    const trimmed = secret.trim();
    if (!trimmed) {
      throw new Error("secret value must be non-empty");
    }
    this.#secrets.set(ref, trimmed);
  }

  deleteSecret(keyRef: string): void {
    const ref = requireSecretRef(keyRef);
    this.#secrets.delete(ref);
  }

  toJSON(): { redacted: true; count: number } {
    return { redacted: true, count: this.#secrets.size };
  }

  toString(): string {
    return "[RedactedSecretStorage]";
  }
}
