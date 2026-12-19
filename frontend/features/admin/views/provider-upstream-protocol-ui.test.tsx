import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ProviderTypeOption } from "../shared/ui";
import { ProviderAdvancedFields } from "./provider-editor-sections";
import { ProviderAPIQuickConnect } from "./provider-api-quick-connect";

const providerTypeOptions: ProviderTypeOption[] = [
  { value: "openai_compatible", label: "OpenAI-Compatible API", supportsCustomHeaders: true },
  { value: "anthropic", label: "Claude / Anthropic", supportsCustomHeaders: true },
  { value: "gemini", label: "Google Gemini", supportsCustomHeaders: true },
];

describe("Provider upstream protocol field", () => {
  it("offers explicit chat and responses protocols and updates the draft", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    render(<ProviderAdvancedFields
      accountIntegration={false}
      creating={false}
      idReadOnly
      providerTypeOptions={providerTypeOptions}
      values={{ id: "prv_test", name: "Test", type: "openai_compatible", upstream_protocol: "" }}
      onUpdate={onUpdate}
    />);

    const protocol = screen.getByRole("combobox", { name: "上游协议" });
    expect(protocol).toHaveValue("");
    expect(Array.from(protocol.querySelectorAll("option")).map(option => option.textContent)).toEqual([
      "自动（按渠道类型）",
      "OpenAI Chat Completions",
      "OpenAI Responses",
    ]);
    await user.selectOptions(protocol, "openai_responses");
    expect(onUpdate).toHaveBeenCalledWith("upstream_protocol", "openai_responses");

    onUpdate.mockClear();
    await user.selectOptions(screen.getByRole("combobox", { name: "渠道商类型" }), "anthropic");
    expect(onUpdate).toHaveBeenCalledWith("type", "anthropic");
    expect(onUpdate).toHaveBeenCalledWith("upstream_protocol", "");
  });

  it("offers the upstream protocol in the API provider creation advanced settings", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    render(<ProviderAPIQuickConnect
      api={{ baseURL: "http://localhost:8080", adminToken: "test-admin-token" }}
      catalogID="custom"
      modelCount={0}
      models={[]}
      modelsLoading={false}
      modelsError=""
      modelQuery=""
      selectedModelCount={0}
      selectedModels={{}}
      activeTab="connect"
      values={{ id: "", name: "Test", type: "openai_compatible", base_url: "", api_key: "", priority: "10", upstream_protocol: "" }}
      onModelQueryChange={vi.fn()}
      onModelToggle={vi.fn()}
      onReloadModels={vi.fn()}
      onTabChange={vi.fn()}
      onUpdate={onUpdate}
      providerTypeOptions={providerTypeOptions}
    />);

    await user.click(screen.getByText("高级连接设置"));
    const protocol = screen.getByRole("combobox", { name: "上游协议" });
    expect(protocol).toHaveValue("");
    await user.selectOptions(protocol, "openai_responses");
    expect(onUpdate).toHaveBeenCalledWith("upstream_protocol", "openai_responses");

    onUpdate.mockClear();
    await user.selectOptions(screen.getByRole("combobox", { name: "渠道商类型" }), "anthropic");
    expect(onUpdate).toHaveBeenCalledWith("type", "anthropic");
    expect(onUpdate).toHaveBeenCalledWith("upstream_protocol", "");
  });

  it("shows the fixed protocol for native Anthropic and Gemini providers", () => {
    const { rerender } = render(<ProviderAdvancedFields
      accountIntegration={false}
      creating={false}
      idReadOnly
      providerTypeOptions={providerTypeOptions}
      values={{ id: "prv_test", name: "Test", type: "anthropic", upstream_protocol: "" }}
      onUpdate={vi.fn()}
    />);
    const anthropic = screen.getByRole("combobox", { name: "上游协议" });
    expect(anthropic).toBeDisabled();
    expect(anthropic).toHaveValue("anthropic_messages");

    rerender(<ProviderAdvancedFields
      accountIntegration={false}
      creating={false}
      idReadOnly
      providerTypeOptions={providerTypeOptions}
      values={{ id: "prv_test", name: "Test", type: "gemini", upstream_protocol: "" }}
      onUpdate={vi.fn()}
    />);
    const gemini = screen.getByRole("combobox", { name: "上游协议" });
    expect(gemini).toBeDisabled();
    expect(gemini).toHaveValue("gemini");
  });
});
