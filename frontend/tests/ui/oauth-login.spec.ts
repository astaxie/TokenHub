import { test as base, expect } from "@playwright/test";
import { languageStorageKey, oauthBaseURLStorageKey, sessionStorageKey } from "../../features/admin/core/types";
import { capture } from "./harness";
import { fixedTime, shellResponses, user } from "./fixtures/shell";
import { MockAPI } from "./network";
import configuration from "./config.cjs";

const { apiOrigin } = configuration;
const codeVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";
const test = base.extend<{ api: MockAPI }>({
  api: [async ({ context, page }, runScenario) => {
    const api = new MockAPI();
    for (const [key, json] of shellResponses()) {
      const [method, path] = key.split(" ");
      api.respond(method, path, json);
    }
    api.respond("GET", "/api/admin/auth/identity-providers", { data: [] });
    await api.install(context);
    await page.clock.setFixedTime(new Date(fixedTime));
    await page.emulateMedia({ reducedMotion: "reduce" });
    await context.addInitScript(({ key }) => localStorage.setItem(key, "zh-CN"), { key: languageStorageKey });
    const errors: string[] = [];
    page.on("pageerror", error => errors.push(error.message));
    try {
      await runScenario(api);
    } finally {
      await context.close();
      api.assertClean();
      expect(errors).toEqual([]);
    }
  }, { auto: true }],
});

for (const viewport of ["desktop", "mobile"] as const) {
  for (const state of ["provider-error", "managed-identity-conflict", "unexpected-code", "exchange-rejected", "success"] as const) {
    test(`oauth-login ${state} ${viewport}`, async ({ page, api }, testInfo) => {
      if (viewport === "mobile") await page.setViewportSize({ width: 390, height: 844 });
      await page.goto("/");
      await expect(page.locator(".login-submit")).toBeVisible();
      if (state !== "unexpected-code") {
        await page.evaluate(({ key, pending }) => sessionStorage.setItem(key, JSON.stringify(pending)), {
          key: oauthBaseURLStorageKey, pending: { baseURL: apiOrigin, codeVerifier },
        });
      }
      if (state === "exchange-rejected" || state === "success") {
        api.define("POST", "/api/admin/auth/oauth/exchange", input => {
          expect(input.body).toEqual({ code: "synthetic-login-code", code_verifier: codeVerifier });
          return state === "success"
            ? { json: { token: "synthetic-oauth-session", user, expires_at: "2099-01-01T00:00:00Z" } }
            : { status: 400, json: { error: { message: "Synthetic expired login code" } } };
        });
      }
      if (state === "success") {
        for (const path of ["plugins", "plugin-chain", "plugin-ui-manifest", "plugin-actions", "plugin-background-jobs", "resources/announcements"]) {
          api.respond("GET", `/api/admin/${path}`, { data: [] });
        }
        api.respond("GET", "/api/admin/plugin-marketplace", { data: { available: true, plugins: [] } });
        api.define("GET", "/api/admin/audit/requests", () => ({ json: { data: [], total: 0 } }), query => {
          expect(Object.fromEntries(query)).toEqual({ page: "1", page_size: "20", status: "all", q: "" });
        });
        api.respond("GET", "/api/admin/usage/timeseries", { data: [] });
      }
      const fragment = state === "provider-error" ? "oauth_error=provider_error"
        : state === "managed-identity-conflict" ? "oauth_error=gateway_identity_conflict"
        : "oauth_code=synthetic-login-code";
      await page.goto(`/overview#${fragment}`);
      if (state === "success") {
        await expect(page.locator(".app-shell")).toBeVisible();
        await expect(page.locator(".login-submit")).toHaveCount(0);
        await page.reload();
        await expect(page.locator(".app-shell")).toBeVisible();
        expect(api.calls.filter(call => call.path.endsWith("/oauth/exchange"))).toHaveLength(1);
        await capture(page, testInfo, page.locator(".app-shell"), `oauth-success-${viewport}`, `登录成功并刷新后保持会话（${viewport}）`, "viewport");
      } else {
        await expect(page.locator(".login-error")).toHaveText(state === "exchange-rejected" ? "Synthetic expired login code" : "OAuth 登录失败");
        await expect(page.locator(".login-submit")).toBeEnabled();
        expect(await page.evaluate(key => sessionStorage.getItem(key), sessionStorageKey)).toBeNull();
        await page.locator(".login-error").scrollIntoViewIfNeeded();
        await capture(page, testInfo, page.locator(".login-error"), `oauth-${state}-${viewport}`, `登录失败提示：${state}（${viewport}）`, "viewport");
      }
      expect(new URL(page.url()).hash).toBe("");
      expect(await page.evaluate(key => sessionStorage.getItem(key), oauthBaseURLStorageKey)).toBeNull();
    });
  }
}
