import { useState } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { type Model } from "../core/types";
import { emptyData } from "../domain/catalog";
import { type AppLanguage, setActiveLanguage, tx } from "../i18n/runtime";
import { modelPayload } from "../resources/payloads";
import { modelConfig } from "../resources/provider-model-config";
import { ModelCreateModal } from "./model-create-modal";
import { ModelDirectoryView } from "./model-directory";

const template: Model = {
  id: "template",
  name: "qwen-template",
  category: "qwen",
  family: "qwen",
  modality: "chat",
  status: "active",
  context_window: 32000,
  capabilities: ["chat", "tools"],
  input_price_usd_per_1m: 1,
  cache_write_price_usd_per_1m: 0,
  cache_write_5m_price_usd_per_1m: 0,
  cache_write_1h_price_usd_per_1m: 0,
  output_price_usd_per_1m: 2,
  pricing_periods: [{ timezone: "UTC", start_time: "00:00", end_time: "08:00", input_price_usd_per_1m: 0.5 }],
  metadata: { source: "tokenhub-standard-catalog" },
};

function fixture() {
  const data = emptyData();
  data.models = [template];
  data.providers = [{ id: "p", name: "Test Provider", type: "mock", priority: 1, status: "active", healthy: true }];
  data.providerModels = [{ id: "pm", provider_id: "p", upstream_model: "upstream-model", status: "active", call_supported: true }];
  return data;
}

function CreateHarness({ selected = template, templates = [selected], submitError = "", save = vi.fn() }: { selected?: Model; templates?: Model[]; submitError?: string; save?: (values: Record<string, string>) => void }) {
  const [values, setValues] = useState<Record<string, string>>({});
  const data = fixture();
  data.models = templates;
  return <ModelCreateModal config={modelConfig()} data={data} values={values} setValues={setValues} loading={false} onClose={vi.fn()} onSave={save} submitError={submitError} />;
}

async function selectTemplate() {
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /qwen-template/ }));
  await user.click(screen.getByRole("button", { name: "下一步：选择 Provider 模型" }));
  return user;
}

describe("Model creation progressive disclosure", () => {
  it("submits model metadata entered in the create wizard", async () => {
    const save = vi.fn();
    render(<CreateHarness save={save} />);
    const user = await selectTemplate();
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    await user.type(screen.getByLabelText("模型描述"), "General-purpose chat");
    await user.type(screen.getByLabelText(/^思考强度档位，逗号分隔/), "low,high");
    await user.type(screen.getByLabelText(/^默认思考强度/), "high");
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    expect(save).toHaveBeenCalledOnce();
    expect(modelPayload(save.mock.calls[0][0]).metadata).toMatchObject({
      description: "General-purpose chat",
      reasoning_effort_options: "low,high",
      reasoning_effort_default: "high",
    });
  });

  it("keeps a default effort entered before the options field is touched", async () => {
    const save = vi.fn();
    render(<CreateHarness save={save} />);
    const user = await selectTemplate();
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    await user.type(screen.getByLabelText(/^默认思考强度/), "high");
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    expect(save).toHaveBeenCalledOnce();
    expect(modelPayload(save.mock.calls[0][0]).metadata).toMatchObject({ reasoning_effort_default: "high" });
  });

  it("clears chat reasoning metadata when a different template is selected", async () => {
    const save = vi.fn();
    const embedding = { ...template, id: "embedding-template", name: "embedding-template", modality: "embedding", capabilities: ["embedding"] };
    render(<CreateHarness templates={[template, embedding]} save={save} />);
    const user = await selectTemplate();
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    await user.type(screen.getByLabelText("模型描述"), "chat only");
    await user.type(screen.getByLabelText(/^思考强度档位，逗号分隔/), "low,high");
    await user.type(screen.getByLabelText(/^默认思考强度/), "high");
    await user.click(screen.getByRole("button", { name: "重新选择" }));
    await user.click(screen.getByRole("button", { name: /embedding-template/ }));
    await user.click(screen.getByRole("button", { name: "下一步：选择 Provider 模型" }));
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    expect(save).toHaveBeenCalledOnce();
    const metadata = modelPayload(save.mock.calls[0][0]).metadata as Record<string, string>;
    expect(metadata.description).toBeUndefined();
    expect(metadata.reasoning_effort_options).toBeUndefined();
    expect(metadata.reasoning_effort_default).toBeUndefined();
  });

  it.each(["en", "ja", "ru"] as const)("localizes the editable metadata in %s", (language) => {
    setActiveLanguage(language);
    try {
      const keys = ["description", "reasoning_effort_options", "reasoning_effort_default"];
      const fields = modelConfig().fields.filter((field) => keys.includes(field.key));
      expect(fields).toHaveLength(3);
      const copy = fields.flatMap((field) => [field.label, field.help, field.key === "description" ? field.placeholder : undefined]).filter((value): value is string => Boolean(value));
      expect(copy).toHaveLength(6);
      for (const value of copy) expect(tx(value)).not.toBe(value);
    } finally {
      setActiveLanguage("zh-CN");
    }
  });

  it("keeps model identity, routes and prices visible while preserving folded template values", async () => {
    const save = vi.fn();
    render(<CreateHarness save={save} />);
    expect(screen.getByRole("dialog", { name: "新建对外模型" })).toHaveFocus();
    const user = await selectTemplate();
    expect(screen.getByRole("button", { name: "高级模型设置" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByLabelText("系列")).not.toBeVisible();
    expect(screen.getByLabelText("对外模型 ID")).toBeVisible();
    expect(screen.getByLabelText(/^对外输入价 USD\/1M/)).toBeVisible();
    expect(screen.getByLabelText(/^对外缓存写价 USD\/1M/)).not.toBeVisible();
    expect(screen.getByLabelText(/^对外 5 分钟缓存写价 USD\/1M/)).not.toBeVisible();
    expect(screen.getByLabelText(/^对外 1 小时缓存写价 USD\/1M/)).not.toBeVisible();
    expect(screen.getByLabelText(/^分时价格配置（JSON）/)).not.toBeVisible();
    expect(screen.getByRole("button", { name: "创建对外模型" })).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    expect(save).toHaveBeenCalledWith(expect.objectContaining({
      name: "qwen-template",
      family: "qwen",
      modality: "chat",
      context_window: "32000",
      capabilities: "chat, tools",
      input_price_usd_per_1m: "1",
      cache_write_price_usd_per_1m: "0",
      cache_write_5m_price_usd_per_1m: "0",
      cache_write_1h_price_usd_per_1m: "0",
      pricing_periods: JSON.stringify(template.pricing_periods, null, 2),
      initial_provider_models: "p|upstream-model",
    }));
  });

  it("allows advanced billing fields to be edited and saved after collapsing them again", async () => {
    const save = vi.fn();
    render(<CreateHarness save={save} />);
    const user = await selectTemplate();
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    const priceEdits = [
      { label: /^对外缓存写价 USD\/1M/, value: "0.25" },
      { label: /^对外 5 分钟缓存写价 USD\/1M/, value: "0.5" },
      { label: /^对外 1 小时缓存写价 USD\/1M/, value: "1" },
    ];
    const pricingPeriods = screen.getByLabelText(/^分时价格配置（JSON）/);
    expect(pricingPeriods).toHaveValue(JSON.stringify(template.pricing_periods, null, 2));
    for (const { label, value } of priceEdits) {
      const field = screen.getByLabelText(label);
      expect(field).toBeVisible();
      expect(field).toHaveValue(0);
      await user.clear(field);
      await user.type(field, value);
    }
    const periods = JSON.stringify([{ timezone: "UTC", start_time: "09:00", end_time: "17:00", input_price_usd_per_1m: 2 }]);
    await user.clear(pricingPeriods);
    await user.paste(periods);
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    expect(pricingPeriods).not.toBeVisible();
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    expect(save).toHaveBeenCalledWith(expect.objectContaining({
      cache_write_price_usd_per_1m: "0.25",
      cache_write_5m_price_usd_per_1m: "0.5",
      cache_write_1h_price_usd_per_1m: "1",
      pricing_periods: periods,
    }));
  });

  it("opens custom configuration and focuses the external model ID", async () => {
    const user = userEvent.setup();
    render(<CreateHarness />);
    await user.click(screen.getByRole("button", { name: /自定义对外模型/ }));
    await user.click(screen.getByRole("button", { name: "下一步：选择 Provider 模型" }));
    expect(screen.getByRole("button", { name: "高级模型设置" })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByLabelText("对外模型 ID")).toHaveFocus();
  });

  it("opens incomplete templates and focuses their missing required field", async () => {
    render(<CreateHarness selected={{ ...template, family: "" }} />);
    await selectTemplate();
    expect(screen.getByRole("button", { name: "高级模型设置" })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByLabelText("系列")).toHaveFocus();
  });

  it("reveals and focuses an invalid folded field instead of trapping form submission", async () => {
    const save = vi.fn();
    render(<CreateHarness save={save} />);
    const user = await selectTemplate();
    await user.click(screen.getByRole("checkbox", { name: "Test Provider / upstream-model" }));
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    await user.clear(screen.getByLabelText("系列"));
    await user.click(screen.getByRole("button", { name: "高级模型设置" }));
    await user.click(screen.getByRole("button", { name: "创建对外模型" }));
    await waitFor(() => expect(screen.getByLabelText("系列")).toHaveFocus());
    expect(screen.getByLabelText("系列")).toBeVisible();
    expect(screen.getByRole("alert")).toBeVisible();
    expect(save).not.toHaveBeenCalled();
  });

  it("preserves edits and reveals configuration when the server rejects submission", async () => {
    const view = render(<CreateHarness />);
    const user = await selectTemplate();
    await user.clear(screen.getByLabelText("对外模型 ID"));
    await user.type(screen.getByLabelText("对外模型 ID"), "custom-alias");
    view.rerender(<CreateHarness submitError="Synthetic model validation failure" />);
    expect(screen.getByRole("alert")).toHaveFocus();
    expect(screen.getByLabelText("系列")).toBeVisible();
    expect(screen.getByLabelText("对外模型 ID")).toHaveValue("custom-alias");
  });
});

function directory(readOnly = false) {
  const data = fixture();
  data.models = [
    { ...template, name: "published-model", capabilities: ["chat", "tools", "vision", "reasoning"], supported_parameters: ["temperature", "top_p", "max_tokens"], metadata: { directory_role: "external", endpoints: "chat/completions,anthropic" } },
    { ...template, name: "draft-model", metadata: { directory_role: "external" } },
  ];
  data.routes = [{ id: "r", model_name: "published-model", provider_id: "p", provider_model: "upstream-model", status: "active", priority: 1, weight: 100 }];
  data.providers.push({ id: "secondary", name: "Secondary Provider", type: "mock", priority: 2, status: "active", healthy: true });
  data.projects = [{ id: "internal", name: "Internal Project", status: "active" }];
  data.routes.push({ id: "r-secondary", model_name: "published-model", provider_id: "secondary", provider_model: "secondary-upstream-model", status: "disabled", priority: 2, weight: 100, project_scope: "include", project_ids: ["internal"] });
  const edit = vi.fn();
  render(<ModelDirectoryView api={{ baseURL: "", adminToken: "" }} config={modelConfig()} data={data} loading={false} readOnly={readOnly} onReload={vi.fn()} onCreateModel={vi.fn()} onOpenProviders={vi.fn()} onOpenRoutes={vi.fn()} onEditModel={edit} onDeleteModel={vi.fn()} />);
  return { edit };
}

describe("Compact model directory", () => {
  it.each<[AppLanguage, string, string, string, string]>([
    ["en", "View model details: published-model", "Routing policy: published-model", "More actions: published-model", "Model actions: published-model"],
    ["ja", "モデル詳細を表示：published-model", "ルーティングポリシー：published-model", "その他の操作：published-model", "モデルの操作：published-model"],
  ])("localizes complete dynamic action names in %s", async (language, detailsName, routingName, moreName, actionsName) => {
    const user = userEvent.setup();
    setActiveLanguage(language);
    directory();
    const row = screen.getByRole("row", { name: /published-model/ });
    expect(within(row).getByRole("button", { name: detailsName })).toBeVisible();
    expect(within(row).getByRole("button", { name: routingName })).toBeVisible();
    await user.click(within(row).getByRole("button", { name: moreName }));
    expect(screen.getByRole("group", { name: actionsName })).toBeVisible();
  });

  it("defaults to published models and keeps secondary actions behind an accessible menu", async () => {
    const user = userEvent.setup();
    const { edit } = directory();
    expect(screen.getAllByRole("columnheader")).toHaveLength(6);
    expect(screen.queryByText("draft-model")).not.toBeInTheDocument();
    const row = screen.getByRole("row", { name: /published-model/ });
    expect(within(row).getByText("已发布")).toBeVisible();
    expect(within(row).getByText("正常")).toBeVisible();
    expect(within(row).getByRole("button", { name: "编辑" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "下游费用对账单" })).not.toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: /更多操作/ }));
    expect(screen.getByRole("button", { name: "下游费用对账单" })).toHaveFocus();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(within(row).getByRole("button", { name: /更多操作/ })).toHaveFocus();
    await user.click(within(row).getByRole("button", { name: "编辑" }));
    expect(edit).toHaveBeenCalledWith(expect.objectContaining({ name: "published-model" }));
    await user.click(screen.getByRole("button", { name: "草稿/待映射" }));
    await user.click(screen.getByRole("button", { name: /更多操作/ }));
    expect(screen.getByRole("button", { name: "发布" })).toBeDisabled();
  });

  it("closes the model actions menu before opening a billing statement", async () => {
    Object.defineProperty(HTMLDialogElement.prototype, "showModal", { configurable: true, value: function(this: HTMLDialogElement) { this.setAttribute("open", ""); } });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: [] }))));
    const user = userEvent.setup();
    directory();
    const row = screen.getByRole("row", { name: /published-model/ });
    await user.click(within(row).getByRole("button", { name: /更多操作/ }));
    await user.click(screen.getByRole("button", { name: "下游费用对账单" }));
    expect(screen.queryByRole("group", { name: /模型操作/ })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "费用对账单" })).toBeVisible();
  });

  it("keeps upstream identities and management controls out of the read-only directory", () => {
    directory(true);
    expect(screen.getAllByRole("columnheader")).toHaveLength(4);
    expect(screen.queryByText("Test Provider")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /更多操作|新建对外模型|路由策略/ })).not.toBeInTheDocument();
    expect(screen.getByRole("row", { name: /published-model/ })).toHaveTextContent("当前账号可用");
  });

  it("opens complete model facts and every mapping by keyboard and restores focus on close", async () => {
    const user = userEvent.setup();
    directory();
    const trigger = screen.getByRole("button", { name: "查看模型详情：published-model" });
    trigger.focus();
    await user.keyboard("{Enter}");
    const dialog = screen.getByRole("dialog", { name: "模型详情" });
    expect(dialog).toHaveFocus();
    for (const value of ["vision", "reasoning", "chat/completions", "anthropic", "top_p", "max_tokens", "32,000", "upstream-model", "secondary-upstream-model"]) expect(within(dialog).getByText(value, { exact: true })).toBeVisible();
    expect(within(dialog).getByText(/Internal Project/)).toBeVisible();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "模型详情" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("provides complete capabilities in read-only details without exposing upstream mappings", async () => {
    const user = userEvent.setup();
    directory(true);
    await user.click(screen.getByRole("button", { name: "查看模型详情：published-model" }));
    const dialog = screen.getByRole("dialog", { name: "模型详情" });
    expect(within(dialog).getByText("reasoning")).toBeVisible();
    expect(within(dialog).getByText("anthropic")).toBeVisible();
    expect(within(dialog).getByText("max_tokens")).toBeVisible();
    expect(within(dialog).queryByRole("region", { name: "全部上游映射" })).not.toBeInTheDocument();
    expect(dialog).not.toHaveTextContent("Secondary Provider");
    expect(dialog).not.toHaveTextContent("upstream-model");
    expect(dialog).not.toHaveTextContent("Internal Project");
  });
});
