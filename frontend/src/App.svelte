<script lang="ts">
  import { onMount } from 'svelte';
  import { api, ApiError, asArray, setCsrfToken } from './lib/api';
  import { errorMessage } from './lib/format';
  import { i18n } from './lib/i18n.svelte';
  import type { AuthMe, NoticeKind, Notify, Project, Workspace } from './lib/types';
  import ProjectsView from './lib/views/ProjectsView.svelte';
  import ProjectDetail from './lib/views/ProjectDetail.svelte';
  import AssetsView from './lib/views/AssetsView.svelte';
  import StatsView from './lib/views/StatsView.svelte';
  import KeysView from './lib/views/KeysView.svelte';
  import DomainsView from './lib/views/DomainsView.svelte';

  type View = 'projekte' | 'projekt' | 'assets' | 'statistik' | 'mcp' | 'domains';

  interface Route {
    view: View;
    projectID?: string;
    tab?: string;
  }

  function parseHash(): Route {
    const raw = (typeof location !== 'undefined' ? location.hash : '').replace(/^#\/?/, '');
    const [view, arg, tab] = raw.split('/');
    switch (view) {
      case 'projekt':
        return arg ? { view: 'projekt', projectID: decodeURIComponent(arg), tab: tab || 'dateien' } : { view: 'projekte' };
      case 'assets':
      case 'statistik':
      case 'mcp':
      case 'domains':
        return { view };
      default:
        return { view: 'projekte' };
    }
  }

  const t = i18n.t;

  const navItems: Array<[View, string]> = [
    ['projekte', 'nav.projects'],
    ['assets', 'nav.assets'],
    ['statistik', 'nav.stats'],
    ['mcp', 'nav.mcp'],
    ['domains', 'nav.domains']
  ];

  let auth = $state<AuthMe | null>(null);
  let oidcEnabled = $state(true);
  let bootError = $state('');
  let booting = $state(true);
  let workspaces = $state<Workspace[]>([]);
  let allProjects = $state<Project[]>([]);
  let workspaceID = $state('');
  let route = $state<Route>({ view: 'projekte' });
  let notice = $state<{ kind: NoticeKind; message: string } | null>(null);
  let noticeTimer: ReturnType<typeof setTimeout> | undefined;

  const workspace = $derived(workspaces.find((w) => w.id === workspaceID));

  const notify: Notify = (message, kind = 'info') => {
    notice = { kind, message };
    if (noticeTimer) clearTimeout(noticeTimer);
    noticeTimer = setTimeout(() => (notice = null), 6000);
  };

  function navigate(path: string) {
    location.hash = path;
    route = parseHash();
  }

  async function refresh() {
    try {
      allProjects = asArray(await api.projects('', ''));
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  function selectWorkspace(id: string) {
    workspaceID = id;
    try {
      localStorage.setItem('spaces.workspace', id);
    } catch {
      // Storage unavailable (private mode) — selection still works for this session.
    }
  }

  onMount(() => {
    route = parseHash();
    const onHash = () => (route = parseHash());
    window.addEventListener('hashchange', onHash);

    void (async () => {
      try {
        const me = await api.authMe();
        setCsrfToken(me.csrf_token);
        oidcEnabled = me.oidc_enabled;
        auth = me;
        const ws = asArray(await api.workspaces());
        workspaces = ws;
        let saved = '';
        try {
          saved = localStorage.getItem('spaces.workspace') ?? '';
        } catch {
          saved = '';
        }
        workspaceID = ws.some((w) => w.id === saved) ? saved : (ws[0]?.id ?? '');
        await refresh();
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          bootError = t('error.sessionExpired');
        } else if (err instanceof ApiError && err.status === 403) {
          bootError = t('error.noSession');
        } else {
          bootError = errorMessage(err);
        }
      } finally {
        booting = false;
      }
    })();

    return () => {
      window.removeEventListener('hashchange', onHash);
      if (noticeTimer) clearTimeout(noticeTimer);
    };
  });

  async function logout() {
    try {
      await api.logout();
    } catch {
      // Clear client state even if the session was already gone.
    }
    setCsrfToken('');
    auth = null;
    bootError = t('auth.loggedOut');
  }
</script>

<div class="shell">
  <header class="topbar">
    <a class="brand" href="#/projekte">
      <span class="brand-mark" aria-hidden="true">S</span>
      <span>Spaces</span>
    </a>
    {#if auth && workspaces.length > 0}
      <label for="workspace-select" class="small">{t('topbar.workspace')}</label>
      <select
        id="workspace-select"
        value={workspaceID}
        onchange={(e) => selectWorkspace(e.currentTarget.value)}
      >
        {#each workspaces as ws (ws.id)}
          <option value={ws.id}>{ws.name}</option>
        {/each}
      </select>
    {/if}
    <span class="spacer"></span>
    <button
      type="button"
      class="btn btn-sm"
      aria-label={t('lang.aria')}
      onclick={() => i18n.toggle()}
    >
      {t('lang.button')}
    </button>
    {#if auth}
      <span class="user-chip">{auth.principal.DisplayName || auth.principal.Email || auth.principal.UserID}</span>
      <button type="button" class="btn btn-sm" onclick={logout}>{t('action.logout')}</button>
    {/if}
  </header>

  {#if auth}
    <nav class="nav" aria-label={t('nav.aria')}>
      {#each navItems as [view, label]}
        <button
          type="button"
          aria-current={route.view === view || (view === 'projekte' && route.view === 'projekt') ? 'page' : undefined}
          onclick={() => navigate(`#/${view}`)}
        >
          {t(label)}
        </button>
      {/each}
    </nav>
  {/if}

  <main>
    {#if notice}
      <div class={`notice ${notice.kind === 'error' ? 'notice-error' : notice.kind === 'warn' ? 'notice-warn' : ''}`} role="status">
        <div class="notice-row">
          <span>{notice.message}</span>
          <button type="button" class="btn-sm" aria-label={t('action.closeNotice')} onclick={() => (notice = null)}>✕</button>
        </div>
      </div>
    {/if}

    {#if booting}
      <div class="empty">{t('boot.loading')}</div>
    {:else if !auth}
      <div class="login-box">
        <div class="card">
          <h1 style="margin-bottom: 0.75rem;">{t('login.title')}</h1>
          <p class="muted">{bootError || t('login.required')}</p>
          {#if oidcEnabled}
            <a class="btn btn-primary" href="/auth/oidc/redirect">{t('login.oidc')}</a>
          {/if}
          <p class="muted small" style="margin-top: 1rem;">
            {t('login.apiKeyHint')}
          </p>
        </div>
      </div>
    {:else if route.view === 'projekte'}
      <ProjectsView
        {workspaceID}
        {notify}
        onopen={(id) => navigate(`#/projekt/${encodeURIComponent(id)}/dateien`)}
      />
    {:else if route.view === 'projekt' && route.projectID}
      <ProjectDetail
        projectID={route.projectID}
        tab={route.tab}
        {workspace}
        workspaces={workspaces}
        {notify}
        ontab={(tab) => navigate(`#/projekt/${encodeURIComponent(route.projectID ?? '')}/${tab}`)}
        onback={() => navigate('#/projekte')}
        onchanged={refresh}
      />
    {:else if route.view === 'assets'}
      <AssetsView {workspaceID} {notify} onchanged={refresh} />
    {:else if route.view === 'statistik'}
      <StatsView projects={allProjects} {notify} onchanged={refresh} />
    {:else if route.view === 'mcp'}
      <KeysView {notify} />
    {:else if route.view === 'domains'}
      <DomainsView {workspaces} {workspace} projects={allProjects} />
    {/if}
  </main>
</div>
