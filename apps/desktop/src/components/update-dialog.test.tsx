import { renderToStaticMarkup } from 'react-dom/server';
import { prerender } from 'react-dom/static';
import { describe, expect, it, vi } from 'vitest';

const RELEASE_BODY = '## Fixes\n\n| Engine | Status |\n| - | - |\n| Postgres | ok |\n\n~~old note~~';

// The markdown renderer is behind React.lazy, so each test imports a fresh copy
// of the module: otherwise a lazy component resolved by one test would make the
// loading state impossible to observe in the next.
async function loadReleaseNotes() {
  vi.resetModules();
  const { ReleaseNotes } = await import('./update-dialog');
  return ReleaseNotes;
}

// prerender waits for every Suspense boundary, so its output is what the dialog
// shows once the lazy markdown chunk has loaded.
async function renderSettled(element: React.ReactElement): Promise<string> {
  const { prelude } = await prerender(element);
  return new Response(prelude).text();
}

describe('ReleaseNotes', () => {
  it('shows the raw release notes while the markdown renderer loads', async () => {
    const ReleaseNotes = await loadReleaseNotes();
    const html = renderToStaticMarkup(<ReleaseNotes body={RELEASE_BODY} />);

    expect(html).toContain('whitespace-pre-wrap');
    expect(html).toContain('~~old note~~');
    expect(html).not.toContain('<table>');
  });

  it('renders GitHub-flavoured markdown once the renderer has loaded', async () => {
    const ReleaseNotes = await loadReleaseNotes();
    const html = await renderSettled(<ReleaseNotes body={RELEASE_BODY} />);

    expect(html).toContain('<h2>Fixes</h2>');
    expect(html).toContain('<table>');
    expect(html).toContain('<td>Postgres</td>');
    expect(html).toContain('<del>old note</del>');
    expect(html).not.toContain('whitespace-pre-wrap');
  });

  it('shows a placeholder when the release has no notes', async () => {
    const ReleaseNotes = await loadReleaseNotes();
    const html = renderToStaticMarkup(<ReleaseNotes body="" />);

    expect(html).toContain('No release notes provided for this version.');
  });
});
