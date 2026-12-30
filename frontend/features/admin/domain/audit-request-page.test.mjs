import assert from "node:assert/strict";
import test from "node:test";

import { importTypeScript } from "./typescript-test-loader.mjs";

const { auditRequestPagePath, auditRequestSummaryPath, auditRequestTimeRangeParameters } = await importTypeScript(new URL("./audit-request-page.ts", import.meta.url));

test("audit request page path carries server-side filters and pagination", () => {
  assert.equal(
    auditRequestPagePath({
      page: 3,
      pageSize: 50,
      status: "error",
      query: "Alpha Finance / 429",
	  model: "gpt-4.1",
	  apiKeyID: "key_123",
	  since: "2026-08-16T00:00:00.000Z",
	  until: "2026-08-16T01:00:00.000Z",
    }),
    "/api/admin/audit/requests?status=error&q=Alpha+Finance+%2F+429&model=gpt-4.1&api_key_id=key_123&since=2026-08-16T00%3A00%3A00.000Z&until=2026-08-16T01%3A00%3A00.000Z&page=3&page_size=50",
  );
});

test("audit request page path normalizes empty search terms", () => {
  assert.equal(
    auditRequestPagePath({
      page: 1,
      pageSize: 20,
      status: "all",
      query: "   ",
	  model: "",
	  since: "",
	  until: "",
    }),
    "/api/admin/audit/requests?status=all&q=&page=1&page_size=20",
  );
});

test("audit summary preserves explicit all-time filters without pagination", () => {
  const filters = { status: "error", query: " Alpha ", apiKeyID: "key_123", ...auditRequestTimeRangeParameters("all", new Date("2026-08-16T01:00:00Z")) };
  assert.equal(auditRequestSummaryPath(filters), "/api/admin/audit/requests/summary?status=error&q=Alpha&api_key_id=key_123");
  assert.equal(auditRequestPagePath({ ...filters, page: 2, pageSize: 20 }), "/api/admin/audit/requests?status=error&q=Alpha&api_key_id=key_123&page=2&page_size=20");
  assert.equal(auditRequestPagePath({ ...filters, page: 2, pageSize: 20 }).includes("time_range="), false);
});

test("audit page can opt out of summary while preserving shared filters", () => {
  const filters = { status: "error", query: "Alpha", ...auditRequestTimeRangeParameters("24h", new Date("2026-08-16T01:00:00Z")) };
  const list = new URL(auditRequestPagePath({ ...filters, page: 2, pageSize: 20, includeSummary: false }), "https://example.test");
  const summary = new URL(auditRequestSummaryPath(filters), "https://example.test");
  assert.equal(list.searchParams.get("include_summary"), "false");
  for (const key of ["page", "page_size", "include_summary"]) list.searchParams.delete(key);
  assert.equal(list.search, summary.search);
});

test("audit request time ranges use an inclusive UTC window", () => {
  const now = new Date("2026-08-16T01:00:00.000Z");
  assert.deepEqual(auditRequestTimeRangeParameters("15m", now), {
    since: "2026-08-16T00:45:00.000Z",
    until: "2026-08-16T01:00:00.000Z",
  });
  assert.deepEqual(auditRequestTimeRangeParameters("1h", now), {
    since: "2026-08-16T00:00:00.000Z",
    until: "2026-08-16T01:00:00.000Z",
  });
  assert.deepEqual(auditRequestTimeRangeParameters("24h", now), {
    since: "2026-08-15T01:00:00.000Z",
    until: "2026-08-16T01:00:00.000Z",
  });
  assert.deepEqual(auditRequestTimeRangeParameters("all", now), { since: "", until: "" });
});
