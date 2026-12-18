import { z } from 'zod';

// Database kind
export const KIND = {
  POSTGRES: 'postgres',
  SQLITE: 'sqlite',
  MYSQL: 'mysql',
  REDIS: 'redis',
  MONGODB: 'mongodb',
  SQLSERVER: 'sqlserver',
  ORACLE: 'oracle',
  CLICKHOUSE: 'clickhouse',
  MARIADB: 'mariadb',
  DUCKDB: 'duckdb',
} as const;

export type DbKind = (typeof KIND)[keyof typeof KIND];

/** URL protocol aliases that differ from KIND values. */
export const PROTOCOL_ALIASES: Record<string, DbKind> = {
  postgresql: KIND.POSTGRES,
  rediss: KIND.REDIS,
  'mongodb+srv': KIND.MONGODB,
  mssql: KIND.SQLSERVER,
};

export const ALL_KINDS: readonly DbKind[] = [
  KIND.POSTGRES,
  KIND.SQLITE,
  KIND.MYSQL,
  KIND.REDIS,
  KIND.MONGODB,
  KIND.SQLSERVER,
  KIND.ORACLE,
  KIND.CLICKHOUSE,
  KIND.MARIADB,
  KIND.DUCKDB,
];

export const SQL_KINDS: readonly DbKind[] = [
  KIND.POSTGRES,
  KIND.MYSQL,
  KIND.SQLITE,
  KIND.SQLSERVER,
  KIND.ORACLE,
  KIND.CLICKHOUSE,
  KIND.MARIADB,
  KIND.DUCKDB,
];

export const NOSQL_KINDS: readonly DbKind[] = [KIND.REDIS, KIND.MONGODB];

/** Engines the read-only MCP server can expose. Writes and unsupported engines stay out. */
export const MCP_SUPPORTED_KINDS: readonly DbKind[] = [
  KIND.POSTGRES,
  KIND.MYSQL,
  KIND.MARIADB,
  KIND.SQLITE,
  KIND.SQLSERVER,
  KIND.MONGODB,
];

/** MCP-supported network databases that can receive a managed read-only account. */
export const MCP_SERVER_KINDS = MCP_SUPPORTED_KINDS.filter((kind) => kind !== KIND.SQLITE);
export function isMcpServerKind(kind: string): kind is DbKind {
  return (MCP_SERVER_KINDS as readonly string[]).includes(kind);
}

/** SQL engines with managed MCP account provisioning. */
export const MCP_SQL_SERVER_KINDS = [KIND.POSTGRES, KIND.MYSQL, KIND.MARIADB, KIND.SQLSERVER] as const;

export function isMcpSupportedKind(kind: string): kind is DbKind {
  return (MCP_SUPPORTED_KINDS as readonly string[]).includes(kind);
}

export function isSqlKind(kind: string): kind is DbKind {
  return (SQL_KINDS as readonly string[]).includes(kind);
}

export function isNoSqlKind(kind: string): kind is DbKind {
  return (NOSQL_KINDS as readonly string[]).includes(kind);
}

export const FILE_DATABASE_KINDS = [KIND.SQLITE, KIND.DUCKDB] as const;
export type FileDatabaseKind = (typeof FILE_DATABASE_KINDS)[number];

export function isFileDatabaseKind(kind: DbKind): kind is FileDatabaseKind {
  return FILE_DATABASE_KINDS.some((candidate) => candidate === kind);
}

/** Database kinds that require a password for authentication. */
export const PASSWORD_REQUIRED_KINDS: readonly DbKind[] = [
  KIND.POSTGRES,
  KIND.MYSQL,
  KIND.MARIADB,
  KIND.SQLSERVER,
  KIND.ORACLE,
];

export function isPasswordRequired(kind: string): boolean {
  return (PASSWORD_REQUIRED_KINDS as readonly string[]).includes(kind);
}

/** Database kinds that require an explicit username (others have sensible defaults). */
export const USERNAME_REQUIRED_KINDS: readonly DbKind[] = [KIND.POSTGRES, KIND.MYSQL, KIND.MARIADB];

export function isUsernameRequired(kind: string): boolean {
  return (USERNAME_REQUIRED_KINDS as readonly string[]).includes(kind);
}

/** Default network port for each database kind (0 = not networked). */
export const DEFAULT_PORTS: Record<DbKind, number> = {
  [KIND.POSTGRES]: 5432,
  [KIND.MYSQL]: 3306,
  [KIND.SQLITE]: 0,
  [KIND.REDIS]: 6379,
  [KIND.MONGODB]: 27017,
  [KIND.SQLSERVER]: 1433,
  [KIND.ORACLE]: 1521,
  [KIND.CLICKHOUSE]: 8123,
  [KIND.MARIADB]: 3306,
  [KIND.DUCKDB]: 0,
};

/** SQL migration dialect names. */
export const DIALECT = {
  POSTGRESQL: 'postgresql',
  MYSQL: 'mysql',
  SQLITE: 'sqlite',
  SQLSERVER: 'sqlserver',
  ORACLE: 'oracle',
  CLICKHOUSE: 'clickhouse',
  DUCKDB: 'duckdb',
} as const;

export const DEFAULT_DIALECT = DIALECT.POSTGRESQL;

/** Maps a DbKind to its SQL migration dialect. Non-SQL kinds default to 'postgresql'. */
export const DIALECT_BY_KIND: Record<DbKind, string> = {
  [KIND.POSTGRES]: DIALECT.POSTGRESQL,
  [KIND.MYSQL]: DIALECT.MYSQL,
  [KIND.MARIADB]: DIALECT.MYSQL,
  [KIND.SQLITE]: DIALECT.SQLITE,
  [KIND.SQLSERVER]: DIALECT.SQLSERVER,
  [KIND.ORACLE]: DIALECT.ORACLE,
  [KIND.CLICKHOUSE]: DIALECT.CLICKHOUSE,
  [KIND.DUCKDB]: DIALECT.DUCKDB,
  [KIND.REDIS]: DEFAULT_DIALECT,
  [KIND.MONGODB]: DEFAULT_DIALECT,
};

export function resolveDialect(kind: DbKind): string {
  return DIALECT_BY_KIND[kind] ?? DEFAULT_DIALECT;
}

// Connection profile (without secrets). The backend never sends a saved
// password or connection string to the webview; the has* flags only say
// whether one is saved, so an edit can leave the field empty to keep it.
export type ConnectionProfile = {
  id: string;
  name: string;
  kind: DbKind;
  host?: string;
  port?: number;
  database?: string;
  username?: string;
  ssl?: boolean;
  /** Optional Root CA PEM; when omitted, TLS verification follows the database engine's defaults. */
  sslCaCert?: string;
  filePath?: string;
  color?: string;
  /** True when a password is saved for this profile. */
  hasPassword: boolean;
  /** True when a readable connection string is saved for this profile. */
  hasConnectionString: boolean;
  /** GUI SQL write policy; true blocks writes and inline cell edits. */
  readOnly: boolean;
  /** Explicit opt-in flag for the read-only MCP server. Never set by ordinary create/edit payloads. */
  mcpEnabled: boolean;
  createdAt: string;
  updatedAt: string;
};

// Connection profile input (for create/update, without id/timestamps)
const BaseCreateSchema = z.object({
  name: z.string().min(1),
  kind: z.enum(ALL_KINDS as [DbKind, ...DbKind[]]),
  host: z.string().optional(),
  port: z.number().int().positive().optional(),
  database: z.string().optional(),
  username: z.string().optional(),
  password: z.string().optional(),
  ssl: z.boolean().optional(),
  sslCaCert: z.string().optional(),
  filePath: z.string().optional(),
  color: z.string().optional(),
  connectionString: z.string().optional(),
  readOnly: z.boolean().optional(),
});

export const CreateConnectionProfileSchema = BaseCreateSchema.refine(
  (data) => {
    if (isPasswordRequired(data.kind) && !data.password) {
      return false;
    }
    if (isUsernameRequired(data.kind) && (!data.username || !data.username.trim())) {
      return false;
    }
    if (data.kind === KIND.MONGODB && !data.connectionString) {
      return false;
    }
    if ((data.kind === KIND.SQLITE || data.kind === KIND.DUCKDB) && !data.filePath) {
      return false;
    }
    return true;
  },
  (data) => {
    if (data.kind === KIND.MONGODB && !data.connectionString) {
      return {
        message: 'Connection string is required for MongoDB connections',
        path: ['connectionString'],
      };
    }
    if ((data.kind === KIND.SQLITE || data.kind === KIND.DUCKDB) && !data.filePath) {
      return {
        message: 'Database file path is required for SQLite/DuckDB connections',
        path: ['filePath'],
      };
    }
    if (isUsernameRequired(data.kind) && (!data.username || !data.username.trim())) {
      return {
        message: `Username is required for ${data.kind} connections`,
        path: ['username'],
      };
    }
    return {
      message: `Password is required for ${data.kind} connections`,
      path: ['password'],
    };
  },
);
export type CreateConnectionProfileInput = z.infer<typeof CreateConnectionProfileSchema>;

/** What the profile being edited already has saved. */
export type SavedConnectionSecrets = { hasConnectionString?: boolean };

/**
 * Edit validation. A saved connection string is never sent back to the form,
 * so an empty field means "keep the saved one" and only fails when nothing is
 * saved.
 */
export function editConnectionProfileSchema(saved: SavedConnectionSecrets = {}) {
  const missingConnectionString = (data: { kind: DbKind; connectionString?: string }) =>
    data.kind === KIND.MONGODB && !data.connectionString && !saved.hasConnectionString;
  return BaseCreateSchema.refine(
    (data) => {
      if (missingConnectionString(data)) {
        return false;
      }
      if (isUsernameRequired(data.kind) && (!data.username || !data.username.trim())) {
        return false;
      }
      if ((data.kind === KIND.SQLITE || data.kind === KIND.DUCKDB) && !data.filePath) {
        return false;
      }
      return true;
    },
    (data) => {
      if (missingConnectionString(data)) {
        return {
          message: 'Connection string is required for MongoDB connections',
          path: ['connectionString'],
        };
      }
      if (isUsernameRequired(data.kind) && (!data.username || !data.username.trim())) {
        return {
          message: `Username is required for ${data.kind} connections`,
          path: ['username'],
        };
      }
      if ((data.kind === KIND.SQLITE || data.kind === KIND.DUCKDB) && !data.filePath) {
        return {
          message: 'Database file path is required for SQLite/DuckDB connections',
          path: ['filePath'],
        };
      }
      return { message: 'Invalid connection', path: [] };
    },
  );
}

/** Edit validation for a profile with nothing saved. */
export const EditConnectionProfileSchema = editConnectionProfileSchema();
export type EditConnectionProfileInput = z.infer<typeof EditConnectionProfileSchema>;

/**
 * Saved secrets never reach the edit form, so an omitted password keeps the
 * saved one; clearPassword is the explicit way to remove it.
 */
export const UpdateConnectionProfileSchema = BaseCreateSchema.partial().extend({
  clearPassword: z.boolean().optional(),
});
export type UpdateConnectionProfileInput = z.infer<typeof UpdateConnectionProfileSchema>;

export const FileDatabaseBackupRequestSchema = z.object({
  outputPath: z.string().min(1),
});
export type FileDatabaseBackupRequest = z.infer<typeof FileDatabaseBackupRequestSchema>;

export const FileDatabaseRestoreRequestSchema = z.object({
  inputPath: z.string().min(1),
});
export type FileDatabaseRestoreRequest = z.infer<typeof FileDatabaseRestoreRequestSchema>;

export type FileDatabaseMaintenanceResult = {
  path: string;
  relatedPaths: string[];
};

export type FileDatabaseMaintenanceErrorCode =
  | 'not-file-database'
  | 'missing-file-path'
  | 'missing-source-file'
  | 'same-path';

export class FileDatabaseMaintenanceError extends Error {
  readonly code: FileDatabaseMaintenanceErrorCode;

  constructor(code: FileDatabaseMaintenanceErrorCode, message: string) {
    super(message);
    this.name = 'FileDatabaseMaintenanceError';
    this.code = code;
  }
}

// Query history
export const SaveQueryHistorySchema = z.object({
  query: z.string().min(1),
  durationMs: z.number().optional(),
  rowCount: z.number().optional(),
});
export type SaveQueryHistoryInput = z.infer<typeof SaveQueryHistorySchema>;

export const UpdateQueryHistorySchema = z.object({
  favorite: z.boolean().optional(),
  name: z.string().optional(),
});
export type UpdateQueryHistoryInput = z.infer<typeof UpdateQueryHistorySchema>;

// MCP settings and profile allowlist
export const MCP_LISTENER_STATUSES = ['listening', 'unavailable', 'stopped'] as const;
export type McpListenerStatus = (typeof MCP_LISTENER_STATUSES)[number];

/** Credential-free view of an MCP-enabled profile used by the settings API. */
export const McpProfileSummarySchema = z.object({
  id: z.string(),
  name: z.string(),
  kind: z.enum(MCP_SUPPORTED_KINDS as [DbKind, ...DbKind[]]),
  database: z.string().optional(),
});
export type McpProfileSummary = z.infer<typeof McpProfileSummarySchema>;

export const McpSettingsResponseSchema = z.object({
  status: z.enum(MCP_LISTENER_STATUSES),
  port: z.number().int(),
  endpoint: z.string(),
  token: z.string(),
  historyEnabled: z.boolean(),
  enabledProfiles: z.array(McpProfileSummarySchema),
  message: z.string().optional(),
});
export type McpSettingsResponse = z.infer<typeof McpSettingsResponseSchema>;

export const MCP_CALL_HISTORY_STATUSES = ['success', 'error'] as const;

export const McpCallHistoryEntrySchema = z.object({
  id: z.string(),
  profileId: z.string(),
  toolName: z.string(),
  input: z.record(z.unknown()),
  executedAt: z.string(),
  status: z.enum(MCP_CALL_HISTORY_STATUSES),
  durationMs: z.number().int().nonnegative(),
  itemCount: z.number().int().nonnegative().nullable(),
  truncated: z.boolean(),
  errorCode: z.string().optional(),
});
export type McpCallHistoryEntry = z.infer<typeof McpCallHistoryEntrySchema>;

export const McpCallHistoryResponseSchema = z.object({
  entries: z.array(McpCallHistoryEntrySchema),
});
export type McpCallHistoryResponse = z.infer<typeof McpCallHistoryResponseSchema>;

export const SetMcpHistoryEnabledSchema = z.object({
  enabled: z.boolean(),
});
export type SetMcpHistoryEnabledInput = z.infer<typeof SetMcpHistoryEnabledSchema>;

export const UpdateMcpPortSchema = z.object({
  port: z.number().int().min(1).max(65_535),
});
export type UpdateMcpPortInput = z.infer<typeof UpdateMcpPortSchema>;

export const SetProfileMcpEnabledSchema = z.object({
  enabled: z.boolean(),
});
export type SetProfileMcpEnabledInput = z.infer<typeof SetProfileMcpEnabledSchema>;

export const MCP_MANAGED_ACCOUNT_STATE = {
  PREPARED: 'prepared',
  PROVISIONING: 'provisioning',
  RECOVERY_REQUIRED: 'recovery_required',
  READY: 'ready',
  REVOKE_FAILED: 'revoke_failed',
  // Keep the stored value so profiles from Keychain-backed releases can finish cleanup.
  LOCAL_CLEANUP_PENDING: 'keychain_cleanup_pending',
} as const;
export const MCP_MANAGED_ACCOUNT_STATES = Object.values(MCP_MANAGED_ACCOUNT_STATE);
export type McpManagedAccountState = (typeof MCP_MANAGED_ACCOUNT_STATES)[number];

export const McpManagedCredentialBundleSchema = z.discriminatedUnion('kind', [
  z.object({
    kind: z.enum([...MCP_SQL_SERVER_KINDS]),
    username: z.string().min(1),
    password: z.string().min(1),
  }),
  z.object({
    kind: z.literal(KIND.MONGODB),
    connectionString: z.string().min(1),
  }),
]);
export type McpManagedCredentialBundle = z.infer<typeof McpManagedCredentialBundleSchema>;

export const McpManagedAccountStatusSchema = z.object({
  profileId: z.string(),
  applicable: z.boolean(),
  state: z.enum(MCP_MANAGED_ACCOUNT_STATES as [McpManagedAccountState, ...McpManagedAccountState[]]).nullable(),
  credentialAvailable: z.boolean(),
});
export type McpManagedAccountStatus = z.infer<typeof McpManagedAccountStatusSchema>;

export const McpManagedAccountsResponseSchema = z.object({
  accounts: z.array(McpManagedAccountStatusSchema),
});
export type McpManagedAccountsResponse = z.infer<typeof McpManagedAccountsResponseSchema>;
