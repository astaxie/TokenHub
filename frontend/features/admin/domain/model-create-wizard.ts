export const customModelTemplateID = "__custom__";

export type ReferenceModelTemplate = {
  name: string;
  category?: string;
  family: string;
  modality: string;
  context_window?: number;
  input_price_usd_per_1m?: number;
  cache_read_price_usd_per_1m?: number;
  cache_write_price_usd_per_1m?: number;
  cache_write_5m_price_usd_per_1m?: number;
  cache_write_1h_price_usd_per_1m?: number;
  output_price_usd_per_1m?: number;
  embedding_price_usd_per_1m?: number;
  pricing_periods?: unknown[];
  input_modalities?: string[];
  output_modalities?: string[];
  capabilities?: string[];
  supported_parameters?: string[];
  metadata?: Record<string, string>;
};

const referenceModelSources = new Set(["tokenhub-standard-catalog", "public-provider-conf"]);

export function referenceModelTemplates<T extends ReferenceModelTemplate>(models: T[]) {
  return models
    .filter((model) => referenceModelSources.has(model.metadata?.source ?? ""))
    .filter((model) => model.metadata?.directory_role !== "external")
    .slice()
    .sort((left, right) => left.name.localeCompare(right.name));
}

export function filterReferenceModelTemplates<T extends ReferenceModelTemplate>(
  models: T[],
  query: string,
  category: string,
  categoryForModel: (model: T) => string = (model) => model.category ?? "",
) {
  const normalizedQuery = query.trim().toLowerCase();
  return referenceModelTemplates(models).filter((model) => {
    const modelCategoryKey = categoryForModel(model);
    if (category && category !== "all" && modelCategoryKey !== category) return false;
    if (!normalizedQuery) return true;
    return [model.name, model.family, model.category, modelCategoryKey, ...(model.capabilities ?? [])]
      .filter(Boolean)
      .join(" ")
      .toLowerCase()
      .includes(normalizedQuery);
  });
}

function formNumber(value?: number) {
  return value == null ? "" : String(value);
}

export function externalModelTemplateValues(model: ReferenceModelTemplate): Record<string, string> {
  return {
    name: model.name,
    pricing_mode: "custom",
    pricing_provider_model_id: "",
    category: model.category ?? "",
    family: model.family,
    modality: model.modality || "chat",
    context_window: formNumber(model.context_window),
    input_price_usd_per_1m: model.metadata?.pricing_status === "unverified" ? "" : formNumber(model.input_price_usd_per_1m),
    cache_read_price_usd_per_1m: formNumber(model.cache_read_price_usd_per_1m),
    cache_write_price_usd_per_1m: formNumber(model.cache_write_price_usd_per_1m),
    cache_write_5m_price_usd_per_1m: formNumber(model.cache_write_5m_price_usd_per_1m),
    cache_write_1h_price_usd_per_1m: formNumber(model.cache_write_1h_price_usd_per_1m),
    output_price_usd_per_1m: model.metadata?.pricing_status === "unverified" ? "" : formNumber(model.output_price_usd_per_1m),
    embedding_price_usd_per_1m: formNumber(model.embedding_price_usd_per_1m),
    search_unit_price_usd: model.metadata?.search_unit_price_usd ?? "",
    text_price_usd: model.metadata?.text_price_usd ?? "",
    text_price_quantum: model.metadata?.text_price_quantum ?? "",
    text_price_metric: model.metadata?.text_price_metric || "codepoint",
    context_tier_pricing_enabled: model.metadata?.context_tier_pricing_enabled ?? "false",
    context_tier_prices_usd: model.metadata?.context_tier_prices_usd ?? "",
    retrieval_pricing_confirmed: model.metadata?.retrieval_pricing_confirmed ?? "false",
    pricing_periods: model.pricing_periods?.length ? JSON.stringify(model.pricing_periods, null, 2) : "",
    capabilities: (model.capabilities ?? []).join(", "),
    supported_parameters: (model.supported_parameters ?? []).join(", "),
    input_modalities: (model.input_modalities?.length ? model.input_modalities : ["text"]).join(", "),
    output_modalities: (model.output_modalities ?? []).join(", "),
    description: model.metadata?.description ?? "",
    reasoning_effort_options: model.modality === "chat" ? model.metadata?.reasoning_effort_options ?? "" : "",
    reasoning_effort_default: model.modality === "chat" ? model.metadata?.reasoning_effort_default ?? "" : "",
    initial_provider_models: "",
    status: "active",
  };
}
