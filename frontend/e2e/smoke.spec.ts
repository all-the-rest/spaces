import { expect, test, type Page } from '@playwright/test';

const workspaces = [
  {
    id: 'photography',
    name: 'Workspace Photography',
    base_domain: 'reisinger.pictures',
    publish_host: 'publish.reisinger.pictures',
    share_host: 'share.reisinger.pictures',
    classification_policy: 'confirm',
    security_profile: 'confidential',
    created_at: '2026-01-01T00:00:00Z'
  }
];

const projects = [
  {
    id: 'prj_1',
    workspace_id: 'photography',
    slug: 'portfolio',
    title: 'Portfolio',
    publish_domain: 'publish.reisinger.pictures',
    publish_url: 'https://publish.reisinger.pictures/portfolio/',
    security_profile: 'confidential',
    classification: 'GREEN',
    current_revision: 3,
    last_change_at: '2026-12-01T10:00:00Z',
    snapshot_due_at: '',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-12-01T10:00:00Z',
    archived: false
  }
];

const fileEntry = {
  path: 'index.html',
  sha256: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
  size: 14,
  mime: 'text/html'
};

interface MockOptions {
  patchRequests?: unknown[];
  patchHeaders?: Record<string, string>[];
  shareRequests?: unknown[];
  livePreviewRequests?: string[];
  revokeRequests?: string[];
}

const livePreview = {
  id: 'lvp_1',
  project_id: 'prj_1',
  token: 'a'.repeat(64),
  url: `https://share.reisinger.pictures/live/${'a'.repeat(64)}/`,
  expires_at: '',
  revoked_at: '',
  created_by: 'Admin',
  label: 'Live preview',
  created_at: '2026-12-25T11:50:00.000000000Z'
};

async function mockApi(page: Page, opts: MockOptions = {}) {
  await page.route('**/auth/me', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        principal: {
          UserID: 'usr_admin',
          Email: 'admin@example.test',
          DisplayName: 'Admin',
          IsAdmin: true,
          Scopes: { admin: true, 'projects:read': true, 'files:write': true },
          Source: 'oidc'
        },
        csrf_token: 'csrf-test-token',
        oidc_enabled: true
      })
    })
  );
  await page.route('**/api/v1/workspaces*', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(workspaces) })
  );
  await page.route('**/api/v1/workspaces/*/groups', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
  await page.route('**/api/v1/projects/prj_1', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(projects[0]) })
  );
  await page.route('**/api/v1/projects?*', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(projects) })
  );
  await page.route('**/api/v1/projects', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(projects) })
  );
  await page.route('**/api/v1/projects/prj_1/files/content*', (route) =>
    route.fulfill({ status: 200, contentType: 'text/html', body: '<h1>Hallo</h1>\n' })
  );
  await page.route('**/api/v1/projects/prj_1/files', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([fileEntry]) })
  );
  await page.route('**/api/v1/projects/prj_1/patch', async (route) => {
    opts.patchRequests?.push(route.request().postDataJSON());
    opts.patchHeaders?.push(route.request().headers());
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ changes: [], applied: true, revision: 4 })
    });
  });
  await page.route('**/api/v1/projects/prj_1/snapshots', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
  await page.route('**/api/v1/projects/prj_1/shares', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
  await page.route('**/api/v1/projects/prj_1/validate', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ valid: true, issues: [] }) })
  );
  await page.route('**/api/v1/projects/prj_1/deployments', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
  await page.route('**/api/v1/projects/prj_1/preview', async (route) => {
    opts.livePreviewRequests?.push(route.request().method());
    await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify(livePreview) });
  });
  await page.route('**/api/v1/live-previews/*/revoke', async (route) => {
    opts.revokeRequests?.push(route.request().method());
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ revoked: true }) });
  });
  await page.route('**/api/v1/shares', async (route) => {
    opts.shareRequests?.push(route.request().postDataJSON());
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'shr_1',
        project_id: 'prj_1',
        token: 'secret-token',
        label: 'Kunde',
        created_at: '2026-12-01T10:00:00Z'
      })
    });
  });
  await page.route('**/api/v1/assets*', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
  await page.route('**/api/v1/stats', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        logical_bytes: 2048,
        physical_bytes: 1024,
        saved_bytes: 1024,
        unique_blobs: 2,
        history_bytes: 512,
        reclaimable_bytes: 0,
        per_project_bytes: { prj_1: 2048 },
        history_per_project_bytes: { prj_1: 512 }
      })
    })
  );
  await page.route('**/api/v1/keys', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) })
  );
}

test('@smoke project overview and editor save via patch', { tag: ['@smoke'] }, async ({ page }) => {
  const patchRequests: unknown[] = [];
  const patchHeaders: Record<string, string>[] = [];
  await mockApi(page, { patchRequests, patchHeaders });
  await page.goto('/');

  await expect(page.getByRole('heading', { name: 'Projekte' })).toBeVisible();
  await expect(page.getByLabel('Workspace')).toHaveValue('photography');
  await expect(page.getByRole('button', { name: 'Portfolio' })).toBeVisible();

  await page.getByRole('button', { name: 'Öffnen' }).click();
  await expect(page.getByRole('heading', { name: 'Dateien' })).toBeVisible();
  await page.getByRole('treeitem', { name: /index.html/ }).click();

  const editor = page.getByLabel('Inhalt von index.html');
  await expect(editor).toHaveValue('<h1>Hallo</h1>\n');
  await editor.fill('<h1>Hallo Welt</h1>\n');
  await page.getByRole('button', { name: 'Speichern (Patch)' }).click();

  await expect(page.getByRole('status')).toContainText('Gespeichert');
  expect(patchRequests.length).toBe(1);
  expect(patchRequests[0]).toMatchObject({
    base_sha256: fileEntry.sha256,
    unified_diff: expect.stringContaining('+<h1>Hallo Welt</h1>')
  });
  expect(patchHeaders[0]['x-csrf-token']).toBe('csrf-test-token');
});

test('@regression shares and section navigation', { tag: ['@regression'] }, async ({ page }) => {
  const shareRequests: unknown[] = [];
  await mockApi(page, { shareRequests });
  await page.goto('/#/projekt/prj_1/freigaben');

  await page.getByLabel('Bezeichnung').fill('Kunde');
  await page.getByLabel('Passwort (optional)').fill('geheim');
  await page.getByRole('button', { name: 'Freigabe erstellen' }).click();

  await expect(page.getByText('Neue Freigabe (nur jetzt sichtbar):')).toBeVisible();
  await expect(page.getByRole('link', { name: /secret-token/ })).toBeVisible();
  expect(shareRequests[0]).toMatchObject({
    project_id: 'prj_1',
    label: 'Kunde',
    password: 'geheim'
  });

  await page.getByRole('navigation', { name: 'Hauptnavigation' }).getByRole('button', { name: 'Statistik' }).click();
  await expect(page.getByText('Logische Bytes')).toBeVisible();
  await page.getByRole('navigation', { name: 'Hauptnavigation' }).getByRole('button', { name: 'Domains' }).click();
  await expect(page.getByRole('heading', { name: 'Domain-Konfiguration' })).toBeVisible();
  await expect(page.getByText('publish.reisinger.pictures').first()).toBeVisible();
});

test('@regression null list responses do not break Domains/Stats views', { tag: ['@regression'] }, async ({ page }) => {
  const errors: string[] = [];
  page.on('pageerror', (err) => errors.push(err.message));
  await mockApi(page);
  // Reproduce the v0.1.0 backend returning literal null for an empty project list.
  for (const pattern of ['**/api/v1/projects?*', '**/api/v1/projects']) {
    await page.route(pattern, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: 'null' })
    );
  }
  await page.goto('/#/domains');
  await expect(page.getByRole('heading', { name: 'Domain-Konfiguration' })).toBeVisible();
  await expect(page.getByText('Keine aktiven Veröffentlichungen.')).toBeVisible();

  await page.getByRole('navigation', { name: 'Hauptnavigation' }).getByRole('button', { name: 'Statistik' }).click();
  await expect(page.getByText('Keine Projekte sichtbar.')).toBeVisible();
  expect(errors).toEqual([]);
});

test('@feature:live-preview create and revoke link', { tag: ['@feature:live-preview'] }, async ({ page }) => {
  const livePreviewRequests: string[] = [];
  const revokeRequests: string[] = [];
  await mockApi(page, { livePreviewRequests, revokeRequests });
  await page.goto('/#/projekt/prj_1/veroeffentlichung');

  await expect(page.getByRole('heading', { name: 'Veröffentlichung' })).toBeVisible();
  await page.getByRole('button', { name: 'Private Vorschau erstellen' }).click();

  const link = page.getByRole('link', { name: livePreview.url });
  await expect(link).toBeVisible();
  await expect(page.getByRole('button', { name: 'Widerrufen' })).toBeVisible();
  await expect(page.getByText(/gültig bis/i)).toHaveCount(0);
  expect(livePreviewRequests).toEqual(['POST']);

  await page.getByRole('button', { name: 'Widerrufen' }).click();
  await expect(link).toHaveCount(0);
  expect(revokeRequests).toEqual(['POST']);
});

test('Indexing follows the active slug', { tag: ['@regression', '@feature:indexing'] }, async ({ page }) => {
  await mockApi(page);
  await page.route('**/api/v1/projects/prj_1', route =>
    route.fulfill({ json: { ...projects[0], security_profile: 'interactive' } }));
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/api/v1/projects/prj_1/deployments', async route => {
    await pending;
    await route.fulfill({ json: [
      { id: '1', slug: 'old', active: false, allow_indexing: true },
      { id: '2', slug: 'portfolio', active: true, allow_indexing: true },
      { id: '3', slug: 'other', active: true, allow_indexing: false }
    ].map(dep => ({ ...dep, created_at: projects[0].created_at })) });
  });
  await page.route('**/api/v1/projects/prj_1/publish', route =>
    route.fulfill({ json: { deployment: { slug: 'portfolio' } } }));
  await page.goto('/#/projekt/prj_1/veroeffentlichung');
  const slug = page.locator('#publish-slug');
  const box = page.getByRole('checkbox', { name: /Suchmaschinen/ });
  const submit = page.getByRole('button', { name: 'Veröffentlichen', exact: true });
  await expect(submit).toBeDisabled();
  await expect(slug).toBeDisabled();
  release();
  await expect(slug).toHaveValue('portfolio');
  await expect(box).toBeChecked();
  await expect(box).toHaveAccessibleDescription(/noindex/);
  for (const value of ['other', 'old', 'new', 'another']) {
    await slug.fill(value);
    await expect(box).not.toBeChecked();
    await box.check();
  }
  await slug.fill('portfolio');
  await box.uncheck();
  await slug.fill('other');
  await slug.fill('');
  await expect(box).toBeChecked();
  await box.uncheck();
  const request = page.waitForRequest('**/api/v1/projects/prj_1/publish');
  await submit.click();
  expect((await request).postDataJSON()).toMatchObject({ slug: 'portfolio', allow_indexing: false });
});

test('Rollback confirms the actual predecessor and stops at the oldest version', { tag: ['@regression', '@feature:rollback'] }, async ({ page }) => {
  await mockApi(page);
  let entries = ['C', 'B', 'A'].map(id => ({
    id, project_id: 'prj_1', snapshot_id: `snap_${id}`, slug: 'portfolio',
    publish_url: '', active: id === 'C', allow_indexing: false,
    created_at: '2026-12-29T12:00:00.000000000Z'
  }));
  await page.route('**/api/v1/projects/prj_1/deployments', route => route.fulfill({ json: entries }));
  await page.route('**/api/v1/deployments/*/rollback', route => {
    const source = new URL(route.request().url()).pathname.split('/').at(-2);
    const index = entries.findIndex(entry => entry.id === source);
    if (index < 0 || !entries[index].active || !entries[index + 1]) {
      return route.fulfill({ status: 409, json: { error: 'invalid rollback' } });
    }
    const target = entries[index + 1].id;
    entries = entries.map(entry => ({ ...entry, active: entry.id === target }));
    return route.fulfill({ json: entries[index + 1] });
  });
  await page.goto('/#/projekt/prj_1/veroeffentlichung');
  const rollback = page.getByRole('button', { name: 'Zum Vorgänger zurückrollen' });
  for (const [source, target] of [['C', 'B'], ['B', 'A']]) {
    await expect(rollback).toHaveCount(1);
    const request = page.waitForRequest(`**/api/v1/deployments/${source}/rollback`);
    const pendingDialog = page.waitForEvent('dialog');
    const click = rollback.click();
    const dialog = await pendingDialog;
    expect(dialog.message()).toContain(`snap_${target}`);
    await dialog.accept();
    await click;
    expect((await request).method()).toBe('POST');
    await expect(page.locator('.list-item').filter({ hasText: `snap_${target}` }).getByText('Aktiv', { exact: true })).toBeVisible();
  }
  await expect(rollback).toHaveCount(0);
});

test('@feature:reload opt-in script hint in Admin UI', { tag: ['@feature:reload'] }, async ({ page }) => {
  await mockApi(page);
  await page.goto('/#/projekt/prj_1/veroeffentlichung');

  await expect(page.getByRole('heading', { name: 'Veröffentlichung' })).toBeVisible();
  await expect(page.getByText('Hinweis: Veröffentlichte Seiten können Aktualisierungshinweise aktivieren mit')).toBeVisible();
  await expect(page.getByRole('checkbox', { name: /Suchmaschinen/ })).toHaveCount(0);
  await expect(page.locator('code', { hasText: '/__spaces/reload.js' })).toContainText('data-spaces-reload="prompt"');
});

test('@feature:i18n switch between DE and EN', { tag: ['@feature:i18n'] }, async ({ page }) => {
  await mockApi(page);
  await page.goto('/');

  await expect(page.getByRole('heading', { name: 'Projekte' })).toBeVisible();
  const toggle = page.getByRole('button', { name: 'Sprache umschalten (Deutsch / Englisch)' });
  await expect(toggle).toHaveText('Sprache: DE');
  await toggle.click();
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Projects' })).toBeVisible();

  await page.reload();
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();

  const toggleEn = page.getByRole('button', { name: 'Switch language (German / English)' });
  await expect(toggleEn).toHaveText('Language: EN');
  await toggleEn.click();
  await expect(page.getByRole('heading', { name: 'Projekte' })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Hauptnavigation' }).getByRole('button', { name: 'Projekte' })).toBeVisible();
});

test('@feature:mcp-url grouped permissions, reveal and repeated copy', { tag: ['@feature:mcp-url'] }, async ({ page }) => {
  const secret = 'b'.repeat(64);
  const url = `https://spaces.all-the-rest/mcp/${secret}`;
  const createdUrl = `https://spaces.all-the-rest/mcp/${'c'.repeat(64)}`;
  const revealCounts = { value: 0 };
  const createBodies: unknown[] = [];
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await mockApi(page);
  await page.route('**/api/v1/keys', async (route) => {
    if (route.request().method() === 'POST') {
      createBodies.push(route.request().postDataJSON());
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({
          id: 'key_new',
          user_id: 'usr_admin',
          name: 'ChatGPT',
          key: 'c'.repeat(64),
          url: createdUrl,
          scopes: ['projects:read', 'files:read', 'files:write'],
          expires_at: '',
          revoked_at: '',
          last_used_at: '',
          created_at: '2026-12-25T12:00:00Z',
          secret_available: true
        })
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          id: 'key_1',
          user_id: 'usr_admin',
          name: 'ChatGPT',
          scopes: ['projects:read', 'files:read'],
          expires_at: '',
          revoked_at: '',
          last_used_at: '',
          created_at: '2026-12-25T12:00:00Z',
          secret_available: true
        },
        {
          id: 'key_legacy',
          user_id: 'usr_admin',
          name: 'Alt',
          scopes: ['projects:read'],
          expires_at: '',
          revoked_at: '',
          last_used_at: '',
          created_at: '2026-12-24T12:00:00Z',
          secret_available: false
        }
      ])
    });
  });
  await page.route('**/api/v1/keys/key_1/secret', async (route) => {
    revealCounts.value += 1;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        key_id: 'key_1',
        secret,
        url,
        revealed_at: '2026-12-25T12:01:00Z',
        reveal_count: revealCounts.value
      })
    });
  });

  await page.goto('/#/mcp');
  await expect(page.getByRole('heading', { name: 'MCP & API-Schlüssel' })).toBeVisible();
  await expect(page.getByText('Für diesen Zugang wurde kein wiederherstellbares Secret gespeichert; bitte neu anlegen.')).toBeVisible();

  await page.getByRole('button', { name: 'URL anzeigen' }).click();
  const dialog = page.getByRole('dialog', { name: 'URL für ChatGPT anzeigen' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('textbox')).toHaveValue(url);
  await expect(dialog.getByText('1 Abrufe in den letzten 90 Tagen')).toBeVisible();

  // Copy twice without asking the server again; the clipboard keeps the same URL.
  const copyButton = dialog.getByRole('button', { name: /URL kop/ });
  await copyButton.click();
  await expect(dialog.getByRole('button', { name: 'URL kopiert' })).toBeVisible();
  await copyButton.click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(url);
  expect(revealCounts.value).toBe(1);
  await dialog.getByRole('button', { name: 'Fertig' }).click();

  // Re-revealing is allowed, audited and shows the incremented count.
  await page.getByRole('button', { name: 'URL anzeigen' }).click();
  await expect(dialog.getByText('2 Abrufe in den letzten 90 Tagen')).toBeVisible();
  expect(revealCounts.value).toBe(2);
  await dialog.getByRole('button', { name: 'Fertig' }).click();

  // Creation exposes grouped read/write/admin permissions and the copyable URL.
  await page.getByRole('button', { name: '+ Neuer Schlüssel' }).click();
  const createDialog = page.getByRole('dialog', { name: 'Neuer MCP-Schlüssel' });
  await createDialog.getByLabel('Name').fill('ChatGPT');
  await expect(createDialog.getByText('2 von 11 Berechtigungen ausgewählt')).toBeVisible();
  await createDialog.getByLabel('Alle in Schreiben').click();
  await expect(createDialog.getByText('8 von 11 Berechtigungen ausgewählt')).toBeVisible();
  await createDialog.getByRole('checkbox', { name: /Dateien schreiben/ }).uncheck();
  await expect(createDialog.getByText('7 von 11 Berechtigungen ausgewählt')).toBeVisible();
  await createDialog.getByRole('button', { name: 'Anlegen' }).click();

  const result = page.getByTestId('mcp-create-result');
  await expect(result).toBeVisible();
  await expect(result.getByRole('textbox', { name: 'URL für den MCP-Client:' })).toHaveValue(createdUrl);
  await result.getByRole('button', { name: 'URL kopieren' }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(createdUrl);
  expect(createBodies).toHaveLength(1);
  expect(createBodies[0]).toMatchObject({
    name: 'ChatGPT',
    scopes: expect.arrayContaining([
      'projects:read',
      'files:read',
      'projects:write',
      'assets:write',
      'snapshots:write',
      'deployments:write',
      'shares:write'
    ])
  });
  expect((createBodies[0] as { scopes: string[] }).scopes).not.toContain('files:write');

  // Regression: dismissing the create result returns focus to the
  // "+ Neuer Schlüssel" button instead of dropping it on <body>.
  await result.getByRole('button', { name: 'Fertig' }).click();
  expect(await page.evaluate(() => document.activeElement?.id)).toBe('keys-new');

  // Regression: a failed reveal (429) must return focus to the reveal
  // button, which the busy state temporarily disables (blurring it).
  await page.route('**/api/v1/keys/key_1/secret', async (route) => {
    await route.fulfill({
      status: 429,
      contentType: 'application/json',
      headers: { 'Retry-After': '60' },
      body: JSON.stringify({ error: { code: 'rate_limited', message: 'too many requests' } })
    });
  });
  const revealBtn = page.getByRole('button', { name: 'URL anzeigen' });
  await revealBtn.focus();
  await revealBtn.click();
  await expect(revealBtn).toBeEnabled();
  expect(await page.evaluate(() => document.activeElement?.getAttribute('aria-label'))).toContain(
    'URL anzeigen'
  );
});
