import { useCallback, useEffect, useRef, useState } from 'react';
import { useForm, type Resolver } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { toastError, toastSuccess } from '@/lib/toast';
import {
  CreateConnectionProfileSchema,
  editConnectionProfileSchema,
  isPasswordRequired,
  safeErrorMessage,
  type CreateConnectionProfileInput,
  type UpdateConnectionProfileInput,
  type ConnectionProfile,
  type DbKind,
} from '@kamehadb/shared';
import { KIND, ALL_KINDS, PROTOCOL_ALIASES, DEFAULT_PORTS, isFileDatabaseKind, isSqlKind } from '@/lib/kinds';
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Switch } from '@/components/ui/switch';

import { useCreateConnection, useTestConnection, useUpdateConnection } from '@/hooks/use-connections';
import { Plus } from 'lucide-react';
import { AUTO_TEST_DEBOUNCE_MS } from '@/lib/constants';
import { appendFrontendLog } from '@/lib/app-logs';
import {
  DatabaseTypeGrid,
  BadgeColorPicker,
  ConnectionDetailsSection,
  DialogActions,
} from '@/components/connection-dialog-fields';

function parseConnectionUrl(url: string): Partial<CreateConnectionProfileInput> | null {
  try {
    const parsed = new URL(url);
    const protocol = parsed.protocol.replace(':', '');

    // Map URL protocol to DbKind via PROTOCOL_ALIASES, then fall back to direct KIND match
    const kind: DbKind | null =
      PROTOCOL_ALIASES[protocol] ?? ((ALL_KINDS as readonly string[]).includes(protocol) ? (protocol as DbKind) : null);

    if (!kind) return null;

    const result: Partial<CreateConnectionProfileInput> = {
      kind,
      host: parsed.hostname || undefined,
      port: parsed.port ? Number(parsed.port) : undefined,
      username: parsed.username || undefined,
      password: parsed.password || undefined,
    };

    if (isFileDatabaseKind(kind)) {
      result.filePath = parsed.pathname || undefined;
      result.host = undefined;
      result.port = undefined;
    } else {
      const db = parsed.pathname.replace(/^\//, '');
      result.database = db || undefined;
    }

    return result;
  } catch {
    return null;
  }
}

export const PASSWORD_REENTRY_MESSAGE = 'Re-enter the password when changing the host, port, username or database type';

/**
 * A saved password belongs to the server and account it was typed for, and
 * the backend refuses to reuse it once kind, host, port or username change.
 * The dialog asks for it before saving instead of showing that error after.
 * File databases and MongoDB never send the password field. (What / Why)
 */
export function needsPasswordReentry(
  saved: Pick<ConnectionProfile, 'hasPassword'>,
  values: Pick<CreateConnectionProfileInput, 'kind' | 'password'>,
  changes: UpdateConnectionProfileInput,
): boolean {
  const endpointMoved =
    changes.kind !== undefined ||
    changes.host !== undefined ||
    changes.port !== undefined ||
    changes.username !== undefined;
  return (
    endpointMoved &&
    saved.hasPassword &&
    !values.password &&
    !changes.clearPassword &&
    !isFileDatabaseKind(values.kind) &&
    values.kind !== KIND.MONGODB
  );
}

// Fields that change only how the connection is shown or used, not where or
// how it connects, so editing them keeps the last test result.
const TEST_NEUTRAL_FIELDS = new Set(['name', 'color', 'readOnly']);

/** Whether editing `field` makes the last connection test result stale. */
export function invalidatesConnectionTest(field: string | undefined): boolean {
  return field != null && !TEST_NEUTRAL_FIELDS.has(field);
}

type ConnectionDialogProps = {
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  editConnection?: ConnectionProfile | null;
};

export function ConnectionDialog({ open, onOpenChange, editConnection }: ConnectionDialogProps) {
  const isEditing = !!editConnection;
  const createConnection = useCreateConnection();
  const updateConnection = useUpdateConnection();
  const testConnection = useTestConnection();
  const { mutateAsync: runConnectionTest, reset: resetConnectionTest } = testConnection;
  const fileInputRef = useRef<HTMLInputElement>(null);
  const rootCAInputRef = useRef<HTMLInputElement>(null);
  const [passwordCleared, setPasswordCleared] = useState(false);
  // Clearing the saved password is not a form field, so the watcher below
  // misses it; it changes what the next test sends, so the old result goes.
  const handlePasswordClearedChange = useCallback(
    (cleared: boolean) => {
      setPasswordCleared(cleared);
      resetConnectionTest();
    },
    [resetConnectionTest],
  );

  const form = useForm<CreateConnectionProfileInput>({
    resolver: zodResolver(
      isEditing
        ? editConnectionProfileSchema({ hasConnectionString: editConnection.hasConnectionString })
        : CreateConnectionProfileSchema,
    ) as Resolver<CreateConnectionProfileInput>,
    mode: 'onChange',
    defaultValues: {
      name: editConnection?.name ?? '',
      kind: editConnection?.kind ?? KIND.POSTGRES,
      host: editConnection?.host ?? 'localhost',
      port: editConnection?.port ?? DEFAULT_PORTS[editConnection?.kind ?? KIND.POSTGRES],
      database: editConnection?.database ?? '',
      username: editConnection?.username ?? '',
      ssl: editConnection?.ssl ?? false,
      sslCaCert: editConnection?.sslCaCert ?? undefined,
      color: editConnection?.color ?? undefined,
      filePath: editConnection?.filePath ?? undefined,
      readOnly: editConnection?.readOnly ?? true,
    },
  });

  // Reset form when editConnection changes (e.g. opening edit dialog for a different connection)
  useEffect(() => {
    setPasswordCleared(false);
    if (editConnection) {
      form.reset({
        name: editConnection.name,
        kind: editConnection.kind,
        host: editConnection.host ?? 'localhost',
        port: editConnection.port ?? DEFAULT_PORTS[editConnection.kind],
        database: editConnection.database ?? '',
        username: editConnection.username ?? '',
        ssl: editConnection.ssl ?? false,
        sslCaCert: editConnection.sslCaCert ?? undefined,
        color: editConnection.color ?? undefined,
        filePath: editConnection.filePath ?? undefined,
        readOnly: editConnection.readOnly ?? true,
      });
    }
  }, [editConnection, form]);

  const kind = form.watch('kind') as DbKind;
  const selectedColor = form.watch('color');
  const readOnly = form.watch('readOnly') ?? true;
  const showReadOnly = isSqlKind(kind);

  // Keep feedback while the dialog is open, but don't reopen with an old result.
  useEffect(() => {
    if (open === false) resetConnectionTest();
  }, [open, resetConnectionTest]);

  // A result describes the values that were tested, so a "Connected" or an
  // error is cleared once the user edits a field that changes the connection.
  useEffect(() => {
    const sub = form.watch((_values, { name }) => {
      if (invalidatesConnectionTest(name)) resetConnectionTest();
    });
    return () => sub.unsubscribe();
  }, [form, resetConnectionTest]);

  // Auto-fill name and auto-test when SQLite file is selected
  const filePath = form.watch('filePath');
  useEffect(() => {
    if (open === false || kind !== KIND.SQLITE || !filePath) return;

    // Auto-fill name from filename if empty
    const name = form.getValues('name');
    if (!name) {
      const fileName =
        filePath
          .split(/[\\/]/)
          .pop()
          ?.replace(/\.[^.]+$/, '') || filePath;
      form.setValue('name', fileName);
    }

    // Auto-test connection
    const timer = setTimeout(async () => {
      try {
        await runConnectionTest({
          input: {
            kind: KIND.SQLITE,
            filePath,
            name: 'test',
          },
        });
      } catch {
        // The mutation exposes the error to the dialog.
      }
    }, AUTO_TEST_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [filePath, kind, form, open, runConnectionTest]);

  const handleUrlChange = useCallback(
    (value: string) => {
      if (!value.trim()) return;
      const parsed = parseConnectionUrl(value);
      if (!parsed) return;
      if (parsed.kind) form.setValue('kind', parsed.kind);
      if (parsed.host !== undefined) form.setValue('host', parsed.host);
      if (parsed.port !== undefined) {
        form.setValue('port', parsed.port);
      } else if (parsed.kind) {
        form.setValue('port', DEFAULT_PORTS[parsed.kind as DbKind]);
      }
      if (parsed.database !== undefined) form.setValue('database', parsed.database);
      if (parsed.username !== undefined) form.setValue('username', parsed.username);
      if (parsed.password !== undefined) form.setValue('password', parsed.password);
      if (parsed.filePath !== undefined) form.setValue('filePath', parsed.filePath);
    },
    [form],
  );

  async function handleTest() {
    const values = form.getValues();
    // Test what Save would keep: a cleared saved password is not used.
    const input =
      passwordCleared && !values.password && editConnection?.hasPassword ? { ...values, clearPassword: true } : values;
    try {
      const result = await runConnectionTest({ input, savedId: editConnection?.id });
      if (result.success) {
        toastSuccess('Connection successful!');
      }
    } catch (err) {
      const message = safeErrorMessage(err, 'Connection failed');
      void appendFrontendLog({
        level: 'error',
        scope: 'connection-dialog.test',
        message: `Test connection failed: ${message}`,
        stack: err instanceof Error ? err.stack : String(err),
        url: typeof window !== 'undefined' ? window.location.href : undefined,
      });
    }
  }

  async function handleSubmit(values: CreateConnectionProfileInput) {
    try {
      if (isEditing) {
        const updateValues: UpdateConnectionProfileInput = { name: values.name };
        if (values.kind !== editConnection.kind) updateValues.kind = values.kind;
        if (values.host !== (editConnection.host ?? 'localhost')) updateValues.host = values.host;
        if (values.port !== (editConnection.port ?? DEFAULT_PORTS[editConnection.kind]))
          updateValues.port = values.port;
        if (values.database !== (editConnection.database ?? '')) updateValues.database = values.database;
        if (values.username !== (editConnection.username ?? '')) updateValues.username = values.username;
        if (values.password) updateValues.password = values.password;
        else if (passwordCleared && editConnection.hasPassword && !isPasswordRequired(values.kind))
          updateValues.clearPassword = true;
        if (needsPasswordReentry(editConnection, values, updateValues)) {
          form.setError('password', { message: PASSWORD_REENTRY_MESSAGE });
          return;
        }
        if (values.ssl !== Boolean(editConnection.ssl)) updateValues.ssl = values.ssl;
        if (values.sslCaCert !== editConnection.sslCaCert) updateValues.sslCaCert = values.sslCaCert;
        if ((values.filePath || undefined) !== editConnection.filePath) updateValues.filePath = values.filePath;
        // The saved connection string never reaches the form, so only a
        // typed value replaces it; an empty field keeps the saved one.
        if (values.connectionString) updateValues.connectionString = values.connectionString;
        if (values.color !== editConnection.color) updateValues.color = values.color;
        if (values.readOnly !== (editConnection.readOnly ?? true)) updateValues.readOnly = values.readOnly;
        await updateConnection.mutateAsync({
          id: editConnection.id,
          input: updateValues,
        });
        toastSuccess('Connection updated!');
      } else {
        await createConnection.mutateAsync(values);
        toastSuccess('Connection created!');
      }
      onOpenChange?.(false);
      form.reset();
    } catch (err) {
      // Don't close on error - let user see the error
      const message = safeErrorMessage(err, 'Failed to save');
      toastError(message);
      void appendFrontendLog({
        level: 'error',
        scope: 'connection-dialog.submit',
        message: `Save connection failed: ${message}`,
        details: err instanceof Error ? err.stack : String(err),
        url: typeof window !== 'undefined' ? window.location.href : undefined,
      });
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {!isEditing && (
        <DialogTrigger
          render={
            <Button
              variant="ghost"
              size="icon"
              className="size-4 p-0 text-muted-foreground hover:text-foreground hover:bg-muted/50 rounded-sm"
              title="New connection"
            />
          }
        >
          <Plus className="size-3" />
        </DialogTrigger>
      )}
      <DialogContent className="sm:max-w-lg max-h-[85vh] overflow-hidden flex flex-col">
        <div className="shrink-0 pr-6">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold">{isEditing ? 'Edit' : 'New Connection'}</DialogTitle>
          </DialogHeader>
        </div>

        <div className="flex-1 overflow-y-auto min-h-0 px-1 pr-4 -mr-4">
          <form onSubmit={form.handleSubmit(handleSubmit)} className="space-y-5">
            {/* Name Field */}
            <div className="space-y-1.5">
              <Label htmlFor="name" className="text-xs font-medium text-muted-foreground uppercase tracking-wide">
                Connection Name
              </Label>
              <Input id="name" {...form.register('name')} placeholder="My Database" />
            </div>

            <DatabaseTypeGrid form={form} kind={kind} />
            <BadgeColorPicker form={form} selectedColor={selectedColor} />
            <ConnectionDetailsSection
              form={form}
              kind={kind}
              onUrlChange={handleUrlChange}
              fileInputRef={fileInputRef}
              rootCAInputRef={rootCAInputRef}
              hasSavedPassword={editConnection?.hasPassword}
              hasSavedConnectionString={editConnection?.hasConnectionString}
              passwordCleared={passwordCleared}
              onPasswordClearedChange={handlePasswordClearedChange}
              isEditing={isEditing}
            />

            {showReadOnly && (
              <div className="flex items-start justify-between gap-4 rounded-lg border border-border/60 p-3">
                <div className="space-y-1">
                  <Label
                    htmlFor="read-only"
                    className="text-xs font-medium text-muted-foreground uppercase tracking-wide"
                  >
                    Read-only
                  </Label>
                  <p className="text-xs text-muted-foreground">
                    When off, SQL statements run from the GUI, the psql terminal and restores can modify this database.
                    MCP stays read-only.
                  </p>
                </div>
                <Switch
                  id="read-only"
                  checked={readOnly}
                  onCheckedChange={(checked) => form.setValue('readOnly', checked, { shouldDirty: true })}
                />
              </div>
            )}

            <DialogActions
              isEditing={isEditing}
              isTesting={testConnection.isPending}
              testResult={testConnection.data}
              testError={testConnection.error}
              isSaving={createConnection.isPending || updateConnection.isPending}
              onCancel={() => onOpenChange?.(false)}
              onTest={handleTest}
            />
          </form>
        </div>
      </DialogContent>
    </Dialog>
  );
}
