import { createHash, randomBytes } from "node:crypto";
import { expect, test } from "@playwright/test";
import e2eDefaults from "./config.cjs";

const backendURL = `http://127.0.0.1:${process.env.TOKENHUB_E2E_BACKEND_PORT ?? e2eDefaults.backendPort}`;
const adminPassword = process.env.TOKENHUB_E2E_ADMIN_PASSWORD ?? e2eDefaults.adminPassword;
const clientID = "e2e-desktop";
// The desktop app's loopback listener; the browser lands here after consent.
const callbackURL = "http://127.0.0.1:53999/callback";

test("a native client signs in through the browser and calls the gateway with short-lived tokens", async ({ page, request }) => {
  const login = await request.post(`${backendURL}/api/admin/auth/login`, { data: { identity: e2eDefaults.adminIdentity, password: adminPassword } });
  expect(login.ok()).toBe(true);
  const headers = { authorization: `Bearer ${(await login.json()).token}` };
  const registered = await request.post(`${backendURL}/api/admin/resources/native-clients`, {
    headers,
    data: { id: clientID, name: "E2E Desktop", status: "active", fields: { redirect_uri: "http://127.0.0.1/callback" } },
  });
  expect(registered.status()).toBe(201);
  try {
    const verifier = randomBytes(32).toString("base64url");
    const authorize = new URL(`${backendURL}/api/oauth/authorize`);
    authorize.search = new URLSearchParams({
      response_type: "code", client_id: clientID, redirect_uri: callbackURL, state: "e2e-state",
      code_challenge: createHash("sha256").update(verifier).digest("base64url"), code_challenge_method: "S256",
    }).toString();
    await page.route(url => url.origin === new URL(callbackURL).origin, route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>E2E Desktop</title>" }));

    await page.goto(authorize.toString());
    await expect(page).toHaveURL(/\/authorize\?request=oar_/);
    await page.getByLabel("账号 / 邮箱").fill(e2eDefaults.adminIdentity);
    await page.getByLabel("密码", { exact: true }).fill(adminPassword);
    await page.getByRole("button", { name: "登录控制台" }).click();
    const card = page.locator(".oauth-consent");
    await expect(card).toContainText("E2E Desktop 请求登录你的 TokenHub 账号，用来调用模型。");
    // The admin can create keys only in the default project, so it is preselected.
    await expect(card.locator(".oauth-consent-details")).toContainText("Default Project Space");
    await card.getByRole("button", { name: "允许", exact: true }).click();
    await page.waitForURL(url => url.origin === new URL(callbackURL).origin);
    const callback = new URL(page.url());
    expect(callback.searchParams.get("state")).toBe("e2e-state");
    expect(callback.searchParams.get("iss")).toBe(backendURL);

    const exchanged = await request.post(`${backendURL}/api/oauth/token`, {
      form: { grant_type: "authorization_code", code: callback.searchParams.get("code") ?? "", client_id: clientID, redirect_uri: callbackURL, code_verifier: verifier },
    });
    expect(exchanged.ok()).toBe(true);
    const first = await exchanged.json();
    expect(first).toMatchObject({ token_type: "Bearer", expires_in: 3600 });
    const models = (accessToken: string) => request.get(`${backendURL}/v1/models`, { headers: { authorization: `Bearer ${accessToken}` } });
    expect((await models(first.access_token)).status()).toBe(200);

    const refreshed = await request.post(`${backendURL}/api/oauth/token`, { form: { grant_type: "refresh_token", refresh_token: first.refresh_token, client_id: clientID } });
    expect(refreshed.ok()).toBe(true);
    const second = await refreshed.json();
    expect((await models(second.access_token)).status()).toBe(200);

    const revoked = await request.post(`${backendURL}/api/oauth/revoke`, { form: { token: second.refresh_token, client_id: clientID } });
    expect(revoked.status()).toBe(200);
    expect((await models(second.access_token)).status()).toBe(401);
  } finally {
    const removed = await request.delete(`${backendURL}/api/admin/resources/native-clients/${clientID}`, { headers });
    expect(removed.ok()).toBe(true);
  }
});
