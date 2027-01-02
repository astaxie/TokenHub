import { capture, expect, test } from "./harness";
import { fixedTime, project } from "./fixtures/shell";

test("audit-cancellations filters disconnects without lowering the success rate", async ({ page, api }, info) => {
  api.respond("GET", "/api/admin/audit/events", { data: [] });
  api.respond("GET", "/api/admin/api-keys", { data: [] });
  const ok = { id: "log-ok", request_id: "req-ok", project_id: project.id, model: "chat", status_code: 200, latency_ms: 70, created_at: fixedTime };
  const cancelled = { ...ok, id: "log-cancelled", request_id: "req-cancelled", status_code: 499, error_code: "request_cancelled" };
  for (const log of [ok, cancelled]) {
    api.respond("GET", `/api/admin/audit/requests/${log.request_id}`, { log, usage: [], attempts: [] });
  }
  api.define("GET", "/api/admin/audit/requests", ({ query }) => {
    const filtered = query.get("status") === "cancelled";
    const total = filtered ? 116 : 770;
    return { json: {
      data: [filtered ? cancelled : ok],
      pagination: { page: 1, page_size: 20, total, total_pages: Math.ceil(total / 20) },
      summary: { all: 770, ok: 654, error: 0, average_latency_ms: 70 },
    } };
  }, query => expect(Object.fromEntries(query)).toEqual({ page: "1", page_size: "20", status: expect.stringMatching(/^(all|cancelled)$/), q: "" }));
  await page.goto("/audit");
  const metrics = page.locator(".request-metrics");
  await expect(metrics).toContainText("100%");
  await expect(page.getByRole("button", { name: "失败 0", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "客户端取消 116" }).click();
  await expect(page.locator(".request-list-row")).toContainText("req-cancelled");
  await expect(page.locator(".request-list-head")).toContainText("116");
  await expect(metrics).toContainText("100%");
  await capture(page, info, metrics, "audit-cancellations", "客户端取消与成功率", "viewport");
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});
