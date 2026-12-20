import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const { providers } = JSON.parse(await readFile(new URL("../data/provider-catalog.json", import.meta.url), "utf8"));
const offer = (provider, id) => {
  const model = providers[provider].models.find(item => item.id === id);
  assert.ok(model, `${provider}/${id}: missing offer`);
  return model;
};

test("Gemini Developer aliases redirect at current prices while Vertex offers retire", () => {
  for (const [id, target] of [["gemini-2.5-pro", "gemini-3.8-flash"], ["gemini-2.5-flash", "gemini-3.5-flash-lite"]]) {
    const direct = offer("google", id);
    assert.equal(direct.metadata.lifecycle_status, "redirected");
    assert.equal(direct.metadata.replacement_model, target);
    assert.equal(direct.metadata.redirect_date, "2026-12-01");
    assert.equal(direct.metadata.shutdown_at, undefined);
    assert.equal(direct.cost, undefined);
    assert.equal(direct.temperature, false);
    assert.equal(direct.metadata.call_support, "unsupported");
    assert.equal(direct.reasoning_options, undefined);
    assert.equal(direct.metadata.upstream_reasoning_effort_parameter, "thinking_level");
    const vertex = offer("google-vertex", id);
    assert.equal(vertex.metadata.lifecycle_status, "retired");
    assert.equal(vertex.metadata.shutdown_date, "2026-10-20");
    assert.equal(vertex.metadata.redirect_date, undefined);
    assert.equal(offer("openrouter", `google/${id}`).metadata?.shutdown_date, undefined);
  }
  const vertexLite = offer("google-vertex", "gemini-2.5-flash-lite");
  assert.equal(vertexLite.metadata.shutdown_date, "2026-10-20");
  assert.equal(vertexLite.metadata.lifecycle_status, "retired");
  const argon = offer("google", "gemini-4-argon");
  assert.equal(argon.metadata.lifecycle_status, "redirected");
  assert.equal(argon.metadata.replacement_model, "gemini-4-carbon");
  assert.equal(argon.metadata.shutdown_at, undefined);
  assert.equal(offer("google", "gemini-omni-1.1-flash").metadata.redirect_date, "2026-12-10");
  assert.equal(argon.metadata.redirect_date, "2026-12-15");
  assert.equal(argon.metadata.shutdown_date, undefined);
  assert.equal(offer("google-vertex", "gemini-4-argon").metadata.redirect_date, undefined);
  for (const id of ["gemini-2.5-flash-preview-tts", "gemini-2.5-pro-preview-tts"]) {
    const tts = offer("google", id);
    assert.equal(tts.metadata.shutdown_date, "2027-01-30");
    assert.equal(tts.metadata.shutdown_at, undefined);
    assert.equal(tts.metadata.call_support, "unsupported");
  }
});

test("conditional Tencent migrations preserve the scope and calendar precision", () => {
  for (const provider of ["tencent-token-plan-enterprise-pro", "tencent-token-plan-general-personal", "tencent-token-plan-hy-personal"]) {
    const prior = offer(provider, "hy4-preview");
    assert.equal(prior.metadata.shutdown_at, "2026-12-07T00:00:00+08:00");
    assert.equal(prior.metadata.replacement_model, "hy4");
    assert.match(prior.metadata.lifecycle_note, /eligible Token Plan key/);
    assert.equal(offer(provider, "hy4").cost, undefined);
  }
  const hy4Payg = offer("tencent-tokenhub", "hy4-preview");
  assert.equal(hy4Payg.metadata.billing_mode, "payg");
  assert.match(hy4Payg.metadata.lifecycle_note, /pay-as-you-go enabled/);
  assert.equal(hy4Payg.metadata.replacement_model, "hy4");
  const flashPayg = offer("tencent-tokenhub", "deepseek/deepseek-v4-flash");
  assert.equal(flashPayg.metadata.shutdown_at, "2026-12-10T00:00:00+08:00");
  assert.match(flashPayg.metadata.lifecycle_note, /pay-as-you-go enabled/);
  assert.equal(flashPayg.metadata.replacement_model, "deepseek/deepseek-flash");
  const flash = offer("tencent-token-plan-enterprise-pro", "deepseek/deepseek-v4-flash");
  assert.equal(flash.metadata.shutdown_at, "2026-12-10T00:00:00+08:00");
  assert.equal(flash.metadata.replacement_model, "deepseek/deepseek-flash");
  assert.equal(offer("tencent-token-plan-general-personal", "deepseek/deepseek-v4-pro").metadata.shutdown_date, "2026-12-10");
  assert.equal(offer("tencent-token-plan-enterprise-pro", "deepseek/deepseek-v4-pro").metadata.shutdown_date, undefined);
});

test("new media and hosted offers keep catalog-only status and channel limits", () => {
  for (const [provider, id] of [
    ["google", "gemini-4-live"], ["google", "gemini-4-live-translate"], ["google", "gemini-omni-1.1-flash"],
    ["minimax", "MiniMax-M4"], ["zai", "glm-5.4"], ["alibaba", "qwen4-35b-a3b"],
    ["stepfun-global", "step-5"], ["amazon-bedrock", "us.amazon.ergo-1.0"], ["amazon-bedrock", "global.amazon.ergo-1.0"],
  ]) {
    const model = offer(provider, id);
    assert.equal(model.metadata.call_support, "unsupported");
    assert.equal(model.cost, undefined);
  }
  for (const id of ["gemini-omni-1.1-flash", "gemini-omni-1.2-flash"]) {
    const omni = offer("google", id);
    assert.equal(omni.limit.context, undefined);
    assert.equal(omni.metadata.max_input_tokens, "131072");
    assert.equal(omni.limit.output, 65536);
  }
  const translate = offer("google", "gemini-4-live-translate");
  assert.equal(translate.metadata.max_input_tokens, "16384");
  assert.equal(translate.limit.output, 32768);
  assert.deepEqual(translate.modalities.input, ["audio"]);
  assert.equal(offer("alibaba-cn", "MiniMax/MiniMax-M4").limit.output, 262144);
  assert.equal(offer("openrouter", "minimax/minimax-m4").metadata.availability, "restricted");
  assert.equal(offer("zhipuai", "glm-5.4").metadata.original_currency, "CNY");
  assert.equal(offer("zhipuai-coding-plan", "glm-5.4").metadata.reference_token_prices, undefined);
  assert.equal(offer("tencent-tokenhub", "minimax-m4").limit.output, 256000);
  assert.equal(offer("doubao", "glm-5-4-261123").limit.output, 128000);
  assert.equal(offer("google", "gemini-4-carbon").metadata.interactions_system_input_status, "public-preview");
  assert.equal(offer("google", "gemini-4-argon").metadata.interactions_system_input_status, undefined);
});

test("US and global Ergo and Beijing and Singapore Qwen keep distinct pricing", () => {
  const us = offer("amazon-bedrock", "us.amazon.ergo-1.0");
  const global = offer("amazon-bedrock", "global.amazon.ergo-1.0");
  assert.deepEqual(JSON.parse(us.metadata.reference_token_prices), {
    input: 1.1, output: 3.3, cache_read: 0.033, cache_write: 1.375,
  });
  assert.deepEqual(JSON.parse(global.metadata.reference_token_prices), {
    input: 1, output: 3, cache_read: 0.03, cache_write: 1.25,
  });
  const beijing = offer("alibaba-cn", "qwen4-35b-a3b").metadata;
  const singapore = offer("alibaba", "qwen4-35b-a3b").metadata;
  assert.equal(beijing.original_currency, "CNY");
  assert.equal(JSON.parse(beijing.original_prices).cache_write_1h, 0.8);
  assert.equal(JSON.parse(singapore.reference_token_prices).cache_write_1h, 0.12);
});

test("Helium chat stays within the direct adapter contract and Vertex remains restricted", () => {
  const direct = offer("google", "gemini-helium");
  assert.deepEqual(direct.limit, { context: 1048576, output: 65536 });
  assert.deepEqual(direct.modalities.input, ["text", "image"]);
  assert.deepEqual(direct.reasoning_options[0].values, ["minimal", "low", "medium", "high", "xhigh"]);
  assert.equal(direct.metadata.reasoning_effort_default, "high");
  assert.equal(direct.cost, undefined);
  assert.equal(offer("google-vertex", "gemini-helium").metadata.availability, "restricted");
  assert.equal(offer("google", "gemini-4-hydrogen").metadata.shutdown_date, undefined);
  assert.equal(offer("google", "gemini-4-argon").metadata.new_user_restriction_date, "2026-12-15");
});

test("StepAudio migration keeps region-specific rates, IDs and Step Plan deadlines", () => {
  for (const provider of ["stepfun", "stepfun-global"]) {
    for (const kind of ["chat", "realtime", "gen", "music"]) {
      const id = "stepaudio-3-" + kind;
      const preview = offer(provider, id + "-preview").metadata;
      assert.equal(preview.shutdown_date, "2026-12-31");
      assert.equal(preview.replacement_model, id);
      const current = offer(provider, id);
      assert.equal(current.metadata.model_parameter, kind === "music" ? "model_id" : "model");
      assert.equal(current.metadata.call_support, "unsupported");
      assert.equal(current.cost, undefined);
    }
    assert.equal(offer(provider, "step-5-preview").metadata.shutdown_at, undefined);
  }
  const domestic = offer("stepfun", "stepaudio-3-chat").metadata;
  const global = offer("stepfun-global", "stepaudio-3-chat").metadata;
  assert.equal(domestic.original_currency, "CNY");
  assert.equal(global.original_currency, "USD");
  assert.equal(JSON.parse(domestic.original_prices).output, 22);
  assert.equal(JSON.parse(global.original_prices).output, 3.5);
  const preview = offer("stepfun-plan", "step-5-preview").metadata;
  assert.equal(preview.lifecycle_status, "retired");
  assert.equal(preview.shutdown_at, "2026-12-18T12:00:00+08:00");
  assert.equal(preview.replacement_model, "step-5");
  assert.equal(offer("stepfun-plan", "step-router-v1").metadata.shutdown_at, "2026-12-22T12:00:00+08:00");
  assert.equal(offer("stepfun-ai", "step-router-v1").metadata?.shutdown_at, undefined);
});

test("subscription aliases retain independent access and version rules", () => {
  for (const name of ["k3", "k3-256k"]) {
    const prior = offer("kimi-for-coding", name).metadata;
    assert.equal(prior.lifecycle_status, "deprecated");
    assert.equal(prior.replacement_model, "k3.1-pro");
    assert.equal(prior.shutdown_date, undefined);
    assert.equal(prior.shutdown_at, undefined);
  }
  assert.equal(offer("kimi-for-coding", "k3.1-pro").limit.context, 262144);
  assert.equal(offer("kimi-for-coding", "k3.1-pro-highspeed").limit.context, 1048576);
  const alias = "deepseek/deepseek-flash";
  const direct = offer("tencent-tokenhub", alias);
  assert.match(direct.display_name, /1214/);
  assert.equal(direct.name, direct.display_name);
  assert.equal(direct.metadata.model_version, "DeepSeek-V4.1-Flash-1214");
  assert.equal(offer("tencent-token-plan-general-personal", alias).metadata.model_version, undefined);
  assert.equal(offer("tencent-token-plan-enterprise-pro", alias).metadata.model_version, "DeepSeek-V4.1-Flash-1214");
  assert.equal(offer("deepseek", "deepseek-flash").metadata.model_version, "DeepSeek-V4.1-Flash-1214");
  assert.equal(offer("tencent-token-plan-general-personal", "deepseek-v4.1-flash-1214").metadata.billing_unit, "plan_points");
});

test("native billing units and free offers stay outside flat chat prices", () => {
  const duplex = offer("google", "gemini-live-duplex-1");
  assert.deepEqual(duplex.modalities.input, ["audio", "video"]);
  assert.equal(JSON.parse(duplex.metadata.original_prices).per_minute.audio_with_video, 0.105);
  assert.equal(offer("google", "lyria-4").metadata.original_unit, "per_request");
  assert.equal(offer("google", "gemini-decision-2").limit.output, 0);
  assert.equal(offer("openai", "gpt-live-1.2").metadata.original_unit, "per_minute");
  for (const [provider, id] of [
    ["openai", "gpt-live-1.2"], ["google", "gemini-live-duplex-1"], ["typesafe", "jev-1.16.0"],
    ["vercel", "klingai/kling-4.5-preview"], ["vercel", "langchain/raven-1"],
    ["openrouter", "prime-intellect/intellect-4:free"], ["doubao", "doubao-seedance-2-6-261215"],
  ]) {
    const candidate = offer(provider, id);
    assert.equal(candidate.cost, undefined);
    assert.equal(candidate.metadata.call_support, "unsupported");
  }
});
