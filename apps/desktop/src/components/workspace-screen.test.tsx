import { renderToStaticMarkup } from 'react-dom/server';
import { prerender } from 'react-dom/static';
import { describe, expect, it, vi } from 'vitest';
import { AI_CHAT_PANEL_DEFAULT_WIDTH } from '@/lib/constants';

vi.hoisted(() => {
  const values = new Map<string, string>();
  const storage = {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
  };
  Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true });
  return storage;
});

vi.mock('@/hooks/use-connections', () => ({
  useConnections: () => ({ data: [] }),
}));

// Stand-in for the real panel, which needs the Wails bindings and a query
// client; these tests only cover how MainLayout loads it.
vi.mock('@/components/ai-chat-panel', () => ({
  AIChatPanel: ({ connectionId }: { connectionId: string }) => <aside data-panel="ai-chat">{connectionId}</aside>,
}));

const CONNECTION_ID = 'conn-1';
const PANEL_WIDTH_STYLE = `width:${AI_CHAT_PANEL_DEFAULT_WIDTH}px`;

// The panel is behind React.lazy, so each test imports a fresh module graph:
// otherwise a panel resolved by one test would hide the loading state in the
// next. The store comes from the same graph so MainLayout sees its state.
async function loadLayout(panelConnectionId: string | null) {
  vi.resetModules();
  const [{ MainLayout }, store] = await Promise.all([import('./workspace-screen'), import('@/store')]);
  if (panelConnectionId) store.openAiChatPanel(panelConnectionId);
  return MainLayout;
}

describe('MainLayout AI chat panel', () => {
  it('renders neither the panel nor its placeholder when the panel is closed', async () => {
    const MainLayout = await loadLayout(null);
    const html = renderToStaticMarkup(<MainLayout />);

    expect(html).not.toContain('data-panel="ai-chat"');
    expect(html).not.toContain(PANEL_WIDTH_STYLE);
  });

  it('holds the panel width with a placeholder while the panel chunk loads', async () => {
    const MainLayout = await loadLayout(CONNECTION_ID);
    const html = renderToStaticMarkup(<MainLayout />);

    expect(html).toContain(PANEL_WIDTH_STYLE);
    expect(html).toContain('animate-spin');
    expect(html).not.toContain('data-panel="ai-chat"');
  });

  it('renders the panel for the open connection once its chunk has loaded', async () => {
    const MainLayout = await loadLayout(CONNECTION_ID);
    // prerender waits for every Suspense boundary to settle.
    const { prelude } = await prerender(<MainLayout />);
    const html = await new Response(prelude).text();

    expect(html).toContain(`<aside data-panel="ai-chat">${CONNECTION_ID}</aside>`);
    expect(html).not.toContain('animate-spin');
  });
});
