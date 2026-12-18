import { describe, expect, it } from 'vitest';
import { fromWireResult } from './query-result';

describe('fromWireResult', () => {
  it('rebuilds keyed rows in column order and keeps every other field', () => {
    const result = fromWireResult({
      columns: [
        { name: 'id', type: 'int8' },
        { name: 'doc', type: 'jsonb' },
      ],
      rows: [
        ['9007199254740993', { a: 1 }],
        ['2', null],
      ],
      rowCount: 2,
      durationMs: 1.5,
      truncated: false,
      hasMore: true,
      nextCursor: 'c',
    });
    expect(result.rows).toEqual([
      { id: '9007199254740993', doc: { a: 1 } },
      { id: '2', doc: null },
    ]);
    expect(result).toMatchObject({ rowCount: 2, durationMs: 1.5, hasMore: true, nextCursor: 'c' });
  });

  it('keeps the later value for a repeated column name, like keyed rows did', () => {
    const result = fromWireResult({
      columns: [
        { name: 'x', type: 'text' },
        { name: 'x', type: 'text' },
      ],
      rows: [['first', 'last']],
      rowCount: 1,
      durationMs: 0,
      truncated: false,
    });
    expect(result.rows).toEqual([{ x: 'last' }]);
  });

  it('keeps a __proto__ column as an own property instead of changing the prototype', () => {
    const result = fromWireResult({
      columns: [{ name: '__proto__', type: 'text' }],
      rows: [['value']],
      rowCount: 1,
      durationMs: 0,
      truncated: false,
    });
    const row = result.rows[0];
    expect(Object.getPrototypeOf(row)).toBe(Object.prototype);
    expect(Object.keys(row)).toEqual(['__proto__']);
    expect(Object.getOwnPropertyDescriptor(row, '__proto__')?.value).toBe('value');
  });

  it('treats missing rows as empty and passes through a missing result', () => {
    expect(fromWireResult({ columns: [], rows: null, rowCount: 0, durationMs: 0, truncated: false }).rows).toEqual([]);
    expect(fromWireResult(undefined)).toBeUndefined();
  });
});
