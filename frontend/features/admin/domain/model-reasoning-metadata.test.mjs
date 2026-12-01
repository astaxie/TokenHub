import assert from "node:assert/strict";
import test from "node:test";
import { importTypeScript } from "./typescript-test-loader.mjs";

const { modelReasoningMetadataPayload, parseReasoningEffortOptions, validateModelReasoningMetadata } =
  await importTypeScript(new URL("./model-reasoning-metadata.ts", import.meta.url));

const full = {
  reasoning_supported: "true",
  reasoning_default: "true",
  reasoning_effort_options: "none,low,high,max",
  reasoning_effort_default: "high",
  reasoning_effort_aliases: '{"minimal":"low","medium":"high","xhigh":"high","ultra":"max"}',
};

test("writes all five reasoning keys into metadata", () => {
  const metadata = modelReasoningMetadataPayload(undefined, full);
  assert.deepEqual(metadata, {
    reasoning_supported: "true",
    reasoning_default: "true",
    reasoning_effort_options: "none,low,high,max",
    reasoning_effort_default: "high",
    reasoning_effort_aliases: '{"minimal":"low","medium":"high","xhigh":"high","ultra":"max"}',
  });
});

test("preserves metadata keys the form does not own", () => {
  const metadata = modelReasoningMetadataPayload({ title: "GLM 5.3", family: "glm", pricing_status: "configured" }, full);
  assert.equal(metadata.title, "GLM 5.3");
  assert.equal(metadata.family, "glm");
  assert.equal(metadata.pricing_status, "configured");
  assert.equal(metadata.reasoning_effort_default, "high");
});

test("clearing a field removes only that key", () => {
  const metadata = modelReasoningMetadataPayload({ ...full, title: "GLM 5.3" }, { ...full, reasoning_effort_aliases: "" });
  assert.equal(metadata.reasoning_effort_aliases, undefined);
  assert.equal(metadata.reasoning_effort_default, "high");
  assert.equal(metadata.title, "GLM 5.3");
});

test("normalizes option lists and drops duplicates", () => {
  assert.deepEqual(parseReasoningEffortOptions(" none, low ,, high "), ["none", "low", "high"]);
  const metadata = modelReasoningMetadataPayload(undefined, { ...full, reasoning_effort_options: " none, low ,high,low " });
  assert.equal(metadata.reasoning_effort_options, "none,low,high");
});

test("accepts a default that is one of the declared options", () => {
  assert.deepEqual(validateModelReasoningMetadata(full), {});
});

test("rejects a default that is missing from the declared options", () => {
  const errors = validateModelReasoningMetadata({ ...full, reasoning_effort_default: "minimal" });
  assert.match(errors.reasoning_effort_default, /默认强度必须是可选值之一/);
  assert.throws(() => modelReasoningMetadataPayload(undefined, { ...full, reasoning_effort_default: "minimal" }), /默认强度必须是可选值之一/);
});

test("allows a default without declared options", () => {
  assert.deepEqual(validateModelReasoningMetadata({ reasoning_effort_default: "high" }), {});
});

test("rejects malformed booleans", () => {
  const errors = validateModelReasoningMetadata({ reasoning_supported: "yes" });
  assert.match(errors.reasoning_supported, /true 或 false/);
});

test("accepts empty booleans as unset", () => {
  const metadata = modelReasoningMetadataPayload({ reasoning_supported: "true" }, { reasoning_supported: "" });
  assert.equal(metadata.reasoning_supported, undefined);
});

test("rejects malformed alias JSON", () => {
  assert.match(validateModelReasoningMetadata({ reasoning_effort_aliases: "{bad" }).reasoning_effort_aliases, /不是合法 JSON/);
  assert.match(validateModelReasoningMetadata({ reasoning_effort_aliases: "[1,2]" }).reasoning_effort_aliases, /必须是 JSON 对象/);
  assert.match(validateModelReasoningMetadata({ reasoning_effort_aliases: '{"low":1}' }).reasoning_effort_aliases, /都必须是字符串/);
});

test("leaves omitted keys untouched", () => {
  const metadata = modelReasoningMetadataPayload({ reasoning_effort_options: "low,high" }, { reasoning_supported: "true" });
  assert.equal(metadata.reasoning_effort_options, "low,high");
  assert.equal(metadata.reasoning_supported, "true");
});
