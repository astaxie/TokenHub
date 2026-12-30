import assert from "node:assert/strict";
import test from "node:test";

import { importTypeScript } from "./typescript-test-loader.mjs";

const { filterAPIKeys } = await importTypeScript(new URL("./api-key-filter.ts", import.meta.url));

const keys = [
  { id: "key_1", project_id: "project_a", name: "shenshen_sun@example.com", status: "active" },
  { id: "key_2", project_id: "project_a", name: "alpha-service", status: "active" },
  { id: "key_3", project_id: "project_b", name: "project-nightly", status: "disabled" },
];

test("matches a name substring anywhere in the key name", () => {
  assert.deepEqual(filterAPIKeys(keys, "sun@example").map((key) => key.id), ["key_1"]);
  assert.deepEqual(filterAPIKeys(keys, "alpha").map((key) => key.id), ["key_2"]);
});

test("matching is case-insensitive and ignores surrounding whitespace", () => {
  assert.deepEqual(filterAPIKeys(keys, "  SHENSHEN ").map((key) => key.id), ["key_1"]);
});

test("does not match JSON field names such as project_id", () => {
  // 只有名称真的包含 project 的 key_3 应该命中，不能因为每行都有 project_id 字段而全量命中。
  assert.deepEqual(filterAPIKeys(keys, "project").map((key) => key.id), ["key_3"]);
});

test("empty and whitespace-only queries return the original list", () => {
  assert.equal(filterAPIKeys(keys, ""), keys);
  assert.equal(filterAPIKeys(keys, "   "), keys);
});

test("owner search matches all assigned keys by username, display name or email only", () => {
  const owners = [
    { id: "person_a", username: "u1042", name: "陈小林", email: "AC@example.org", role: "admin" },
    { id: "person_b", username: "user2", name: "Alex" },
  ];
  const items = [
    { ...keys[0], owner_user_id: "person_a" },
    { ...keys[1], owner_user_id: "person_a" },
    { ...keys[1], id: "key_other", name: "u1042", owner_user_id: "person_b" },
    { ...keys[2], metadata: { created_by: "person_a" } },
  ];
  for (const query of [" U104 ", "小林", "ac@EXAMPLE"]) {
    assert.deepEqual(filterAPIKeys(items, query, owners), items.slice(0, 2));
  }
  for (const query of ["person_a", "admin", "alpha-service", "project_a"]) {
    assert.deepEqual(filterAPIKeys(items, query, owners), []);
  }
  assert.deepEqual(filterAPIKeys(items, "u1042", []), []);
  assert.equal(filterAPIKeys(items, " ", owners), items);
});
