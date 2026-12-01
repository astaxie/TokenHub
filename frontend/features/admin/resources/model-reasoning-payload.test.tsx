import { describe, expect, it } from "vitest";

import { modelPayload } from "./payloads";
import { modelToForm } from "../domain/formatting";

const baseValues = {
  name: "glm_5_dot_3_public",
  family: "glm",
  modality: "chat",
  category: "chat",
  status: "active",
};

describe("model payload reasoning metadata", () => {
  it("carries all reasoning keys on create", () => {
    const payload = modelPayload({
      ...baseValues,
      reasoning_supported: "true",
      reasoning_default: "true",
      reasoning_effort_options: " none, low ,high,low ",
      reasoning_effort_default: "high",
      reasoning_effort_aliases: '{"minimal":"low"}',
    });
    expect(payload.metadata).toMatchObject({
      reasoning_supported: "true",
      reasoning_default: "true",
      reasoning_effort_options: "none,low,high",
      reasoning_effort_default: "high",
      reasoning_effort_aliases: '{"minimal":"low"}',
    });
  });

  it("keeps unrelated metadata while editing reasoning fields", () => {
    const existing = { title: "GLM 5.3", endpoints: "chat/completions", pricing_status: "configured", pricing_mode: "custom" };
    const payload = modelPayload(
      { ...baseValues, display_name: "GLM 5.3", pricing_mode: "custom", reasoning_effort_options: "low,high" },
      existing,
    );
    expect(payload.metadata).toMatchObject({
      title: "GLM 5.3",
      endpoints: "chat/completions",
      pricing_status: "configured",
      reasoning_effort_options: "low,high",
    });
  });

  it("rejects a default outside the declared options", () => {
    expect(() =>
      modelPayload({ ...baseValues, reasoning_effort_options: "low,high", reasoning_effort_default: "max" }),
    ).toThrow(/默认强度必须是可选值之一/);
  });

  it("leaves reasoning metadata untouched when fields are absent", () => {
    const existing = { reasoning_effort_options: "low,high", reasoning_effort_default: "low" };
    const payload = modelPayload({ ...baseValues, display_name: "" }, existing);
    expect(payload.metadata).toMatchObject({
      reasoning_effort_options: "low,high",
      reasoning_effort_default: "low",
    });
  });

  it("round-trips reasoning metadata through the edit form", () => {
    const metadata = {
      reasoning_supported: "true",
      reasoning_default: "true",
      reasoning_effort_options: "none,low,high,max",
      reasoning_effort_default: "high",
      reasoning_effort_aliases: '{"minimal":"low","ultra":"max"}',
    };
    const form = modelToForm({ ...baseValues, id: "m1", metadata } as never);
    expect(form).toMatchObject(metadata);

    const payload = modelPayload({ ...baseValues, ...form }, metadata);
    expect(payload.metadata).toMatchObject(metadata);
  });
});
