import { describe, expect, it } from 'vitest';
import { SCOPES, SCOPE_GROUPS } from '../lib/format';

describe('scope groups', () => {
  it('partition SCOPES exactly (no scope missing or duplicated)', () => {
    const grouped = SCOPE_GROUPS.flatMap((g) => [...g.scopes]);
    expect(new Set(grouped).size).toBe(grouped.length);
    expect([...grouped].sort()).toEqual([...SCOPES].sort());
  });

  it('keeps read/write/admin group order', () => {
    expect(SCOPE_GROUPS.map((g) => g.id)).toEqual(['read', 'write', 'admin']);
    for (const g of SCOPE_GROUPS) {
      for (const s of g.scopes) {
        if (g.id === 'admin') expect(s).toBe('admin');
        else expect(s.endsWith(`:${g.id}`)).toBe(true);
      }
    }
  });
});
