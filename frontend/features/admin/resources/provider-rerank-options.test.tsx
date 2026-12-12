import { describe, expect, it } from "vitest";
import { providerUpdatePayload, modelPayload } from "./payloads";
import { availableProviderModelSelectOptions } from "../domain/provider-model-selection";
import { modelToForm } from "../domain/formatting";
describe("Rerank configuration and publication", () => {
 it("keeps embedding settings when editing rerank settings", () => {
  const payload=providerUpdatePayload({ type:"openai_compatible", rerank_protocol:"cohere", rerank_path:"/rerank", _existing_options:JSON.stringify({embedding_protocol:"tei"}) });
  expect(payload.options).toMatchObject({embedding_protocol:"tei",rerank_protocol:"cohere",rerank_path:"/rerank"});
 });
 it("retains explicit free search unit prices independently of token prices", () => {
  const payload=modelPayload({name:"public-rerank",modality:"rerank",search_unit_price_usd:"0",retrieval_pricing_confirmed:"true"});
  expect(payload.metadata).toMatchObject({search_unit_price_usd:"0",retrieval_pricing_confirmed:"true"});
 });
 it("stores character text prices with their quantum and counting rule", () => {
  const payload=modelPayload({name:"public-speech",modality:"audio",text_price_usd:"3.5",text_price_quantum:"10000",text_price_metric:"cjk_double"});
  expect(payload.metadata).toMatchObject({text_price_unit:"character",text_price_usd:"3.5",text_price_quantum:"10000",text_price_metric:"cjk_double"});
  const withoutQuantum=modelPayload({name:"public-speech",modality:"audio",text_price_usd:"0",text_price_quantum:"",text_price_metric:"codepoint"});
  expect(withoutQuantum.metadata).toMatchObject({text_price_unit:"character",text_price_usd:"0"});
  expect(withoutQuantum.metadata).not.toHaveProperty("text_price_quantum");
 });
 it.each(["chat", "audio"])("round-trips an unpriced %s model without opting into text pricing", modality => {
  const model = { id: "public-model", name: "public-model", family: "test", modality, status: "active", metadata: { fixture: "preserve" } };
  const payload = modelPayload(modelToForm(model), model.metadata);
  expect(payload.metadata).toHaveProperty("fixture", "preserve");
  expect(Object.keys(payload.metadata as object).filter(key => key.startsWith("text_price_"))).toEqual([]);
 });
 it("clears disabled text pricing and preserves pricing omitted from an edit", () => {
  const metadata = { text_price_unit: "character", text_price_usd: "3.5", text_price_quantum: "10000", text_price_metric: "cjk_double", fixture: "preserve" };
  const model = { id: "speech", name: "speech", family: "test", modality: "audio", status: "active", metadata };
  expect(modelPayload({ name: model.name, modality: model.modality }, metadata).metadata).toMatchObject(metadata);
  const disabled = modelPayload({ ...modelToForm(model), text_price_usd: " " }, metadata);
  expect(disabled.metadata).toHaveProperty("fixture", "preserve");
  expect(Object.keys(disabled.metadata as object).filter(key => key.startsWith("text_price_"))).toEqual([]);
 });
 it("excludes uncallable models from new route selection", () => {
  const options=availableProviderModelSelectOptions({providers:[{id:"p",name:"P",status:"active",priority:1}],providerModels:[{provider_id:"p",upstream_model:"unsupported",status:"active",call_supported:false},{provider_id:"p",upstream_model:"supported",status:"active",call_supported:true}]});
  expect(options).toHaveLength(1);expect(options[0].label).toContain("supported");expect(options[0].label).not.toContain("unsupported");
 });
});
