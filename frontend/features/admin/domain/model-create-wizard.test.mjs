import assert from "node:assert/strict";
import test from "node:test";
import { importTypeScript } from "./typescript-test-loader.mjs";

const {
  externalModelTemplateValues,
  filterReferenceModelTemplates,
  referenceModelTemplates,
} = await importTypeScript(new URL("./model-create-wizard.ts", import.meta.url));

const models = [
  {
    name: "qwen-max",
    category: "qwen",
    family: "qwen",
    modality: "chat",
    context_window: 32768,
    input_price_usd_per_1m: 1.2,
    output_price_usd_per_1m: 6,
    capabilities: ["chat", "tools"],
    supported_parameters: ["temperature"],
    metadata: { source: "tokenhub-standard-catalog" },
  },
  {
    name: "gpt-reference",
    category: "gpt",
    family: "gpt",
    modality: "chat",
    metadata: { source: "public-provider-conf" },
  },
  {
    name: "already-external",
    category: "gpt",
    family: "gpt",
    modality: "chat",
    metadata: { source: "tokenhub-standard-catalog", directory_role: "external" },
  },
  {
    name: "custom-record",
    category: "custom",
    family: "custom",
    modality: "chat",
    metadata: { source: "manual" },
  },
];

test("reference model templates expose only unpublished built-in catalog models", () => {
  assert.deepEqual(referenceModelTemplates(models).map((model) => model.name), ["gpt-reference", "qwen-max"]);
  assert.deepEqual(filterReferenceModelTemplates(models, "QWEN", "qwen").map((model) => model.name), ["qwen-max"]);
});

test("a reference template pre-fills the external model contract", () => {
  assert.deepEqual(externalModelTemplateValues(models[0]), {
    name: "qwen-max",
    pricing_mode: "custom",
    pricing_provider_model_id: "",
    category: "qwen",
    family: "qwen",
    modality: "chat",
    context_window: "32768",
    input_price_usd_per_1m: "1.2",
    cache_read_price_usd_per_1m: "",
    cache_write_price_usd_per_1m: "",
    cache_write_5m_price_usd_per_1m: "",
    cache_write_1h_price_usd_per_1m: "",
    output_price_usd_per_1m: "6",
    embedding_price_usd_per_1m: "",
    search_unit_price_usd: "",
    text_price_usd: "",
    text_price_quantum: "",
    text_price_metric: "codepoint",
    retrieval_pricing_confirmed: "false",
    tool_call_billing_enabled: "false",
    tool_call_prices_usd: "",
    pricing_periods: "",
    capabilities: "chat, tools",
    supported_parameters: "temperature",
    input_modalities: "text",
    output_modalities: "",
    description: "",
    reasoning_effort_options: "",
    reasoning_effort_default: "",
    initial_provider_models: "",
    status: "active",
  });
});

test("retrieval template prices preserve explicit free and native unit values", () => {
  const values = externalModelTemplateValues({ name: "rerank", family: "cohere", modality: "rerank", metadata: { search_unit_price_usd: "0.002", retrieval_pricing_confirmed: "true" } });
  assert.equal(values.search_unit_price_usd, "0.002");
  assert.equal(values.retrieval_pricing_confirmed, "true");
});

test("a reference template preserves configured per-call tool prices", () => {
  const values = externalModelTemplateValues({
    name: "tool-chat",
    family: "custom",
    modality: "chat",
    metadata: {
      tool_call_billing_enabled: "true",
      tool_call_prices_usd: '{"web_search_call":"0.03","tool_search":"0.005"}',
    },
  });
  assert.equal(values.tool_call_billing_enabled, "true");
  assert.equal(values.tool_call_prices_usd, '{"web_search_call":"0.03","tool_search":"0.005"}');
});

test("speech template prices preserve an explicit zero rate and its character unit", () => {
  const values = externalModelTemplateValues({
    name: "speech", family: "test", modality: "audio",
    metadata: { text_price_usd: "0", text_price_quantum: "10000", text_price_metric: "cjk_double" },
  });
  assert.equal(values.text_price_usd, "0");
  assert.equal(values.text_price_quantum, "10000");
  assert.equal(values.text_price_metric, "cjk_double");
});

test("unverified reference prices require explicit client pricing", () => {
  const values = externalModelTemplateValues({ name: "regional-model", family: "test", modality: "chat", input_price_usd_per_1m: 0, output_price_usd_per_1m: 0, metadata: { pricing_status: "unverified" } });
  assert.equal(values.input_price_usd_per_1m, "");
  assert.equal(values.output_price_usd_per_1m, "");
});

test("switching templates clears chat-only reasoning metadata", () => {
  const chat = externalModelTemplateValues({
    name: "chat", family: "chat", modality: "chat",
    metadata: { description: "chat model", reasoning_effort_options: "low,high", reasoning_effort_default: "high" },
  });
  const embedding = externalModelTemplateValues({ name: "embedding", family: "embedding", modality: "embedding" });
  assert.equal(chat.description, "chat model");
  assert.equal(chat.reasoning_effort_options, "low,high");
  assert.equal(embedding.description, "");
  assert.equal(embedding.reasoning_effort_options, "");
  assert.equal(embedding.reasoning_effort_default, "");
});
