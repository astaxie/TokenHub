export const providerUpstreamProtocolOptionKey = "upstream_protocol";

const openAICompatibleProviderTypes = new Set([
  "openai",
  "openai_compatible",
  "deepseek",
  "qwen",
  "local",
  "kronk",
]);

export type ProviderUpstreamProtocolOption = {
  value: string;
  label: string;
};

export function normalizeProviderUpstreamProtocol(value?: string) {
  return (value ?? "").trim().toLowerCase().replaceAll("-", "_");
}

export function providerUpstreamProtocolFormValues(options: Record<string, string> = {}) {
  return {
    [providerUpstreamProtocolOptionKey]: options[providerUpstreamProtocolOptionKey] ?? "",
  };
}

export function providerUpstreamProtocolSelectOptions(providerType: string): ProviderUpstreamProtocolOption[] {
  const normalizedType = (providerType ?? "").trim().toLowerCase();
  if (openAICompatibleProviderTypes.has(normalizedType)) {
    return [
      { value: "", label: "自动（按渠道类型）" },
      { value: "openai_chat", label: "OpenAI Chat Completions" },
      { value: "openai_responses", label: "OpenAI Responses" },
    ];
  }
  if (normalizedType === "anthropic") {
    return [{ value: "anthropic_messages", label: "Anthropic Messages" }];
  }
  if (normalizedType === "gemini") {
    return [{ value: "gemini", label: "Gemini" }];
  }
  return [];
}

export function providerUpstreamProtocolValue(providerType: string, value?: string) {
  const options = providerUpstreamProtocolSelectOptions(providerType);
  const normalized = normalizeProviderUpstreamProtocol(value);
  if (normalized === "" && options.length === 1) return options[0].value;
  return options.some((option) => option.value === normalized) ? normalized : "";
}

export function providerUpstreamProtocolPayload(values: Record<string, string>, providerType?: string) {
  const normalized = normalizeProviderUpstreamProtocol(values[providerUpstreamProtocolOptionKey]);
  if (providerType !== undefined) {
    const options = providerUpstreamProtocolSelectOptions(providerType);
    return {
      [providerUpstreamProtocolOptionKey]: options.some((option) => option.value === normalized) ? normalized : "",
    };
  }
  return {
    [providerUpstreamProtocolOptionKey]: normalized,
  };
}
