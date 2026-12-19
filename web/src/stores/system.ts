// Server capabilities and limits, loaded once at boot and refreshable.
import { defineStore } from 'pinia';
import { computed, ref } from 'vue';

import { getFormats, getHealth } from '@/lib/api';
import type { AuthState, FormatsResponse, Health } from '@/lib/types';

const ANONYMOUS_AUTH: AuthState = { enabled: false, method: 'none', authenticated: false };

export const useSystemStore = defineStore('system', () => {
  const health = ref<Health | null>(null);
  const formats = ref<FormatsResponse | null>(null);
  const loading = ref(false);
  const error = ref('');

  const serverAvailable = computed(() => health.value?.server_conversion === true);
  const maxUploadBytes = computed(() => health.value?.max_upload_bytes ?? 2 * 1024 * 1024 * 1024);
  const targetMaxMB = computed(() =>
    Math.floor((health.value?.target_size_max_bytes ?? 4 * 1024 * 1024 * 1024) / 1_000_000),
  );
  const version = computed(() => health.value?.version.version ?? 'dev');

  const auth = computed<AuthState>(() => health.value?.auth ?? ANONYMOUS_AUTH);
  const authEnabled = computed(() => auth.value.enabled);
  const authenticated = computed(() => auth.value.authenticated);
  const authRequired = computed(() => authEnabled.value && !authenticated.value);
  const user = computed(() => auth.value.user ?? '');
  /** retentionSeconds is how long a finished server output stays downloadable. */
  const retentionSeconds = computed(() => health.value?.job_retention_seconds ?? 3600);

  async function load(): Promise<void> {
    if (loading.value) return;
    loading.value = true;
    error.value = '';
    try {
      const [nextHealth, nextFormats] = await Promise.all([getHealth(), getFormats()]);
      health.value = nextHealth;
      formats.value = nextFormats;
    } catch (failure) {
      error.value = failure instanceof Error ? failure.message : String(failure);
      health.value = null;
      formats.value = null;
    } finally {
      loading.value = false;
    }
  }

  /** resolveEngine downgrades a stored server preference when the server cannot encode. */
  function resolveEngine(engine: 'local' | 'server'): 'local' | 'server' {
    return engine === 'server' && serverAvailable.value ? 'server' : 'local';
  }

  /** loginUrl returns to the current page after a successful sign-in. */
  function loginUrl(): string {
    const next = `${window.location.pathname}${window.location.search}${window.location.hash}`;
    return `/login?next=${encodeURIComponent(next)}`;
  }

  // The converter registers a hook that snapshots the selected files and
  // per-file settings before the login redirect leaves this page.
  let beforeLogin: (() => Promise<void> | void) | null = null;
  let loginPending = false;

  function setBeforeLogin(hook: () => Promise<void> | void): void {
    beforeLogin = hook;
  }

  async function navigateToLogin(): Promise<void> {
    if (loginPending) return;
    loginPending = true;
    try {
      await beforeLogin?.();
    } catch {
      // Losing the queue is better than blocking sign-in.
    }
    window.location.assign(loginUrl());
  }

  /** startLogin saves the current queue and sends this tab to the login page. */
  function startLogin(): void {
    void navigateToLogin();
  }

  async function logout(): Promise<void> {
    const next = `${window.location.pathname}${window.location.search}${window.location.hash}`;
    window.location.assign(`/api/auth/logout?next=${encodeURIComponent(next)}`);
  }

  return {
    health,
    formats,
    loading,
    error,
    serverAvailable,
    maxUploadBytes,
    targetMaxMB,
    version,
    auth,
    authEnabled,
    authenticated,
    authRequired,
    user,
    retentionSeconds,
    load,
    resolveEngine,
    loginUrl,
    setBeforeLogin,
    startLogin,
    logout,
  };
});
