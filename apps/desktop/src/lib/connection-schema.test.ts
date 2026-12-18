import { describe, expect, it } from 'vitest';
import { EditConnectionProfileSchema, editConnectionProfileSchema } from '@kamehadb/shared';
import { KIND } from '@/lib/kinds';

// Saved connection strings never reach the edit form, so an empty field must
// mean "keep the saved one" instead of failing validation.
describe('editConnectionProfileSchema', () => {
  const mongoEdit = { name: 'mongo', kind: KIND.MONGODB };

  it('accepts an empty MongoDB connection string when one is saved', () => {
    expect(editConnectionProfileSchema({ hasConnectionString: true }).safeParse(mongoEdit).success).toBe(true);
  });

  it('still requires one when nothing is saved', () => {
    const result = editConnectionProfileSchema({ hasConnectionString: false }).safeParse(mongoEdit);
    expect(result.success).toBe(false);
    expect(EditConnectionProfileSchema.safeParse(mongoEdit).success).toBe(false);
  });
});
