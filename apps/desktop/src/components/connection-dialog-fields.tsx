import type { UseFormReturn } from 'react-hook-form';
import {
  type CreateConnectionProfileInput,
  type DbKind,
  type TestConnectionResult,
  isPasswordRequired,
  isUsernameRequired,
  safeErrorMessage,
} from '@kamehadb/shared';
import { KIND, DEFAULT_PORTS, isFileDatabaseKind } from '@/lib/kinds';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { Check, Copy, Plus, FolderOpen } from 'lucide-react';
import { Spinner } from '@/components/ui/spinner';
import { DbIcon } from '@/components/db-icon';
import { KIND_LABELS, KINDS, PRESET_COLORS, SSL_KINDS } from '@/lib/constants';
import { toastError, toastSuccess } from '@/lib/toast';

// Keep file-selected PEM in the same field used by manual entry and save payloads.
export function loadRootCACertificateFile(
  file: Pick<File, 'text'>,
  form: UseFormReturn<CreateConnectionProfileInput>,
): Promise<void> {
  return file.text().then((contents) => {
    form.clearErrors('sslCaCert');
    form.setValue('sslCaCert', contents, { shouldDirty: true });
  });
}

const KIND_ACCENTS: Partial<Record<DbKind, { border: string; bg: string; icon: string; ring: string }>> = {
  [KIND.POSTGRES]: {
    border: 'hover:border-primary/50',
    bg: 'data-[selected=true]:bg-primary/10',
    icon: 'text-primary',
    ring: 'data-[selected=true]:ring-primary/20',
  },
  [KIND.SQLITE]: {
    border: 'hover:border-muted-foreground/50',
    bg: 'data-[selected=true]:bg-muted/50',
    icon: 'text-muted-foreground',
    ring: 'data-[selected=true]:ring-muted-foreground/20',
  },
  [KIND.MYSQL]: {
    border: 'hover:border-secondary/50',
    bg: 'data-[selected=true]:bg-secondary/50',
    icon: 'text-secondary-foreground',
    ring: 'data-[selected=true]:ring-secondary/20',
  },
  [KIND.REDIS]: {
    border: 'hover:border-destructive/50',
    bg: 'data-[selected=true]:bg-destructive/10',
    icon: 'text-destructive',
    ring: 'data-[selected=true]:ring-destructive/20',
  },
  [KIND.MONGODB]: {
    border: 'hover:border-accent/50',
    bg: 'data-[selected=true]:bg-accent/50',
    icon: 'text-accent-foreground',
    ring: 'data-[selected=true]:ring-accent-foreground/20',
  },
  [KIND.SQLSERVER]: {
    border: 'hover:border-blue-500/50',
    bg: 'data-[selected=true]:bg-blue-500/10',
    icon: 'text-blue-500',
    ring: 'data-[selected=true]:ring-blue-500/20',
  },
  [KIND.ORACLE]: {
    border: 'hover:border-red-500/50',
    bg: 'data-[selected=true]:bg-red-500/10',
    icon: 'text-red-500',
    ring: 'data-[selected=true]:ring-red-500/20',
  },
  [KIND.CLICKHOUSE]: {
    border: 'hover:border-yellow-500/50',
    bg: 'data-[selected=true]:bg-yellow-500/10',
    icon: 'text-yellow-500',
    ring: 'data-[selected=true]:ring-yellow-500/20',
  },
  [KIND.MARIADB]: {
    border: 'hover:border-cyan-500/50',
    bg: 'data-[selected=true]:bg-cyan-500/10',
    icon: 'text-cyan-500',
    ring: 'data-[selected=true]:ring-cyan-500/20',
  },
  [KIND.DUCKDB]: {
    border: 'hover:border-emerald-500/50',
    bg: 'data-[selected=true]:bg-emerald-500/10',
    icon: 'text-emerald-500',
    ring: 'data-[selected=true]:ring-emerald-500/20',
  },
};

function selectKind(form: UseFormReturn<CreateConnectionProfileInput>, dbKind: DbKind) {
  form.setValue('kind', dbKind);
  if (dbKind === KIND.SQLITE || dbKind === KIND.MONGODB || dbKind === KIND.DUCKDB) {
    form.setValue('host', undefined);
    form.setValue('port', undefined);
    form.setValue('database', undefined);
    form.setValue('username', undefined);
    form.setValue('password', undefined);
  } else {
    form.setValue('filePath', undefined);
    if (!form.getValues('host')) form.setValue('host', 'localhost');
    form.setValue('port', DEFAULT_PORTS[dbKind]);
  }
}

export function DatabaseTypeGrid({ form, kind }: { form: UseFormReturn<CreateConnectionProfileInput>; kind: DbKind }) {
  return (
    <div className="space-y-2">
      <Label className="text-xs font-medium text-muted-foreground uppercase tracking-wide">Database Type</Label>
      <div className="grid grid-cols-3 gap-2">
        {KINDS.map((dbKind) => {
          const selected = kind === dbKind;
          const accent = KIND_ACCENTS[dbKind]!;
          return (
            <Button
              key={dbKind}
              type="button"
              data-selected={selected}
              onClick={() => selectKind(form, dbKind)}
              // Inline style ensures `position: relative` is always applied
              // regardless of how cn()/tailwind-merge resolves the className
              // with base-ui ButtonPrimitive's own classes.
              style={{ position: 'relative' }}
              className={`
                group flex flex-col items-center justify-center gap-1.5
                rounded-lg border bg-card p-3 h-auto transition-all duration-200
                hover:shadow-sm active:scale-[0.98]
                ${accent.border} ${accent.bg} ${accent.ring}
                data-[selected=true]:border-2 data-[selected=true]:shadow-sm
                data-[selected=true]:ring-2
                data-[selected=false]:border-border/50
              `}
            >
              {selected && (
                <div className="absolute -top-1 -right-1 size-4 rounded-full bg-background border flex items-center justify-center">
                  <Check className={`size-2.5 ${accent.icon}`} strokeWidth={3} />
                </div>
              )}
              <DbIcon
                kind={dbKind}
                className={`size-5 transition-colors ${selected ? accent.icon : 'text-muted-foreground group-hover:text-foreground'}`}
              />
              <span
                className={`text-xs font-medium transition-colors ${selected ? 'text-foreground' : 'text-muted-foreground group-hover:text-foreground/80'}`}
              >
                {KIND_LABELS[dbKind]}
              </span>
            </Button>
          );
        })}
      </div>
    </div>
  );
}

export function BadgeColorPicker({
  form,
  selectedColor,
}: {
  form: UseFormReturn<CreateConnectionProfileInput>;
  selectedColor?: string;
}) {
  return (
    <div className="space-y-2">
      <Label className="text-xs font-medium text-muted-foreground uppercase tracking-wide">Badge Color</Label>
      <div className="flex items-center gap-2 flex-wrap">
        {PRESET_COLORS.map(({ hex, name }) => {
          const isSelected = selectedColor === hex;
          return (
            <Button
              key={hex}
              type="button"
              variant="ghost"
              size="icon"
              onClick={() => form.setValue('color', isSelected ? undefined : hex)}
              className={`rounded-full transition-all duration-200 hover:scale-110 active:scale-95 ${isSelected ? 'ring-2 ring-offset-2 ring-offset-background' : ''}`}
              // Inline position:relative is required so the absolutely-positioned Check icon
              // (absolute inset-0 m-auto) centers inside THIS button rather than escaping
              // to the nearest positioned ancestor (DialogContent).
              style={{
                position: 'relative',
                backgroundColor: hex,
                ['--tw-ring-color' as string]: hex,
              }}
              title={name}
            >
              {isSelected && <Check className="absolute inset-0 m-auto size-3.5 text-white" strokeWidth={3} />}
            </Button>
          );
        })}
        {/* eslint-disable-next-line local/no-restricted-syntax -- custom color picker, no shadcn equivalent */}
        <label
          className={`
            relative w-7 h-7 rounded-full cursor-pointer transition-all duration-200
            hover:scale-110 active:scale-95 border border-dashed border-border
            ${selectedColor && !PRESET_COLORS.some((p) => p.hex === selectedColor) ? 'ring-2 ring-offset-2 ring-offset-background' : ''}
          `}
          style={{ ['--tw-ring-color' as string]: selectedColor ?? '' }}
          title="Custom color"
        >
          {/* eslint-disable-next-line local/no-restricted-syntax -- native color input, no shadcn equivalent */}
          <input
            type="color"
            value={selectedColor && !PRESET_COLORS.some((p) => p.hex === selectedColor) ? selectedColor : '#3b82f6'}
            onChange={(e) => form.setValue('color', e.target.value)}
            className="absolute inset-0 w-full h-full opacity-0 cursor-pointer"
          />
          {selectedColor && !PRESET_COLORS.some((p) => p.hex === selectedColor) ? (
            <span className="absolute inset-0 rounded-full" style={{ backgroundColor: selectedColor }} />
          ) : (
            <Plus className="absolute inset-0 m-auto size-3.5 text-muted-foreground" strokeWidth={2} />
          )}
        </label>
        {selectedColor && (
          <Button type="button" variant="outline" size="sm" onClick={() => form.setValue('color', undefined)}>
            Clear
          </Button>
        )}
      </div>
    </div>
  );
}

const SAVED_SECRET_PLACEHOLDER = 'Saved, leave empty to keep';

export function ConnectionDetailsSection({
  form,
  kind,
  onUrlChange,
  fileInputRef,
  rootCAInputRef,
  isEditing,
  hasSavedPassword = false,
  hasSavedConnectionString = false,
  passwordCleared = false,
  onPasswordClearedChange,
}: {
  form: UseFormReturn<CreateConnectionProfileInput>;
  kind: DbKind;
  onUrlChange: (value: string) => void;
  fileInputRef: React.RefObject<HTMLInputElement | null>;
  rootCAInputRef: React.RefObject<HTMLInputElement | null>;
  isEditing: boolean;
  /** Saved secrets are never sent to the form; an empty field keeps them. */
  hasSavedPassword?: boolean;
  hasSavedConnectionString?: boolean;
  /** The saved password will be removed on save (only for kinds where it is optional). */
  passwordCleared?: boolean;
  onPasswordClearedChange?: (cleared: boolean) => void;
}) {
  // An empty password field keeps the saved password, so removing it needs
  // its own control. Kinds that require a password cannot drop it. (Why)
  const canClearPassword = isEditing && hasSavedPassword && !isPasswordRequired(kind) && !!onPasswordClearedChange;
  const showSavedPlaceholder = isEditing && hasSavedPassword && !(canClearPassword && passwordCleared);
  const passwordError = form.formState.errors.password?.message;
  const sslEnabled = form.watch('ssl') ?? false;
  const rootCAField = form.register('sslCaCert');

  return (
    <div className="space-y-3">
      <div className="h-px bg-border/50" />

      {!isFileDatabaseKind(kind) && kind !== KIND.MONGODB && (
        <div className="space-y-1.5">
          <Label className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
            Connection URL <span className="font-normal normal-case">(auto-fill fields)</span>
          </Label>
          <Input
            placeholder={`${kind}://user:pass@host:${DEFAULT_PORTS[kind]}/database`}
            onChange={(e) => onUrlChange(e.target.value)}
            className="font-mono text-xs"
          />
        </div>
      )}

      {kind === KIND.MONGODB ? (
        <div className="space-y-1.5">
          <Label
            htmlFor="connectionString"
            className="text-xs font-medium text-muted-foreground uppercase tracking-wide"
          >
            Connection String {!hasSavedConnectionString && <span className="text-destructive">*</span>}
          </Label>
          <Input
            id="connectionString"
            {...form.register('connectionString')}
            placeholder={hasSavedConnectionString ? SAVED_SECRET_PLACEHOLDER : 'mongodb://localhost:27017'}
            className="font-mono text-xs"
          />
        </div>
      ) : kind === KIND.SQLITE || kind === KIND.DUCKDB ? (
        <div className="space-y-1.5">
          <Label htmlFor="filePath" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
            Database File <span className="text-destructive">*</span>
          </Label>
          <div className="flex gap-2">
            <Input
              id="filePath"
              {...form.register('filePath')}
              placeholder="/path/to/database.sqlite"
              className="font-mono text-xs"
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => fileInputRef.current?.click()}
              className="gap-1.5 shrink-0"
            >
              <FolderOpen className="size-3.5" />
              Browse
            </Button>
            <Input
              ref={fileInputRef}
              type="file"
              accept=".db,.sqlite,.sqlite3,.sqlite2,.duckdb,*"
              className="hidden"
              onChange={(e) => {
                const file = e.target.files?.[0];
                if (file) {
                  // In Tauri, File has a path property
                  const path = (file as { path?: string }).path || file.name;
                  form.setValue('filePath', path);
                }
                e.target.value = '';
              }}
            />
          </div>
        </div>
      ) : (
        <>
          <div className="grid grid-cols-[1fr_auto] gap-2">
            <div className="space-y-1.5">
              <Label htmlFor="host" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Host
              </Label>
              <Input id="host" {...form.register('host')} placeholder="localhost" />
            </div>
            <div className="space-y-1.5 w-24">
              <Label htmlFor="port" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Port
              </Label>
              <Input
                id="port"
                type="number"
                {...form.register('port', { valueAsNumber: true })}
                className="[appearance:textfield] [&::-webkit-outer-spin-button]:appearance-none [&::-webkit-inner-spin-button]:appearance-none"
              />
            </div>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="database" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
              Database
            </Label>
            <Input id="database" {...form.register('database')} placeholder="mydb" />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div className="space-y-1.5">
              <Label htmlFor="username" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Username {isUsernameRequired(kind) && <span className="text-destructive">*</span>}
              </Label>
              <Input
                id="username"
                {...form.register('username')}
                placeholder={kind === KIND.POSTGRES ? 'postgres' : 'root'}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="password" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Password{' '}
                {isPasswordRequired(kind) && !(isEditing && hasSavedPassword) && (
                  <span className="text-destructive">*</span>
                )}
              </Label>
              <Input
                id="password"
                type="password"
                aria-invalid={passwordError ? true : undefined}
                onChange={(e) => {
                  form.clearErrors('password');
                  form.setValue('password', e.target.value);
                }}
                placeholder={showSavedPlaceholder ? SAVED_SECRET_PLACEHOLDER : ''}
              />
              {passwordError && <p className="text-xs text-destructive">{passwordError}</p>}
              {canClearPassword && (
                <Button
                  type="button"
                  variant="link"
                  size="sm"
                  className="h-auto p-0 text-xs"
                  onClick={() => onPasswordClearedChange(!passwordCleared)}
                >
                  {passwordCleared ? 'Keep saved password' : 'Clear saved password'}
                </Button>
              )}
            </div>
          </div>
          {SSL_KINDS.includes(kind) && (
            <Label className="flex items-center gap-2 cursor-pointer select-none">
              {/* eslint-disable-next-line local/no-restricted-syntax -- native checkbox, no shadcn equivalent */}
              <input
                type="checkbox"
                checked={sslEnabled}
                onChange={(e) => form.setValue('ssl', e.target.checked)}
                className="size-4 rounded border-border"
              />
              <span className="text-xs font-medium text-muted-foreground">Use SSL</span>
            </Label>
          )}
          {SSL_KINDS.includes(kind) && sslEnabled && (
            <div className="space-y-1.5">
              <Label htmlFor="sslCaCert" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Root CA PEM
              </Label>
              <Textarea
                id="sslCaCert"
                rows={5}
                {...rootCAField}
                defaultValue={form.getValues('sslCaCert') ?? ''}
                onChange={(e) => {
                  form.clearErrors('sslCaCert');
                  void rootCAField.onChange(e);
                }}
                placeholder="-----BEGIN CERTIFICATE-----"
                className="font-mono text-xs"
              />
              {form.formState.errors.sslCaCert?.message && (
                <p className="text-xs text-destructive" role="alert">
                  {form.formState.errors.sslCaCert.message}
                </p>
              )}
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => rootCAInputRef.current?.click()}
                  className="gap-1.5"
                >
                  <FolderOpen className="size-3.5" />
                  Browse PEM
                </Button>
                <Input
                  ref={rootCAInputRef}
                  type="file"
                  accept=".pem,.crt,.cer"
                  aria-label="Root CA PEM file"
                  className="hidden"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    if (file) {
                      void loadRootCACertificateFile(file, form).catch(() => {
                        form.setError('sslCaCert', {
                          type: 'manual',
                          message: 'Could not read the selected Root CA file.',
                        });
                      });
                    }
                    e.target.value = '';
                  }}
                />
                <span className="text-xs text-muted-foreground">Used to verify the server certificate.</span>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}

// Copy only app-written diagnostics: server and driver messages may contain a DSN or secrets.
function connectionTestHelp(message: string): string {
  if (/certificate|root ca|\btls\b|\bssl\b|x509/i.test(message)) {
    return 'Check the SSL settings and the server certificate or Root CA.';
  }
  if (/authentication|access denied|wrongpass|noauth|password|username|login failed/i.test(message)) {
    return 'Check the username, password, and account permissions.';
  }
  if (/connection refused|timed? ?out|deadline exceeded|no such host|host not found|unreachable/i.test(message)) {
    return 'Check the hostname, port, and whether the server is reachable.';
  }
  return 'Review the connection settings and try again.';
}

export function DialogActions({
  isEditing,
  isTesting,
  testResult,
  testError,
  isSaving,
  onCancel,
  onTest,
}: {
  isEditing: boolean;
  isTesting: boolean;
  testResult?: TestConnectionResult;
  testError?: unknown;
  isSaving: boolean;
  onCancel: () => void;
  onTest: () => void;
}) {
  const failure =
    testError != null
      ? typeof testError === 'string'
        ? testError
        : safeErrorMessage(testError, 'Connection failed')
      : testResult?.success === false
        ? testResult.message || 'Connection failed'
        : null;
  const help = failure ? connectionTestHelp(failure) : null;

  return (
    <div className="space-y-2 pt-2 pb-1">
      {isTesting ? (
        <p role="status" className="text-xs text-muted-foreground">
          Testing connection...
        </p>
      ) : failure ? (
        <div className="space-y-1 rounded-lg border border-destructive/30 p-2 text-xs">
          <div role="alert" className="space-y-1">
            <p className="break-words text-destructive">{failure}</p>
            <p className="text-muted-foreground">{help}</p>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(`Connection test failed. ${help}`);
                toastSuccess('Connection help copied');
              } catch {
                toastError('Failed to copy connection help');
              }
            }}
          >
            <Copy className="size-3" />
            Copy safe details
          </Button>
        </div>
      ) : testResult?.success ? (
        <p role="status" className="text-xs text-primary">
          Connected ({testResult.serverVersion ?? 'ok'})
        </p>
      ) : null}
      <div className="flex items-center gap-3">
        <Button type="button" variant="outline" size="sm" onClick={onTest} disabled={isTesting}>
          Test Connection
        </Button>
        <div className="flex-1" />
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
          Cancel
        </Button>
        <Button size="sm" type="submit" disabled={isSaving}>
          {isSaving ? <Spinner size="sm" className="size-3.5" /> : null}
          {isEditing ? 'Update' : 'Save'}
        </Button>
      </div>
    </div>
  );
}
