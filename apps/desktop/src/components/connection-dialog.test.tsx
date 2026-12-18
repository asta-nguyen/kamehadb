import { renderToStaticMarkup } from 'react-dom/server';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import type { ConnectionProfile } from '@kamehadb/shared';
import { KIND } from '@/lib/kinds';
import { ConnectionDialog, invalidatesConnectionTest, needsPasswordReentry } from './connection-dialog';

// Render dialog parts inline so the switch markup is reachable in Vitest's
// Node-only setup; the real dialog portals out of the server-rendered tree.
vi.mock('@/components/ui/dialog', () => ({
  Dialog: ({ children }: { children?: ReactNode }) => <>{children}</>,
  DialogTrigger: ({ children, render }: { children?: ReactNode; render?: ReactNode }) => <>{render ?? children}</>,
  DialogContent: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  DialogHeader: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children?: ReactNode }) => <h2>{children}</h2>,
}));

vi.mock('@/hooks/use-connections', () => ({
  useCreateConnection: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateConnection: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useTestConnection: () => ({ mutateAsync: vi.fn(), isPending: false, reset: vi.fn(), data: undefined }),
}));

const storeMocks = vi.hoisted(() => ({
  openNewQueryTab: vi.fn(),
  openGraphTab: vi.fn(),
  openDatabaseStatsTab: vi.fn(),
  openSchemaTimelineTab: vi.fn(),
  openMongoQueryTab: vi.fn(),
  openMongoShellTab: vi.fn(),
  openRedisQueryTab: vi.fn(),
  openRedisTab: vi.fn(),
  appStore: { state: { activeMongoDatabase: null as string | null } },
}));

vi.mock('@/store', () => storeMocks);

function profile(overrides: Partial<ConnectionProfile>): ConnectionProfile {
  return {
    id: 'conn-1',
    name: 'Test',
    kind: KIND.POSTGRES,
    host: 'localhost',
    hasPassword: false,
    hasConnectionString: false,
    readOnly: true,
    mcpEnabled: false,
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    ...overrides,
  };
}

describe('SQLReadOnlySwitch', () => {
  it('defaults on for a new SQL connection', () => {
    const html = renderToStaticMarkup(<ConnectionDialog open />);
    expect(html).toContain('Read-only');
    expect(html).toContain('MCP stays read-only');
    expect(html).toMatch(/id="read-only"[^>]*checked=""/);
  });

  it('defaults on for a saved profile missing the readOnly field', () => {
    const legacy = { ...profile({}), readOnly: undefined } as unknown as ConnectionProfile;
    const html = renderToStaticMarkup(<ConnectionDialog open editConnection={legacy} />);
    expect(html).toMatch(/id="read-only"[^>]*checked=""/);
  });

  it('restores an explicit off value when editing', () => {
    const html = renderToStaticMarkup(<ConnectionDialog open editConnection={profile({ readOnly: false })} />);
    expect(html).toContain('id="read-only"');
    expect(html).not.toMatch(/id="read-only"[^>]*checked=""/);
  });

  it('hides the switch for non-SQL kinds', () => {
    for (const kind of [KIND.MONGODB, KIND.REDIS]) {
      const html = renderToStaticMarkup(<ConnectionDialog open editConnection={profile({ kind })} />);
      expect(html).not.toContain('id="read-only"');
      expect(html).not.toContain('MCP stays read-only');
    }
  });
});

describe('saved secrets', () => {
  it('never prefills a saved MongoDB connection string', () => {
    const html = renderToStaticMarkup(
      <ConnectionDialog open editConnection={profile({ kind: KIND.MONGODB, hasConnectionString: true })} />,
    );
    expect(html).toMatch(/id="connectionString"[^>]*placeholder="Saved, leave empty to keep"/);
    expect(html).not.toMatch(/id="connectionString"[^>]*value="/);
  });

  it('asks for a MongoDB connection string when none is saved', () => {
    const html = renderToStaticMarkup(<ConnectionDialog open editConnection={profile({ kind: KIND.MONGODB })} />);
    expect(html).toMatch(/id="connectionString"[^>]*placeholder="mongodb:\/\/localhost:27017"/);
  });

  it('marks a saved password without showing it', () => {
    const html = renderToStaticMarkup(<ConnectionDialog open editConnection={profile({ hasPassword: true })} />);
    expect(html).toMatch(/id="password"[^>]*placeholder="Saved, leave empty to keep"/);
    expect(html).not.toMatch(/id="password"[^>]*value="/);
  });
});

describe('saved password and a changed endpoint', () => {
  const saved = { hasPassword: true };

  it('asks again when host, port, username or kind change without a new password', () => {
    for (const changes of [{ host: 'evil.example' }, { port: 6543 }, { username: 'root' }, { kind: KIND.MYSQL }]) {
      expect(needsPasswordReentry(saved, { kind: KIND.POSTGRES }, changes)).toBe(true);
    }
  });

  it('keeps the saved password for metadata edits, a typed password or a cleared one', () => {
    expect(needsPasswordReentry(saved, { kind: KIND.POSTGRES }, { name: 'renamed' })).toBe(false);
    expect(needsPasswordReentry(saved, { kind: KIND.POSTGRES, password: 'new' }, { host: 'h2' })).toBe(false);
    expect(needsPasswordReentry(saved, { kind: KIND.CLICKHOUSE }, { host: 'h2', clearPassword: true })).toBe(false);
    expect(needsPasswordReentry({ hasPassword: false }, { kind: KIND.POSTGRES }, { host: 'h2' })).toBe(false);
    expect(needsPasswordReentry(saved, { kind: KIND.SQLITE }, { kind: KIND.SQLITE })).toBe(false);
  });

  it('offers to clear a saved password only where it is optional', () => {
    const optional = renderToStaticMarkup(
      <ConnectionDialog open editConnection={profile({ kind: KIND.CLICKHOUSE, hasPassword: true })} />,
    );
    expect(optional).toContain('Clear saved password');
    const required = renderToStaticMarkup(<ConnectionDialog open editConnection={profile({ hasPassword: true })} />);
    expect(required).not.toContain('Clear saved password');
  });
});

describe('invalidatesConnectionTest', () => {
  it('clears the result when a field that changes the connection is edited', () => {
    for (const field of [
      'host',
      'port',
      'database',
      'username',
      'password',
      'kind',
      'ssl',
      'sslCaCert',
      'connectionString',
      'filePath',
    ]) {
      expect(invalidatesConnectionTest(field)).toBe(true);
    }
  });

  it('keeps the result for display-only edits and form resets', () => {
    for (const field of ['name', 'color', 'readOnly', undefined]) {
      expect(invalidatesConnectionTest(field)).toBe(false);
    }
  });
});
