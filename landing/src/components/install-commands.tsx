'use client';

import { Check, Copy } from 'lucide-react';
import { useCallback, useRef, useState } from 'react';
import { INSTALL_COMMANDS } from '@/lib/links';

// How long the "Copied" label stays before the button reverts.
const COPIED_RESET_MS = 2000;

type InstallTarget = keyof typeof INSTALL_COMMANDS;

const TARGETS: { target: InstallTarget; label: string }[] = [
  // install.sh has macOS builds for both chips but Linux builds for x86_64 only.
  { target: 'unix', label: 'macOS · Linux x86_64' },
  { target: 'windows', label: 'Windows (PowerShell)' },
];

// One-line installer commands with a copy button each. The installer checks the
// release's sha256 and, because curl does not quarantine the download, the macOS
// app opens without a Gatekeeper prompt, so this is shown ahead of the DMG link.
export function InstallCommands() {
  const [copied, setCopied] = useState<InstallTarget | null>(null);
  // One shared timer, restarted on every copy, so the label lasts a full
  // COPIED_RESET_MS after the latest click instead of the first one.
  const resetTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const copy = useCallback(async (target: InstallTarget) => {
    try {
      await navigator.clipboard.writeText(INSTALL_COMMANDS[target]);
      setCopied(target);
      if (resetTimer.current) clearTimeout(resetTimer.current);
      resetTimer.current = setTimeout(() => setCopied(null), COPIED_RESET_MS);
    } catch {}
  }, []);

  return (
    <div className="space-y-3">
      {TARGETS.map(({ target, label }) => (
        <div key={target} className="rounded-xl border border-[#27273a] bg-[#0d0d14] p-3">
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="font-mono text-xs text-slate-400">{label}</span>
            <button
              type="button"
              onClick={() => copy(target)}
              // The label carries the copied state too, since it overrides the visible text.
              aria-label={`${copied === target ? 'Copied' : 'Copy'} the ${label} install command`}
              className="flex items-center gap-1 rounded bg-amber-500/10 px-2 py-1 text-[11px] font-medium text-amber-400 transition-colors hover:bg-amber-500/20"
            >
              {copied === target ? <Check className="size-3" /> : <Copy className="size-3" />}
              {copied === target ? 'Copied' : 'Copy'}
            </button>
          </div>
          <code className="block overflow-x-auto whitespace-nowrap font-mono text-sm text-emerald-400">
            {INSTALL_COMMANDS[target]}
          </code>
        </div>
      ))}
    </div>
  );
}
