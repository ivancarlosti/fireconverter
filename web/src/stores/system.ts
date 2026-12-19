// Server capabilities and limits, loaded once at boot and refreshable.
import { defineStore } from 'pinia';
import { computed, ref } from 'vue';

import { getAuthSession, getFormats, getHealth } from '@/lib/api';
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

  // Sign-in normally runs in a popup so the current tab keeps its queue and
  // per-file settings in memory. Polling picks up the new session cookie.
  let authWatchTimer: number | undefined;
  let authWatchHandler: ((event: MessageEvent) => void) | undefined;
  let authWatchPopup: Window | null = null;

  function stopAuthWatch(): void {
    if (authWatchTimer !== undefined) window.clearInterval(authWatchTimer);
    authWatchTimer = undefined;
    if (authWatchHandler) window.removeEventListener('message', authWatchHandler);
    authWatchHandler = undefined;
    authWatchPopup = null;
  }

  async function refreshAuthOnce(): Promise<boolean> {
    try {
      const session = await getAuthSession();
      if (session.authenticated && health.value) {
        health.value = { ...health.value, auth: session };
      }
      return session.authenticated;
    } catch {
      return false;
    }
  }

  function watchLoginPopup(popup: Window): void {
    authWatchPopup = popup;
    const finish = (authenticated: boolean): void => {
      if (authWatchPopup !== popup) return;
      stopAuthWatch();
      popup.close();
      if (authenticated) void load();
    };
    authWatchHandler = (event: MessageEvent) => {
      if (event.origin !== window.location.origin) return;
      if (!event.data || event.data.type !== 'fireconverter-auth-complete') return;
      void refreshAuthOnce().then((authenticated) => {
        if (authenticated) finish(true);
      });
    };
    window.addEventListener('message', authWatchHandler);
    authWatchTimer = window.setInterval(() => {
      if (authWatchPopup !== popup) return;
      if (popup.closed) {
        void refreshAuthOnce().then((authenticated) => finish(authenticated));
        return;
      }
      void refreshAuthOnce().then((authenticated) => {
        if (authenticated) finish(true);
      });
    }, 500);
  }

  /** startLogin signs in without navigating the current tab away when a popup
   * is allowed; otherwise it falls back to the regular full-page redirect. */
  function startLogin(): void {
    stopAuthWatch();
    const popup = window.open(
      `/login?next=${encodeURIComponent('/auth/complete')}`,
      'fireconverter_auth',
      'popup=yes,width=520,height=720,resizable=yes,scrollbars=yes',
    );
    if (!popup) {
      window.location.assign(loginUrl());
      return;
    }
    watchLoginPopup(popup);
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
    startLogin,
    logout,
  };
});
