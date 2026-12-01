import type { Page } from "@playwright/test";
import type { AdminResource, AdminUser, APIKey } from "../../features/admin/core/types";
import configuration from "./config.cjs";
import { test, expect, capture } from "./harness";
import { project, user } from "./fixtures/shell";
import type { MockAPI } from "./network";

const requestID = "oar_ui_request";
const consentPath = `/api/admin/oauth/authorizations/${requestID}`;
const consentPage = `/authorize?request=${requestID}`;
const clientOrigin = "http://127.0.0.1:53211";
const approvedRedirect = `${clientOrigin}/callback?code=ui-code&iss=https%3A%2F%2Fgateway.example&state=ui-state`;
const deniedRedirect = `${clientOrigin}/callback?error=access_denied&iss=https%3A%2F%2Fgateway.example&state=ui-state`;
const secondProject = { id: "prj_ui_second", name: "UI Second Project" };
const member: AdminUser = { id: "usr_ui_member", username: "ui-member", name: "UI Member", email: "ui-member@example.test", role: "user", status: "active" };

function consent(overrides: Record<string, unknown> = {}) {
  return {
    client_name: "UI Desktop", redirect_port: "53211", project_selectable: false,
    projects: [{ id: project.id, name: project.name }],
    access_token_ttl_seconds: 3600, refresh_idle_ttl_seconds: 2592000, sign_in_lifetime_seconds: 7776000,
    ...overrides,
  };
}

// The approved or denied browser leaves the console for the client's loopback listener.
async function stubClientCallback(page: Page) {
  await page.route(url => url.origin === clientOrigin, route => route.fulfill({ contentType: "text/html", body: "<!doctype html><title>UI Desktop</title>" }));
}

function decision(api: MockAPI, action: "approve" | "deny", body: unknown, redirectURL: string) {
  api.define("POST", `${consentPath}/${action}`, input => {
    expect(input.body).toEqual(body);
    return { json: { redirect_url: redirectURL } };
  });
}

async function openConsent(page: Page) {
  await page.goto(consentPage);
  const card = page.locator(".oauth-consent");
  await expect(card.getByRole("heading", { name: "授权应用登录", exact: true })).toBeVisible();
  return card;
}

test.describe("native-client-sign-in as a personal user", () => {
  test.use({ sessionUser: member });

  test("approves into the personal key project and returns to the client", async ({ page, api }, info) => {
    api.respond("GET", consentPath, consent());
    decision(api, "approve", { project_id: project.id }, approvedRedirect);
    await stubClientCallback(page);
    const card = await openConsent(page);
    await expect(card).toContainText("UI Desktop 请求登录你的 TokenHub 账号，用来调用模型。");
    await expect(card.locator(".oauth-consent-details")).toContainText("UI Member");
    await expect(card.locator(".oauth-consent-details")).toContainText(project.name);
    await expect(card.locator(".oauth-consent-details")).toContainText("本机端口 53211");
    await expect(card.getByRole("combobox")).toHaveCount(0);
    await capture(page, info, card, "native-client-consent-personal", "浏览器登录授权：个人 Key 项目");
    await card.getByRole("button", { name: "允许", exact: true }).click();
    await expect(page).toHaveURL(approvedRedirect);
    // The console loads nothing else while it shows the consent page.
    expect(api.calls.map(call => `${call.method} ${call.path}`)).toEqual([`GET ${consentPath}`, `POST ${consentPath}/approve`]);
  });

  test("denies and returns access_denied to the client", async ({ page, api }) => {
    api.respond("GET", consentPath, consent());
    decision(api, "deny", {}, deniedRedirect);
    await stubClientCallback(page);
    const card = await openConsent(page);
    await card.getByRole("button", { name: "拒绝", exact: true }).click();
    await expect(page).toHaveURL(deniedRedirect);
  });

  test("explains a project that needs key approval and still allows denying", async ({ page, api }, info) => {
    api.respond("GET", consentPath, consent());
    api.define("POST", `${consentPath}/approve`, () => ({ status: 403, json: { error: { code: "api_key_approval_required", message: "Creating API keys requires approval, so browser sign-in is not available" } } }));
    const card = await openConsent(page);
    await card.getByRole("button", { name: "允许", exact: true }).click();
    await expect(card.locator(".login-error")).toHaveText("在这个项目创建 API Key 需要审批，所以不能通过浏览器登录。");
    await expect(card.getByRole("button", { name: "拒绝", exact: true })).toBeEnabled();
    await capture(page, info, card, "native-client-consent-approval-required", "浏览器登录授权：项目建 Key 需要审批");
  });

  test("cannot approve without a key project", async ({ page, api }, info) => {
    api.respond("GET", consentPath, consent({ projects: [] }));
    const card = await openConsent(page);
    await expect(card.locator(".login-error")).toHaveText("你没有可以创建 API Key 的项目，无法授权。");
    await expect(card.getByRole("button", { name: "允许", exact: true })).toBeDisabled();
    await capture(page, info, card, "native-client-consent-no-project", "浏览器登录授权：没有可建 Key 的项目");
  });

  test("shows an expired request without actions", async ({ page, api }, info) => {
    api.define("GET", consentPath, () => ({ status: 404, json: { error: { code: "oauth_request_not_found", message: "This sign-in request has expired or was already handled" } } }));
    const card = await openConsent(page);
    await expect(card.locator(".oauth-consent-status")).toHaveText("这个登录请求已失效（已处理或已过期），请回到应用重新登录。");
    await expect(card.getByRole("button")).toHaveCount(0);
    await capture(page, info, card, "native-client-consent-expired", "浏览器登录授权：请求已失效");
  });

  test("switching account signs out and keeps the consent page", async ({ page, api }) => {
    api.respond("GET", consentPath, consent());
    api.respond("POST", "/api/admin/auth/logout", {});
    api.respond("GET", "/api/admin/auth/identity-providers", { data: [] });
    const card = await openConsent(page);
    await card.getByRole("button", { name: "切换账号", exact: true }).click();
    await expect(page.getByRole("button", { name: "登录控制台", exact: true })).toBeVisible();
    await expect(page).toHaveURL(`${configuration.frontendOrigin}${consentPage}`);
  });
});

test.describe("native-client-sign-in in English", () => {
  test.use({ sessionUser: member, sessionLanguage: "en" });

  test("formats the token lifetimes for the selected language", async ({ page, api }, info) => {
    api.respond("GET", consentPath, consent());
    await page.goto(consentPage);
    const card = page.locator(".oauth-consent");
    await expect(card.getByRole("heading", { name: "Authorize app sign-in", exact: true })).toBeVisible();
    await expect(card).toContainText("Access lasts 1 hour and renews automatically. You need to sign in again after 30 days without use, or 90 days after signing in.");
    await capture(page, info, card, "native-client-consent-en", "浏览器登录授权：英文");
  });
});

test.describe("native-client-sign-in on a phone in Japanese", () => {
  test.use({ sessionLanguage: "ja", viewport: { width: 390, height: 844 } });

  test("fits the consent card below the corner controls", async ({ page, api }, info) => {
    api.respond("GET", consentPath, consent({ project_selectable: true, projects: [{ id: project.id, name: project.name }, secondProject] }));
    await page.goto(consentPage);
    const heading = page.locator(".oauth-consent").getByRole("heading", { name: "アプリのサインインを承認", exact: true });
    await expect(heading).toBeVisible();
    await expect.poll(() => page.locator(".oauth-consent-stage").evaluate(stage => stage.scrollWidth <= stage.clientWidth)).toBe(true);
    const controls = await page.locator(".login-utility-actions").boundingBox();
    const title = await heading.boundingBox();
    expect(title!.y).toBeGreaterThanOrEqual(controls!.y + controls!.height);
    await expect(page.locator(".oauth-consent")).toContainText("有効期間は 1 時間で、期限が来ると自動的に更新されます。30 日使用しなかった場合、またはサインインから 90 日が経過した場合は");
    const deny = await page.getByRole("button", { name: "拒否", exact: true }).boundingBox();
    const allow = await page.getByRole("button", { name: "許可", exact: true }).boundingBox();
    expect([deny!.y, deny!.height]).toEqual([allow!.y, allow!.height]);
    await capture(page, info, page.locator(".login-shell"), "native-client-consent-mobile-ja", "浏览器登录授权：手机日文", "viewport");
  });
});

test("native-client-sign-in lets a project user choose the project", async ({ page, api }, info) => {
  api.respond("GET", consentPath, consent({ project_selectable: true, projects: [{ id: project.id, name: project.name }, secondProject] }));
  decision(api, "approve", { project_id: secondProject.id }, approvedRedirect);
  await stubClientCallback(page);
  const card = await openConsent(page);
  await expect(card.locator(".oauth-consent-details")).toContainText(user.name);
  await card.getByRole("combobox", { name: "项目" }).selectOption(secondProject.id);
  await capture(page, info, card, "native-client-consent-choose-project", "浏览器登录授权：选择项目");
  await card.getByRole("button", { name: "允许", exact: true }).click();
  await expect(page).toHaveURL(approvedRedirect);
});

test.describe("native-client-sign-in when signed out", () => {
  test.use({ sessionUser: null });

  test("returns to the consent page after console sign-in", async ({ page, api }) => {
    api.respond("GET", "/api/admin/auth/identity-providers", { data: [{ id: "idp_ui_keycloak", name: "UI Keycloak", display_name: "UI Keycloak", provider_type: "oidc", icon_key: "keycloak" }] });
    api.respond("POST", "/api/admin/auth/login", { token: "ui-consent-session", user: member, expires_at: "2099-01-01T00:00:00Z" });
    api.respond("GET", consentPath, consent());
    await page.goto(consentPage);
    const sso = new URL(await page.getByRole("link", { name: "使用 UI Keycloak 登录" }).getAttribute("href") ?? "");
    expect(sso.searchParams.get("return_url")).toBe(`${configuration.frontendOrigin}${consentPage}`);
    await page.getByPlaceholder("请输入账号或邮箱").fill("ui-member");
    await page.getByPlaceholder("请输入密码").fill("synthetic-ui-password");
    await page.getByRole("button", { name: "登录控制台", exact: true }).click();
    await expect(page.locator(".oauth-consent")).toContainText("UI Desktop 请求登录你的 TokenHub 账号，用来调用模型。");
    await expect(page).toHaveURL(`${configuration.frontendOrigin}${consentPage}`);
  });
});

test("native-client-sign-in keys have no secret to use or rotate", async ({ page, api }, info) => {
  const apiKey: APIKey = { id: "key_ui_plain", name: "UI Plain Key", project_id: project.id, owner_user_id: user.id, status: "active", allowed_models: [], model_access_mode: "inherit", key_prefix: "sk_ui", key_suffix: "5678" };
  const signInKey: APIKey = { ...apiKey, id: "key_ui_sign_in", name: "UI Desktop (browser sign-in)", key_prefix: "oauth", key_suffix: "abcd", metadata: { oauth_client_id: "ui-desktop", oauth_grant_id: "grant_ui_abcd" } };
  api.respond("GET", "/api/admin/api-keys", { data: [apiKey, signInKey] });
  api.respond("GET", "/api/admin/users", { data: [user] });
  api.respond("GET", "/api/admin/resources/teams", { data: [] });
  api.respond("GET", "/api/admin/resources/project-members", { data: [] });
  await page.goto("/api-keys");
  const plainRow = page.getByRole("row").filter({ hasText: apiKey.name });
  const signInRow = page.getByRole("row").filter({ hasText: signInKey.name });
  await expect(plainRow.getByRole("button", { name: "轮换", exact: true })).toBeVisible();
  await expect(signInRow).toContainText("浏览器登录");
  await expect(signInRow).not.toContainText("oauth...abcd");
  await expect(signInRow.getByRole("button", { name: "轮换", exact: true })).toHaveCount(0);
  await expect(signInRow.getByRole("button", { name: "使用", exact: true })).toHaveCount(0);
  await expect(plainRow.getByRole("button", { name: "下载", exact: true })).toBeVisible();
  await expect(signInRow.getByRole("button", { name: "下载", exact: true })).toHaveCount(0);
  await capture(page, info, page.locator("table").first(), "native-client-sign-in-keys", "Key 管理：浏览器登录 Key");
});

test("native-client-sign-in clients are registered in settings", async ({ page, api }, info) => {
  const registered: AdminResource = { id: "ui-cli", kind: "native-clients", name: "UI CLI", status: "active", fields: { redirect_uri: "http://127.0.0.1/cli-callback" } };
  const clients = [registered];
  api.respond("GET", "/api/admin/resources/settings", { data: [{ id: "cfg_gateway", kind: "settings", name: "Gateway Base Settings", status: "active", fields: { provider_egress_mode: "inherit_environment" } }] });
  for (const path of ["providers", "provider-adapters", "plugins", "plugin-ui-manifest", "plugin-actions", "plugin-background-jobs", "resources/role-configs", "resources/identity-providers"]) {
    api.respond("GET", `/api/admin/${path}`, { data: [] });
  }
  api.respond("GET", "/api/admin/plugin-chain", { data: { hooks: [] } });
  api.respond("GET", "/api/admin/plugin-marketplace", { data: { available: true, plugins: [] } });
  api.define("GET", "/api/admin/resources/native-clients", () => ({ json: { data: structuredClone(clients) } }));
  api.define("POST", "/api/admin/resources/native-clients", input => {
    expect(input.body).toEqual({ id: "ui-desktop", name: "UI Desktop", status: "active", fields: { redirect_uri: "http://127.0.0.1/callback" } });
    const created = { ...(input.body as AdminResource), kind: "native-clients" };
    clients.push(created);
    return { status: 201, json: created };
  });
  await page.goto("/settings");
  await page.getByRole("tab", { name: "原生客户端", exact: true }).click();
  await expect(page.getByRole("row").filter({ hasText: registered.name })).toContainText("http://127.0.0.1/cli-callback");
  await page.getByRole("button", { name: "登记客户端", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: /^客户端 ID/ }).fill("ui-desktop");
  await dialog.getByRole("textbox", { name: /^名称/ }).fill("UI Desktop");
  await dialog.getByRole("textbox", { name: /^回调地址/ }).fill("http://127.0.0.1/callback");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  const createdRow = page.getByRole("row").filter({ hasText: "UI Desktop" });
  await expect(createdRow).toContainText("ui-desktop");
  await capture(page, info, page.locator("table").first(), "native-client-registrations", "系统设置：原生客户端登记");
});
