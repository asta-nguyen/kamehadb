import { useEffect, useRef, useCallback, useState } from 'react';
import { safeErrorMessage } from '@kamehadb/shared';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { useConnections } from '@/hooks/use-connections';
import { api } from '@/lib/api';
import { updateTabShellSessionId } from '@/store';
import type { WorkspaceTab } from '@/lib/types';
import '@xterm/xterm/css/xterm.css';

interface MongoShellProps {
  tab: Extract<WorkspaceTab, { type: 'mongo-shell' }>;
  connectionId: string;
}

export function MongoShell({ tab, connectionId }: MongoShellProps) {
  const terminalRef = useRef<HTMLDivElement>(null);
  const sessionIdRef = useRef<string | null>(tab.sessionId ?? null);

  const { data: connections, isLoading, isError } = useConnections();
  const profile = connections?.find((c) => c.id === connectionId);
  const hasProfile = Boolean(profile);
  // Only the saved-flag reaches the webview; Go starts the shell by profile ID.
  const hasConnectionString = Boolean(profile?.hasConnectionString);
  // A saved edit changes updatedAt. A live shell and its terminal are left
  // alone; a shell that has exited starts again with the new details.
  const profileRevision = profile?.updatedAt;
  const [restartKey, setRestartKey] = useState(0);
  const seenRevisionRef = useRef(profileRevision);
  useEffect(() => {
    if (seenRevisionRef.current === profileRevision) return;
    const first = seenRevisionRef.current === undefined;
    seenRevisionRef.current = profileRevision;
    if (first) return;
    let cancelled = false;
    const sid = sessionIdRef.current;
    (sid ? api.pingMongoShell(sid).catch(() => false) : Promise.resolve(false)).then((alive) => {
      if (!cancelled && !alive) setRestartKey((k) => k + 1);
    });
    return () => {
      cancelled = true;
    };
  }, [profileRevision]);

  // Forward keystrokes to the running shell session.
  const handleData = useCallback((data: string) => {
    const sid = sessionIdRef.current;
    if (sid) {
      api.writeMongoShell(sid, data).catch(() => {});
    }
  }, []);

  // Forward terminal resize to the PTY backend.
  const handleResize = useCallback((_cols: number, _rows: number) => {
    const sid = sessionIdRef.current;
    if (sid) {
      api.resizeMongoShell(sid, _cols, _rows).catch(() => {});
    }
  }, []);

  // Combined effect: create xterm.js terminal AND start/reconnect the
  // mongosh shell in one shot.  Having a single effect (not two separate
  // ones) is critical because React StrictMode double-invokes effects:
  // a second effect guarded by `startedRef` would skip starting the
  // shell for the second (live) terminal, leaving a ghost "Starting
  // mongosh..." screen.
  useEffect(() => {
    const terminalContainer = terminalRef.current;
    if (!terminalContainer) return;

    // Do not show an error terminal while connections are still loading. (Why)
    if (isLoading) return;

    if (isError || !hasProfile) {
      const term = new Terminal({
        cursorBlink: false,
        fontSize: 13,
        fontFamily: "'JetBrains Mono', 'Fira Code', 'Cascadia Code', 'Consolas', monospace",
        cols: 80,
        rows: 24,
      });
      term.open(terminalContainer);
      term.writeln('\r\n\x1b[31mError: Connection profile not found.\x1b[0m\r\n');
      return () => {
        term.dispose();
      };
    }

    if (!hasConnectionString) {
      const term = new Terminal({
        cursorBlink: false,
        fontSize: 13,
        fontFamily: "'JetBrains Mono', 'Fira Code', 'Cascadia Code', 'Consolas', monospace",
        cols: 80,
        rows: 24,
      });
      term.open(terminalContainer);
      term.writeln(
        '\r\n\x1b[31mError: Connection string is unavailable. The stored secret could not be decrypted.\x1b[0m\r\n',
      );
      return () => {
        term.dispose();
      };
    }

    // ---- xterm.js terminal setup ----
    const term = new Terminal({
      cursorBlink: true,
      cursorStyle: 'block',
      fontSize: 13,
      fontFamily: "'JetBrains Mono', 'Fira Code', 'Cascadia Code', 'Consolas', monospace",
      allowProposedApi: true,
      cols: 80,
      rows: 24,
    });

    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(terminalContainer);
    fitAddon.fit();

    term.onData(handleData);
    term.onResize(({ cols, rows }) => handleResize(cols, rows));

    const resizeObserver = new ResizeObserver(() => {
      try {
        fitAddon.fit();
      } catch {
        /* teardown */
      }
    });
    resizeObserver.observe(terminalContainer);

    term.write('\x1b[32mStarting mongosh\x1b[0m...\r\n');

    // ---- Shell start / reconnect ----
    const abort = new AbortController();

    // Keep the ref in sync with the current tab's sessionId so handleData
    // and handleResize always route I/O to the right session.
    sessionIdRef.current = tab.sessionId ?? null;

    (async () => {
      try {
        let sessionId = sessionIdRef.current;

        // Verify an existing session is still alive before reusing it.
        if (sessionId) {
          const alive = await api.pingMongoShell(sessionId).catch(() => false);
          if (!alive) sessionId = null;
        }

        if (abort.signal.aborted) return;

        // Spawn a fresh mongosh process if no viable session exists.
        if (!sessionId) {
          const result = await api.startMongoShell(connectionId, term.cols, term.rows);
          // If this effect was torn down while the shell started, stop the
          // PTY so it doesn't leak, and leave the tab's session alone: a
          // newer run may already have stored its own.
          if (abort.signal.aborted) {
            api.stopMongoShell(result.sessionId).catch(() => {});
            return;
          }
          sessionId = result.sessionId;
          updateTabShellSessionId(tab.id, sessionId);
        }
        sessionIdRef.current = sessionId;

        // Warn if no PTY output arrives within 15 seconds.
        const outputTimeout = setTimeout(() => {
          term.write(
            '\r\n\x1b[33m[No output from mongosh for 15s. Check that mongosh is installed and the connection details are correct.]\x1b[0m\r\n',
          );
        }, 15000);

        // Subscribe to PTY output over the terminal event channel, then
        // attach to flush anything buffered before we connected.
        const unsubscribe = api.onTerminalOutput(sessionId, (payload) => {
          if (payload.type === 'output') {
            clearTimeout(outputTimeout);
            term.write(payload.data ?? '');
          } else if (payload.type === 'exit') {
            clearTimeout(outputTimeout);
            term.write(`\r\n\x1b[31m[mongosh exited (code: ${payload.code ?? '?'})]\x1b[0m\r\n`);
            unsubscribe();
          }
        });
        const buffered = await api.attachMongoShell(sessionId).catch(() => '');
        if (buffered) term.write(buffered);

        // On cleanup (StrictMode unmount / dependency change): unsubscribe
        // and clear the no-output timer so re-mount starts fresh.
        abort.signal.addEventListener(
          'abort',
          () => {
            clearTimeout(outputTimeout);
            unsubscribe();
          },
          { once: true },
        );
      } catch (err) {
        if (!abort.signal.aborted) {
          term.write(`\r\n\x1b[31mFailed to start mongosh: ${safeErrorMessage(err, String(err))}\x1b[0m\r\n`);
        }
      }
    })();

    return () => {
      // Tear down everything — StrictMode double-invoke means this runs
      // once (disposing the first instance) before the second mount's
      // effect fires with a clean slate.
      abort.abort();
      resizeObserver.disconnect();
      term.dispose();
    };
  }, [isLoading, isError, hasProfile, hasConnectionString, restartKey, connectionId, tab.id, handleData, handleResize]);

  return (
    <div className="h-full w-full overflow-hidden bg-black">
      <div ref={terminalRef} className="h-full w-full" />
    </div>
  );
}
