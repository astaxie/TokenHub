import { capture, expect, test } from "./harness";
import { project, user } from "./fixtures/shell";

for (const [view, enabled] of [["projects", true], ["projects", false], ["quota-policies", false]] as const) {
  test("project-quota-sync defaults to checked in " + view + (enabled ? " with sync" : " with opt-out"), async ({ page, api }, testInfo) => {
    const policy = { updated_at: "2026-02-13T08:10:11.123456Z", id: "quota_project", name: "Project quota", status: "active", fields: { scope: "project", scope_id: project.id, daily_requests: 1000 } };
    const key = { id: "key_project", project_id: project.id, status: "active", limits: { daily_requests: 1000 } };
    api.respond("GET", "/api/admin/api-keys", { data: [key, { ...key, id: "other", project_id: "other" }, { ...key, id: "legacy", limits: { rate_limit_rpm: 10 } }] });
    api.respond("GET", "/api/admin/users", { data: [user] });
    api.respond("GET", "/api/admin/resources/teams", { data: [] });
    api.define("GET", "/api/admin/resources/quota-policies", () => ({ json: { data: [policy] } }));
    if (view === "projects") {
      for (const path of ["approvals", "resources/project-members", "resources/cost-centers"]) {
        api.respond("GET", "/api/admin/" + path, { data: [] });
      }
      api.define("GET", "/api/admin/audit/requests", () => ({ json: { data: [], pagination: { page: 1, page_size: 20, total: 0, total_pages: 0 } } }), query => {
        expect(Object.fromEntries(query)).toEqual({ page: "1", page_size: "20", status: "all", q: "" });
      });
    }
    api.define("PATCH", "/api/admin/resources/quota-policies/" + policy.id, input => {
      expect(input.body).toMatchObject({ updated_at: policy.updated_at, fields: { scope: "project", scope_id: project.id, daily_requests: 2000, daily_cost_usd: 0.12 } });
      if (view === "projects") expect(input.body).toMatchObject({ project_quota_edit: true });
      expect(Boolean((input.body as { sync_existing_keys?: boolean }).sync_existing_keys)).toBe(enabled);
      policy.fields.daily_requests = 2000;
      return { json: policy };
    });
    await page.goto("/" + view);
    await page.getByRole("button", { name: view === "projects" ? "查看与配置" : "编辑", exact: true }).first().click();
    const dialog = page.getByRole("dialog");
    const sync = dialog.getByRole("checkbox", { name: /将本次额度调整同步到项目已有 Key/ });
    await expect(sync).toBeChecked();
    await dialog.getByRole("spinbutton", { name: "日请求", exact: true }).fill("2000");
    await dialog.getByRole("spinbutton", { name: /日成本/ }).fill("0.12");
    await expect(dialog.getByText(/预计清除 1 个 Key/)).toBeVisible();
    if (view === "projects") {
      await dialog.getByRole("spinbutton", { name: "每分钟请求（RPM）" }).fill("20");
      await expect(dialog.getByText(/预计清除 2 个 Key/)).toBeVisible();
    }
    await sync.scrollIntoViewIfNeeded();
    await capture(page, testInfo, dialog.locator(".project-key-sync"), "sync-" + view, "项目额度变更默认同步到已有 Key");
    if (!enabled) await sync.uncheck();
    await dialog.getByRole("button", { name: view === "projects" ? "保存额度" : "保存", exact: true }).click();
    await expect.poll(() => policy.fields.daily_requests).toBe(2000);
    await expect.poll(() => api.calls.filter(call => call.path === "/api/admin/resources/quota-policies").length).toBe(2);
    expect(api.calls.filter(call => call.method !== "GET")).toHaveLength(1);
  });
}

for (const enabled of [true, false]) {
  test("global-quota-sync across projects with synchronization " + (enabled ? "enabled" : "disabled"), async ({ page, api }, testInfo) => {
    const policy = { updated_at: "2026-02-13T08:10:11.123456Z", id: "quota_global", name: "Global quota", status: "active", fields: { scope: "global", scope_id: "default", daily_requests: 1000 } };
    const key = { id: "first", project_id: project.id, status: "active", limits: { daily_requests: 500 } };
    api.respond("GET", "/api/admin/api-keys", { data: [key, { ...key, id: "second", project_id: "other" },
      { ...key, id: "revoked", status: "revoked" }, { ...key, id: "unrelated", limits: { daily_tokens: 10 } }] });
    api.respond("GET", "/api/admin/users", { data: [user] });
    api.respond("GET", "/api/admin/resources/teams", { data: [] });
    api.define("GET", "/api/admin/resources/quota-policies", () => ({ json: { data: [policy] } }));
    api.define("PATCH", "/api/admin/resources/quota-policies/" + policy.id, input => {
      expect(input.body).toMatchObject({ updated_at: policy.updated_at, fields: { scope: "global", scope_id: "global", daily_requests: 2000 } });
      expect(Boolean((input.body as { sync_existing_keys?: boolean }).sync_existing_keys)).toBe(enabled);
      policy.fields.daily_requests = 2000;
      return { json: policy };
    });
    await page.goto("/quota-policies");
    await page.getByRole("button", { name: "编辑", exact: true }).first().click();
    const dialog = page.getByRole("dialog");
    const sync = dialog.getByRole("checkbox", { name: /将本次全局额度调整同步到所有项目的已有 Key/ });
    await expect(sync).toBeChecked();
    await dialog.getByRole("spinbutton", { name: "日请求", exact: true }).fill("2000");
    await expect(dialog.getByText(/预计清除所有项目中 2 个 Key/)).toBeVisible();
    if (!enabled) await sync.uncheck();
    await sync.scrollIntoViewIfNeeded();
    await capture(page, testInfo, dialog.locator(".project-key-sync"), enabled ? "global-sync" : "global-opt-out", "全局额度同步范围与独立限额提示");
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await expect(dialog).toHaveCount(0);
    expect(api.calls.filter(call => call.method !== "GET")).toHaveLength(1);
  });
}
