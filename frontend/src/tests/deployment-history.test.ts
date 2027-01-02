import { describe, expect, it } from 'vitest';
import { previousDeployment } from '../lib/deployment-history';
import type { Deployment } from '../lib/types';

function deployment(id: string, active: boolean, slug = 'site'): Deployment {
  return {
    id, project_id: 'p', snapshot_id: id, slug, publish_url: '',
    active, allow_indexing: false, created_at: '2026-12-29T12:00:00Z'
  };
}

describe('rollback destination', () => {
  it('only offers a rollback on the active source and selects its immediate same-slug predecessor', () => {
    const a = deployment('A', false);
    const b = deployment('B', false);
    const other = deployment('other', true, 'elsewhere');
    const c = deployment('C', true);
    const history = [c, other, b, a];
    expect(previousDeployment(history, c)?.id).toBe('B');
    expect(previousDeployment(history, b)).toBeUndefined();
    expect(previousDeployment(history, a)).toBeUndefined();
    expect(previousDeployment(history, other)).toBeUndefined();
  });

  it('offers the next step after rollback and nothing when the oldest version is active', () => {
    const a = deployment('A', false);
    const b = deployment('B', true);
    const c = deployment('C', false);
    expect(previousDeployment([c, b, a], b)?.id).toBe('A');
    const oldest = { ...a, active: true };
    expect(previousDeployment([c, { ...b, active: false }, oldest], oldest)).toBeUndefined();
  });
});
