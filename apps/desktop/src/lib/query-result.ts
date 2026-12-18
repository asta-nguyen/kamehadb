import type { QueryResult } from '@kamehadb/shared';

const PROTO_KEY = '__proto__';

/** Query result as the Go backend sends it: each row lists values in column order. */
export type QueryResultWire = Omit<QueryResult, 'rows'> & { rows: unknown[][] | null };

/**
 * Rebuild keyed row objects once, at the binding boundary. (What)
 *
 * Go sends positional rows because a map per row cost the backend about 45%
 * more memory and time, and the JSON is about 40% smaller. Every view, export
 * and edit path still reads rows by column name, so the conversion happens
 * here instead of in each consumer. A repeated column name keeps the later
 * value, the same as the keyed rows the backend used to send. (Why)
 */
export function fromWireResult(wire: QueryResultWire): QueryResult;
export function fromWireResult(wire: QueryResultWire | null | undefined): QueryResult | null | undefined;
export function fromWireResult(wire: QueryResultWire | null | undefined): QueryResult | null | undefined {
  if (!wire) return wire;
  const names = (wire.columns ?? []).map((column) => column.name);
  const source = wire.rows ?? [];
  const rows = new Array<Record<string, unknown>>(source.length);
  for (let i = 0; i < source.length; i++) {
    const values = source[i];
    const row: Record<string, unknown> = {};
    for (let j = 0; j < names.length; j++) {
      const name = names[j];
      if (name === PROTO_KEY) {
        // Plain assignment would run the prototype setter and drop the column;
        // JSON.parse of the old keyed rows kept it as an own property. (Why)
        Object.defineProperty(row, name, { value: values[j], enumerable: true, writable: true, configurable: true });
      } else {
        row[name] = values[j];
      }
    }
    rows[i] = row;
  }
  return { ...wire, rows };
}
