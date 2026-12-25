import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const { providers } = JSON.parse(await readFile(new URL("../data/provider-catalog.json", import.meta.url), "utf8"));

function offer(provider, id) {
  const model = providers[provider].models.find(m => m.id === id);
  assert.ok(model, `${provider}/${id} missing`);
  return model;
}

test("December retirements apply only to the named offers", () => {
  for (const id of ["hy3", "hy3-preview", "hy3-202608"]) {
    const meta = offer("tencent-token-plan-hy-personal", id).metadata;
    assert.equal(meta.shutdown_date, "2026-12-30");
    assert.equal(meta.shutdown_at, undefined);
  }
  for (const id of ["DeepSeek-V3", "DeepSeek-R1", "DeepSeek-V3.1-Terminus"]) {
    for (const prefix of ["", "Pro/"]) {
      assert.equal(offer("siliconflow", prefix + "deepseek-ai/" + id).metadata.shutdown_date, "2027-01-08");
    }
    assert.equal(offer("siliconflow-com", "deepseek-ai/" + id).metadata?.shutdown_date, undefined);
  }
  for (const id of ["step-tts-2", "stepaudio-2.5-realtime"]) {
    const meta = offer("stepfun", id).metadata;
    assert.equal(meta.planned_shutdown_date, "2026-12-24");
    assert.equal(meta.shutdown_date, undefined);
    assert.equal(offer("stepfun-global", id).metadata?.planned_shutdown_date, undefined);
  }
  assert.equal(offer("stepfun-plan", "step-router-v1").metadata.lifecycle_status, "retired");
  assert.equal(offer("azure", "gpt-4o").metadata.shutdown_date, undefined);
  assert.equal(offer("openrouter", "openai/gpt-4o-2024-05-13").metadata.shutdown_date, "2027-01-13");
  assert.equal(offer("togetherai", "Qwen/Qwen3.7-Max").metadata.shutdown_date, "2027-01-04");
});

test("Claude native contracts stay separate from hosted and batch offers", () => {
  for (const [id, input, output, effort] of [
    ["claude-opus-5-6", 4, 20, "medium"], ["claude-sonnet-5-6", 2, 10, "medium"], ["claude-fable-5-2", 8, 40, "high"],
  ]) {
    const row = offer("anthropic", id);
    assert.deepEqual(row.limit, { context: 1000000, output: 128000 });
    assert.equal(row.cost.input, input);
    assert.equal(row.cost.output, output);
    assert.equal(row.metadata.reasoning_effort_default, effort);
    assert.equal(row.metadata.thinking_can_disable, "false");
    assert.equal(row.metadata.tool_choice_allowed, "auto,none");
    for (const [provider, other] of [["amazon-bedrock", "global.anthropic." + id], ["google-vertex-anthropic", id]]) {
      assert.equal(offer(provider, other).metadata.call_support, "unsupported");
      assert.equal(offer(provider, other).cost, undefined);
    }
  }
  for (const [provider, suffix] of [["openrouter", ":batch"], ["vercel", "-batch"]]) {
    const batch = offer(provider, "anthropic/claude-opus-5.6" + suffix);
    assert.equal(batch.metadata.service_tier, "batch");
    assert.equal(JSON.parse(batch.metadata.original_prices).input, 2);
    assert.equal(batch.cost, undefined);
  }
});

test("multimodal, time-based and tiered charges stay out of flat token costs", () => {
  const policy = offer("google", "gemini-4-neon").metadata;
  assert.equal(policy.cache_write_effective_from, "2027-01-12");
  assert.equal(JSON.parse(policy.cache_write_policy).eligible_write_multiplier, 1.25);
  assert.equal(JSON.parse(offer("google", "gemini-nano-banana-3").metadata.original_prices).output_image, 30);
  assert.equal(offer("mistral", "voxtral-mini-tts-3-1").metadata.original_unit, "per_million_characters");
  assert.equal(offer("mistral", "voxtral-mini-transcribe-realtime-3-1").metadata.original_unit, "per_audio_minute");
  for (const id of ["doubao-seed-2-2-turbo-261215", "coze-2-2-turbo-261215", "doubao-seed-evolving"]) {
    const model = offer("doubao", id);
    const rates = JSON.parse(model.metadata.original_prices);
    assert.equal(rates.input_audio, 45);
    assert.equal(rates.input, 3);
    assert.equal(model.cost, undefined);
  }
  const cyber = offer("openai", "gpt-6.2-cyber");
  assert.equal(cyber.metadata.availability, "restricted");
  assert.equal(cyber.metadata.call_support, "unsupported");
  assert.equal(JSON.parse(cyber.metadata.pricing_tiers)[1].min_input_tokens, 272001);
  assert.equal(cyber.cost, undefined);
});

test("Kimi and regional catalogs retain distinct IDs, prices and access requirements", () => {
  assert.equal(offer("kimi-for-coding", "k3.2-flash").metadata.thinking_can_disable, "false");
  assert.equal(offer("kimi-for-coding", "k3.2-flash").metadata.billing_mode, "subscription");
  for (const key of ["volcengine-agent-plan", "volcengine-coding-plan"]) {
    assert.equal(offer(key, "kimi-k3.2-flash").metadata.call_support, "unsupported");
    assert.equal(offer(key, "coze-2.2-turbo").metadata.output_limit_label, "256K");
  }
  for (const [provider, currency] of [["alibaba-cn", "CNY"], ["alibaba", "USD"]]) {
    const model = offer(provider, "deepseek-v4.1-flash-1214");
    assert.equal(model.metadata.original_currency, currency);
    assert.equal(model.cost, undefined);
  }
  assert.equal(offer("tencent-token-plan-general-personal", "hy4-flash").metadata.billing_unit, "plan_points");
  assert.equal(offer("tencent-tokenhub", "hy4-flash").metadata.original_currency, "CNY");
});
