import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { languageStorageKey, oauthBaseURLStorageKey, sessionStorageKey } from "../core/types";
import { AdminConsole } from "./admin-console";

vi.mock("next/navigation", () => ({
  usePathname: () => "/overview",
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

const baseURL = "http://localhost:8080";
const codeVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";

beforeEach(() => {
  window.localStorage.clear();
  window.localStorage.setItem(languageStorageKey, "zh-CN");
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/overview");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data: [] })));
});

describe("AdminConsole OAuth bootstrap", () => {
  it.each(["provider_error", "token_exchange_failed", "userinfo_failed", "user_sync_failed", "session_failed", "gateway_identity_conflict"])(
    "preserves the %s callback failure after cleaning the URL",
    async (error) => {
      window.sessionStorage.setItem(oauthBaseURLStorageKey, JSON.stringify({ baseURL, codeVerifier }));
      window.history.replaceState(null, "", `/overview#oauth_error=${error}`);

      render(<AdminConsole defaultBaseURL={baseURL} />);

      expect(await screen.findByText("OAuth 登录失败")).toBeVisible();
      expect(window.location.hash).toBe("");
      expect(window.sessionStorage.getItem(oauthBaseURLStorageKey)).toBeNull();
      expect(window.sessionStorage.getItem(sessionStorageKey)).toBeNull();
    },
  );

  it("shows an unexpected callback without exchanging its code", async () => {
    window.history.replaceState(null, "", "/overview#oauth_code=unexpected-test-code");

    render(<AdminConsole defaultBaseURL={baseURL} />);

    expect(await screen.findByText("OAuth 登录失败")).toBeVisible();
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(vi.mocked(fetch).mock.calls.every(([input]) => String(input).endsWith("/auth/identity-providers"))).toBe(true);
    expect(window.location.hash).toBe("");
  });
});
