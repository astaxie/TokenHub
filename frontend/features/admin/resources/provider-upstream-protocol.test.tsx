import { describe, expect, it } from "vitest";
import {
  providerUpstreamProtocolFormValues,
  providerUpstreamProtocolPayload,
  providerUpstreamProtocolSelectOptions,
  providerUpstreamProtocolValue,
} from "../domain/provider-upstream-protocol";
import { providerReasoningFormValues } from "../domain/provider-reasoning";
import { providerUpdatePayload } from "./payloads";

describe("Provider upstream protocol configuration", () => {
  it("offers explicit chat and responses protocols for OpenAI-compatible providers", () => {
    expect(providerUpstreamProtocolSelectOptions("openai_compatible").map((option) => option.value)).toEqual([
      "",
      "openai_chat",
      "openai_responses",
    ]);
    expect(providerUpstreamProtocolSelectOptions("anthropic")).toEqual([{ value: "anthropic_messages", label: "Anthropic Messages" }]);
    expect(providerUpstreamProtocolSelectOptions("gemini")).toEqual([{ value: "gemini", label: "Gemini" }]);
    expect(providerUpstreamProtocolSelectOptions("azure_openai")).toEqual([]);
  });

  it("shows the inferred protocol for native Anthropic and Gemini providers", () => {
    expect(providerUpstreamProtocolValue("anthropic", "")).toBe("anthropic_messages");
    expect(providerUpstreamProtocolValue("gemini", "")).toBe("gemini");
    expect(providerUpstreamProtocolValue("openai_compatible", "")).toBe("");
    expect(providerUpstreamProtocolValue("openai_compatible", "unknown")).toBe("");
  });

  it("loads and serializes the provider option", () => {
    expect(providerUpstreamProtocolFormValues({ upstream_protocol: "openai_chat", unrelated: "keep" })).toEqual({
      upstream_protocol: "openai_chat",
    });
    expect(providerReasoningFormValues({ upstream_protocol: "openai_responses", unrelated: "keep" })).toMatchObject({
      upstream_protocol: "openai_responses",
    });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "OpenAI-Chat" })).toEqual({ upstream_protocol: "openai_chat" });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "OpenAI-Chat" }, "openai_compatible")).toEqual({ upstream_protocol: "openai_chat" });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "bogus" }, "openai_compatible")).toEqual({ upstream_protocol: "" });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "openai_chat" }, "anthropic")).toEqual({ upstream_protocol: "" });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "" }, "anthropic")).toEqual({ upstream_protocol: "" });
    expect(providerUpstreamProtocolPayload({ upstream_protocol: "gemini" }, "gemini")).toEqual({ upstream_protocol: "gemini" });
  });

  it("preserves unrelated options and explicitly clears stale protocol overrides", () => {
    const updated = providerUpdatePayload({
      type: "openai_compatible",
      upstream_protocol: "openai_responses",
      _existing_options: JSON.stringify({ unrelated: "keep", upstream_protocol: "openai_chat" }),
    });
    expect(updated.options).toMatchObject({
      unrelated: "keep",
      upstream_protocol: "openai_responses",
    });
    const cleared = providerUpdatePayload({
      type: "anthropic",
      upstream_protocol: "",
      _existing_options: JSON.stringify({ upstream_protocol: "openai_chat" }),
    });
    expect(cleared.options).toHaveProperty("upstream_protocol", "");
  });
});
