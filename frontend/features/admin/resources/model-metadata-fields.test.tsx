import { describe, expect, it } from "vitest";

import { modelToForm } from "../domain/formatting";
import { modelPayload } from "./payloads";

describe("model metadata editable fields", () => {
  it("writes description and reasoning effort fields into metadata", () => {
    const payload = modelPayload({
      name: "public-chat",
      modality: "chat",
      description: "面向通用对话",
      reasoning_effort_options: "none,low,high,max",
      reasoning_effort_default: "high",
    });
    expect(payload.metadata).toMatchObject({
      description: "面向通用对话",
      reasoning_effort_options: "none,low,high,max",
      reasoning_effort_default: "high",
    });
  });

  it("keeps unrelated metadata and drops blank fields instead of storing empty strings", () => {
    const payload = modelPayload(
      { name: "public-chat", modality: "chat", description: "  ", reasoning_effort_options: "", reasoning_effort_default: "" },
      { directory_role: "external", description: "旧描述" },
    );
    const metadata = payload.metadata as Record<string, string>;
    expect(metadata).toMatchObject({ directory_role: "external" });
    expect(metadata.description).toBeUndefined();
    expect(metadata.reasoning_effort_options).toBeUndefined();
    expect(metadata.reasoning_effort_default).toBeUndefined();
  });

  it("rejects a default outside the declared options and options containing spaces", () => {
    expect(() => modelPayload({
      name: "public-chat",
      modality: "chat",
      reasoning_effort_options: "none,low,high",
      reasoning_effort_default: "ultra",
    })).toThrow(/默认思考强度必须是档位列表中的一项/);
    expect(() => modelPayload({
      name: "public-chat",
      modality: "chat",
      reasoning_effort_options: "none, low, high",
    })).toThrow(/思考强度档位不允许空格/);
  });

  it("keeps a default effort when the options field was never touched", () => {
    const untouched = modelPayload({ name: "public-chat", modality: "chat", reasoning_effort_default: "high" });
    expect((untouched.metadata as Record<string, string>).reasoning_effort_default).toBe("high");

    expect(() => modelPayload(
      { name: "public-chat", modality: "chat", reasoning_effort_default: "ultra" },
      { reasoning_effort_options: "none,low,high" },
    )).toThrow(/默认思考强度必须是档位列表中的一项/);
  });

  it("keeps upstream metadata when the form never offered the fields", () => {
    const payload = modelPayload(
      { name: "imported-chat", modality: "chat" },
      {
        source: "provider-model-import",
        directory_role: "external",
        description: "Upstream description",
        reasoning_effort_options: "none,low,high,max",
      },
    );
    expect(payload.metadata).toMatchObject({
      source: "provider-model-import",
      directory_role: "external",
      description: "Upstream description",
      reasoning_effort_options: "none,low,high,max",
    });
  });

  it("does not submit hidden reasoning fields for a non-chat model", () => {
    const payload = modelPayload(
      {
        name: "public-embedding",
        modality: "embedding",
        reasoning_effort_options: "low,high",
        reasoning_effort_default: "high",
      },
      { reasoning_effort_options: "none,low", reasoning_effort_default: "low" },
    );
    const metadata = payload.metadata as Record<string, string>;
    expect(metadata.reasoning_effort_options).toBeUndefined();
    expect(metadata.reasoning_effort_default).toBeUndefined();
  });

  it("round-trips the three editable fields through the model form", () => {
    const metadata = {
      description: "面向通用对话",
      reasoning_effort_options: "none,low,high,max",
      reasoning_effort_default: "high",
    };
    const form = modelToForm({
      name: "public-chat",
      family: "glm",
      modality: "chat",
      category: "chat",
      status: "active",
      id: "m1",
      metadata,
    } as never);
    expect(form).toMatchObject(metadata);

    const payload = modelPayload({ name: "public-chat", modality: "chat", ...form }, metadata);
    expect(payload.metadata).toMatchObject(metadata);
  });
});
