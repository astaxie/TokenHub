import type { AdminUser, APIKey } from "../core/types";

// Only search the selected fields. Never match serialized key or user records.
export function filterAPIKeys(items: APIKey[], query: string, owners?: AdminUser[]) {
  const normalized = query.trim().toLowerCase();
  if (!normalized) return items;
  if (!owners) return items.filter((item) => item.name.toLowerCase().includes(normalized));
  const matches = new Set(owners
    .filter((user) => [user.username, user.name, user.email].some((field) => field?.toLowerCase().includes(normalized)))
    .map((user) => user.id));
  return items.filter((item) => item.owner_user_id && matches.has(item.owner_user_id));
}
