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
}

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
