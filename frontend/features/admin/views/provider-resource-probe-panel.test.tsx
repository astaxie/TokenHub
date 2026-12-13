import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setActiveLanguage } from "../i18n/runtime";
import { ProviderResourceProbePanel } from "./provider-resource-probe-panel";

describe("ProviderResourceProbePanel", () => {
  afterEach(() => {
    setActiveLanguage("en");
    vi.unstubAllGlobals();
  });

  it("runs a non-Codex provider resource probe from plugin metadata", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify({
      data: {
        model: "kimi-fast",
        output_text: "pong",
        latency_ms: 25,
        usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
      },
    }), { status: 200, headers: { "content-type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    setActiveLanguage("zh-CN");

    render(
      <ProviderResourceProbePanel
        api={{ baseURL: "http://localhost:8080", adminToken: "admin-token" }}
        accountCatalogErrors={{}}
        accountCatalogLoading={false}
        accountResources={[resource()]}
        pluginActions={[
          {
            plugin_id: "tokenhub.provider.kimi",
            action_id: "kimi.wrong.probe.run",
            kind: "test",
            capability: "probe.run",
            subject: "kimi_subscription",
            metadata: {
              default_payload_json: `{"model":"wrong-model"}`,
              probe_fields: "model,prompt",
              provider_resource_type: "kimi_other_account",
            },
          },
          {
            plugin_id: "tokenhub.provider.kimi",
            action_id: "kimi.probe.run",
            kind: "test",
            capability: "probe.run",
            subject: "kimi_subscription",
            metadata: {
              default_payload_json: `{"model":"kimi-fast"}`,
              probe_fields: "model,prompt",
              provider_resource_type: "kimi_subscription_account",
            },
          },
        ]}
        providerType="kimi_subscription"
        selectedAccountCatalog={{
          id: "kimi-subscription",
          name: "Kimi Subscription",
          display_name: "Kimi Subscription",
          type: "kimi_subscription",
          models_count: 1,
          source: "test",
          models: [{ id: "kimi-fast", name: "kimi-fast" }],
        }}
        selectedAccountID="rsrc_kimi"
        selectedAccountResources={[resource()]}
      />,
    );

    await user.type(screen.getByLabelText("真实提示词"), "ping");
    await user.click(screen.getByRole("button", { name: "发送真实测试" }));

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
    const [input, init] = fetchMock.mock.calls[0] as [RequestInfo | URL, RequestInit | undefined];
    expect(String(input)).toBe("http://localhost:8080/api/admin/plugins/tokenhub.provider.kimi/actions/kimi.probe.run");
    expect(JSON.parse(String(init?.body))).toMatchObject({
      provider_id: "prv_kimi",
      resource_id: "rsrc_kimi",
      model: "kimi-fast",
      prompt: "ping",
    });
    expect(await screen.findByText("pong")).toBeInTheDocument();
  });

  it("submits only reasoning levels shared by the selected model and the probe action", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, _init?: RequestInit) =>
      Response.json({ data: { output_text: "pong" } }));
    vi.stubGlobal("fetch", fetchMock);
    setActiveLanguage("zh-CN");
    const account = { ...resource(), resource_type: "openai_subscription" };
    render(
      <ProviderResourceProbePanel
        api={{ baseURL: "http://localhost:8080", adminToken: "admin-token" }}
        accountCatalogErrors={{}}
        accountCatalogLoading={false}
        accountResources={[account]}
        pluginActions={[{
          plugin_id: "tokenhub.provider.openai-codex",
          action_id: "openai_codex.probe.run",
          kind: "test",
          capability: "probe.run",
          subject: "openai_codex",
          metadata: {
            ui_default_model: "gpt-5.6-luna",
            probe_fields: "model,reasoning_effort,prompt",
            probe_reasoning_efforts: "none,minimal,low,medium,high,xhigh,max",
            provider_resource_type: account.resource_type,
          },
        }]}
        providerType="openai_codex"
        selectedAccountCatalog={{
          id: "openai-codex", name: "Codex", display_name: "Codex", type: "openai_codex",
          models_count: 4, source: "openai-codex-live",
          models: [
            { id: "gpt-6.3-astra", name: "Astra", metadata: { supported_reasoning_levels: "low,medium,high,xhigh,max,ultra,persistent" } },
            { id: "limited", name: "Limited", metadata: { supported_reasoning_levels: "low,high,persistent", default_reasoning_level: "persistent" } },
            { id: "legacy", name: "Legacy", metadata: { supported_reasoning_levels: "" } },
            { id: "unsupported", name: "Unsupported", metadata: { supported_reasoning_levels: "persistent" } },
          ],
        }}
        selectedAccountID={account.id}
        selectedAccountResources={[account]}
      />,
    );
    expect(screen.getByLabelText("模型")).toHaveValue("gpt-6.3-astra");
    expect(screen.queryByRole("option", { name: "persistent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "ultra" })).not.toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("推理强度"), "max");
    await user.selectOptions(screen.getByLabelText("模型"), "limited");
    expect(screen.getByLabelText("推理强度")).toHaveValue("low");
    await user.type(screen.getByLabelText("真实提示词"), "ping");
    const send = screen.getByRole("button", { name: "发送真实测试" });
    await user.click(send);
    expect(await screen.findByText("pong")).toBeInTheDocument();
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toMatchObject({ model: "limited", reasoning_effort: "low" });
    await user.selectOptions(screen.getByLabelText("模型"), "unsupported");
    expect(send).toBeDisabled();
    await user.selectOptions(screen.getByLabelText("模型"), "legacy");
    expect(screen.getByLabelText("推理强度")).toHaveValue("medium");
    expect(send).toBeEnabled();
    fetchMock.mockRejectedValueOnce(new Error("Probe failed"));
    await user.click(send);
    await waitFor(() => expect(screen.queryByText("pong")).not.toBeInTheDocument());
    expect(screen.getByText(/Probe failed/)).toBeVisible();
  });

  it.each([
    ["low", "high", false],
    ["", "low,medium", true],
  ] as const)("intersects account efforts %s and %s before probing", (left, right, enabled) => {
    setActiveLanguage("zh-CN");
    const resources = [resource(), { ...resource(), id: "second" }];
    const catalog = (levels: string) => ({
      id: "probe", type: "test", name: "test", display_name: "test", models_count: 1, source: "test",
      models: [{ id: "model", name: "model", metadata: { supported_reasoning_levels: levels } }],
    });
    render(
      <ProviderResourceProbePanel
        api={{ baseURL: "http://localhost:8080", adminToken: "admin-token" }}
        accountCatalogs={{ [resources[0].id]: catalog(left), second: catalog(right) }}
        accountCatalogErrors={{}} accountCatalogLoading={false} accountResources={resources}
        pluginActions={[{
          plugin_id: "test", action_id: "probe", kind: "test", capability: "probe.run", subject: "test",
          metadata: { probe_fields: "model,reasoning_effort", probe_reasoning_efforts: "low,medium,high" },
        }]}
        providerType="test" selectedAccountCatalog={catalog("")}
        selectedAccountID="all" selectedAccountResources={resources}
      />,
    );
    const send = screen.getByRole("button", { name: "测试全部账号" });
    if (enabled) {
      expect(screen.getByLabelText("推理强度")).toHaveValue("medium");
      expect(send).toBeEnabled();
    } else {
      expect(screen.getByText("所选账号没有可用于测试的共同推理档位。")).toBeVisible();
      expect(send).toBeDisabled();
    }
  });

  it("localizes probe result labels and formats metrics for the selected language", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({
      data: {
        model: "kimi-fast",
        speed: "fast",
        upstream_service_tier: "priority",
        latency_ms: 1234,
        usage: { prompt_tokens: 1234, completion_tokens: 56, total_tokens: 1290 },
      },
    }), { status: 200, headers: { "content-type": "application/json" } })));
    setActiveLanguage("en");

    render(
      <ProviderResourceProbePanel
        api={{ baseURL: "http://localhost:8080", adminToken: "admin-token" }}
        accountCatalogErrors={{}}
        accountCatalogLoading={false}
        accountResources={[resource()]}
        pluginActions={[{
          plugin_id: "tokenhub.provider.kimi",
          action_id: "kimi.probe.run",
          kind: "test",
          capability: "probe.run",
          subject: "kimi_subscription",
          metadata: {
            default_payload_json: `{"model":"kimi-fast"}`,
            probe_fields: "model,prompt",
            provider_resource_type: "kimi_subscription_account",
          },
        }]}
        providerType="kimi_subscription"
        selectedAccountCatalog={{
          id: "kimi-subscription",
          name: "Kimi Subscription",
          display_name: "Kimi Subscription",
          type: "kimi_subscription",
          models_count: 1,
          source: "test",
          models: [{ id: "kimi-fast", name: "kimi-fast" }],
        }}
        selectedAccountID="rsrc_kimi"
        selectedAccountResources={[resource()]}
      />,
    );

    await user.type(screen.getByLabelText("Live prompt"), "ping");
    await user.click(screen.getByRole("button", { name: "Send Live Test" }));

    expect(await screen.findByText("Request Speed")).toBeInTheDocument();
    expect(screen.getByText("Upstream Service Tier")).toBeInTheDocument();
    expect(screen.getByText("Duration")).toBeInTheDocument();
    expect(screen.getByText("1,234 ms")).toBeInTheDocument();
    expect(screen.getByText("1,234")).toBeInTheDocument();
    expect(screen.getByText("1,290")).toBeInTheDocument();
  });
});

function resource() {
  return {
    id: "rsrc_kimi",
    provider_id: "prv_kimi",
    name: "Kimi Account",
    resource_type: "kimi_subscription_account",
    status: "active",
    healthy: true,
    priority: 1,
    weight: 100,
  };
}
