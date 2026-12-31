import { ModelCatalogNotices } from "./model-catalog-notices";
import { ModelPricingSource } from "./model-pricing-source";
import { Boxes, ChevronDown, ChevronRight, CircleCheck, Info, Search, SlidersHorizontal, X } from "lucide-react";
import { type Dispatch, type FormEvent, type SetStateAction, useEffect, useMemo, useRef, useState } from "react";
import { type AdminUser, type AppData, type FieldConfig, type Model, type ResourceConfig } from "../core/types";
import { modelCategory, modelCategoryLabel } from "../domain/catalog";
import { modelPriceSummary } from "../domain/entities";
import { customModelTemplateID, externalModelTemplateValues, filterReferenceModelTemplates, referenceModelTemplates } from "../domain/model-create-wizard";
import { compactNumber } from "../domain/formatting";
import { initialModelRoutes } from "../domain/provider-model-selection";
import { modelCatalogTemplatesHintText, tx } from "../i18n/runtime";
import { FieldInput } from "../shared/ui";
import { useModalFocus } from "../shared/modal-focus";
import { ModelBrandIcon } from "./model-catalog";

const advancedFieldKeys = [
  "category",
  "family",
  "modality",
  "input_modalities",
  "context_window",
  "status",
  "capabilities",
  "supported_parameters",
  "description",
  "reasoning_effort_options",
  "reasoning_effort_default",
  "cache_write_price_usd_per_1m",
  "cache_write_5m_price_usd_per_1m",
  "cache_write_1h_price_usd_per_1m",
  "pricing_periods",
];

export function ModelCreateModal({
  config,
  data,
  currentUser,
  values,
  setValues,
  loading,
  onClose,
  onSave,
  submitError = "",
}: {
  config: ResourceConfig<Model>;
  data: AppData;
  currentUser?: AdminUser | null;
  values: Record<string, string>;
  setValues: Dispatch<SetStateAction<Record<string, string>>>;
  loading: boolean;
  onClose: () => void;
  onSave: (values: Record<string, string>) => void;
  submitError?: string;
}) {
  const [step, setStep] = useState(0);
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("all");
  const [selectedTemplate, setSelectedTemplate] = useState("");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [focusField, setFocusField] = useState("");
  const [validationError, setValidationError] = useState("");
  const focus = useModalFocus<HTMLFormElement>(loading ? undefined : onClose);
  const form = focus.ref;
  const errorSummary = useRef<HTMLParagraphElement>(null);
  const templates = useMemo(() => referenceModelTemplates(data.models), [data.models]);
  const filteredTemplates = useMemo(
    () => filterReferenceModelTemplates(data.models, query, category, (model) => modelCategory(model, data)),
    [category, data, query],
  );
  const categories = useMemo(() => {
    const counts = new Map<string, number>();
    for (const model of templates) {
      const key = modelCategory(model, data);
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    return Array.from(counts.entries()).sort((left, right) => left[0].localeCompare(right[0]));
  }, [data, templates]);
  const selectedModel = templates.find((model) => model.name === selectedTemplate);
  const hasInitialRoute = initialModelRoutes(values.initial_provider_models).length > 0;
  const showAdvanced = advancedOpen || Boolean(submitError);
  const missingAdvancedField = config.fields.find((field) => advancedFieldKeys.includes(field.key) && field.required && (field.visible?.(values, data, currentUser) ?? true) && !values[field.key]?.trim());

  useEffect(() => {
    if (submitError) errorSummary.current?.focus();
  }, [submitError]);

  useEffect(() => {
    if (step !== 1 || !focusField) return;
    form.current?.querySelector<HTMLElement>(`[data-model-field="${focusField}"] input, [data-model-field="${focusField}"] select, [data-model-field="${focusField}"] textarea`)?.focus();
  }, [focusField, form, step]);

  function continueToConfiguration() {
    if (!selectedTemplate) return;
    if (selectedTemplate === customModelTemplateID || missingAdvancedField) setAdvancedOpen(true);
    setFocusField(selectedTemplate === customModelTemplateID ? "name" : missingAdvancedField?.key ?? "");
    setStep(1);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (step === 0) {
      continueToConfiguration();
      return;
    }
    if (!hasInitialRoute) return;
    onSave(values);
  }

  function selectTemplate(model?: Model) {
    const next = model?.name ?? customModelTemplateID;
    if (selectedTemplate === next) return;
    setSelectedTemplate(next);
    setAdvancedOpen(next === customModelTemplateID);
    setValues((current) => ({
      ...current,
      ...externalModelTemplateValues(model ?? { name: "", family: "", modality: "chat" }),
    }));
  }

  function update(key: string, value: string) {
    setValidationError("");
    setValues((current) => ({ ...current, [key]: value }));
  }

  function fieldConfig(key: string, override?: Partial<FieldConfig>) {
    const field = config.fields.find((item) => item.key === key);
    const priceRequired = values.pricing_mode !== "provider" && selectedModel?.modality === "chat" && selectedModel.metadata?.pricing_status === "unverified" && ["input_price_usd_per_1m", "output_price_usd_per_1m"].includes(key);
    return field ? { ...field, ...override, ...(priceRequired ? { required: true } : {}) } : undefined;
  }

  function renderField(key: string, override?: Partial<FieldConfig>) {
    const field = fieldConfig(key, override);
    if (!field || !(field.visible?.(values, data, currentUser) ?? true)) return null;
    return (
      <div className="model-create-field" data-model-field={key} key={key}>
        <FieldInput
        field={field}
        data={data}
        currentUser={currentUser}
        values={values}
        value={values[key] ?? ""}
        editing={false}
        onChange={(value) => update(key, value)}
        />
      </div>
    );
  }

  return (
    <div className="modal-backdrop" role="presentation">
      <form className="modal model-create-modal" role="dialog" aria-modal="true" aria-label={tx("新建对外模型")} {...focus} onSubmit={submit} onInvalid={(event) => {
        event.preventDefault();
        const target = event.target as HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;
        if (target !== form.current?.querySelector("input:invalid, select:invalid, textarea:invalid")) return;
        setValidationError(target.validationMessage);
        if (target.closest(".model-create-advanced-fields")) setAdvancedOpen(true);
        requestAnimationFrame(() => target.focus());
      }}>
        <div className="modal-header">
          <div>
            <p className="eyebrow">{tx("新建对外模型")}</p>
            <h2>{tx(step === 0 ? "从模型目录选择" : "配置 Provider 映射与对外价格")}</h2>
          </div>
          <button className="icon-button" disabled={loading} onClick={onClose} type="button" title={tx("关闭")}><X size={18} /></button>
        </div>

        <div className="wizard-stepper model-create-stepper">
          <button className={`wizard-step ${step === 0 ? "active" : "done"}`} onClick={() => setStep(0)} type="button">
            <span>{step > 0 ? <CircleCheck size={15} /> : "1"}</span>
            <strong>{tx("选择目录模型")}</strong>
          </button>
          <button className={`wizard-step ${step === 1 ? "active" : ""}`} disabled={!selectedTemplate} onClick={continueToConfiguration} type="button">
            <span>2</span>
            <strong>{tx("选择 Provider 模型并定价")}</strong>
          </button>
        </div>

        {step === 0 ? (
          <div className="model-create-catalog-step">
            <div className="model-create-intro">
              <div><strong>{tx("模型参考目录")}</strong><span>{modelCatalogTemplatesHintText(templates.length)}</span></div>
              <div className="model-create-filters">
                <label className="search-box"><Search size={15} /><input value={query} onChange={(event) => setQuery(event.target.value)} placeholder={tx("搜索模型名称、系列或能力")} /></label>
                <select aria-label={tx("模型分类")} value={category} onChange={(event) => setCategory(event.target.value)}>
                  <option value="all">{tx("全部分类")}</option>
                  {categories.map(([key, count]) => <option key={key} value={key}>{tx(modelCategoryLabel(key, data))} ({count})</option>)}
                </select>
              </div>
            </div>

            <button className={`model-create-template custom ${selectedTemplate === customModelTemplateID ? "selected" : ""}`} onClick={() => selectTemplate()} type="button">
              <span className="model-create-custom-icon"><SlidersHorizontal size={18} /></span>
              <span><strong>{tx("自定义对外模型")}</strong><small>{tx("目录中没有时，从空白配置开始。")}</small></span>
              {selectedTemplate === customModelTemplateID ? <CircleCheck size={18} /> : <ChevronRight size={18} />}
            </button>

            <div className="model-create-template-list">
              {filteredTemplates.length === 0 ? (
                <div className="model-directory-empty compact"><Boxes size={24} /><strong>{tx("没有匹配的目录模型")}</strong></div>
              ) : filteredTemplates.map((model) => {
                const selected = selectedTemplate === model.name;
                const modelCategoryKey = modelCategory(model, data);
                const modelCategoryText = modelCategoryLabel(modelCategoryKey, data);
                return (
                  <button className={`model-create-template ${selected ? "selected" : ""}`} key={model.name} onClick={() => selectTemplate(model)} type="button">
                    <ModelBrandIcon category={modelCategoryKey} label={modelCategoryText} data={data} compact />
                    <span><strong>{model.name}</strong><small>{model.family || modelCategoryText} · {model.modality || "chat"}</small><ModelCatalogNotices metadata={model.metadata} /></span>
                    <span className="model-create-template-metrics"><b>{compactNumber(model.context_window || 0)} ctx</b><small>{modelPriceSummary(model)}</small></span>
                    {selected ? <CircleCheck size={18} /> : <ChevronRight size={18} />}
                  </button>
                );
              })}
            </div>
          </div>
        ) : (
          <div className="model-create-config-step">
            {submitError || validationError ? <p className="inline-notice error" ref={errorSummary} role="alert" tabIndex={-1}>{submitError || validationError}</p> : null}
            <section className="model-create-selection-summary">
              <div>{selectedModel ? <ModelBrandIcon category={modelCategory(selectedModel, data)} label={selectedModel.name} data={data} /> : <span className="model-create-custom-icon"><SlidersHorizontal size={18} /></span>}</div>
              <div><span>{tx(selectedModel ? "已选择目录模型" : "自定义模型")}</span><strong>{selectedModel?.name || values.name || tx("尚未命名")}</strong><small>{tx("模型名可以作为对外别名调整；定价方式可在下方设置。")}</small></div>
              <button className="secondary-button" onClick={() => setStep(0)} type="button">{tx("重新选择")}</button>
            </section>

            <section className="model-create-section">
              <div className="model-create-section-head"><div><strong>{tx("初始 Provider 线路")}</strong><span>{tx("选择已引入的上游模型，保存时同步创建路由。")}</span></div></div>
              {renderField("initial_provider_models", {
                label: "可用 Provider 模型",
                emptySelectionText: "请选择至少一个已引入的 Provider 模型。",
                required: true,
              })}
            </section>

            <section className="model-create-section">
              <div className="model-create-section-head"><div><strong>{tx("对外模型设置")}</strong><span>{tx("客户端使用此模型 ID 发起请求。")}</span></div></div>
              <div className="model-create-form-grid">
                {renderField("name", { label: "对外模型 ID" })}
                {renderField("display_name")}
              </div>
              <div className="model-create-capability-summary" aria-label={tx("模型能力摘要")}>
                <span>{values.modality || "chat"}</span>
                {values.family ? <span>{values.family}</span> : null}
                {Number(values.context_window) > 0 ? <span>{compactNumber(Number(values.context_window))} ctx</span> : null}
                {values.capabilities ? <span>{values.capabilities}</span> : null}
                <span>{tx(values.status === "disabled" ? "已下线" : "已启用")}</span>
              </div>
              <button aria-controls="model-create-advanced-fields" aria-expanded={showAdvanced} className="text-button model-create-advanced-toggle" disabled={Boolean(submitError)} onClick={() => setAdvancedOpen(!advancedOpen)} type="button">
                {showAdvanced ? <ChevronDown size={15} /> : <ChevronRight size={15} />}{tx("高级模型设置")}
              </button>
              <div className="model-create-form-grid model-create-advanced-fields" hidden={!showAdvanced} id="model-create-advanced-fields">
                {advancedFieldKeys.map((key) => renderField(key))}
              </div>
            </section>

            <section className="model-create-section">
              <div className="model-create-section-head"><div><strong>{tx("对外统一价格")}</strong><span>{tx("选择独立价格或指定上游作为所有路由的统一定价来源。")}</span></div></div>
              {values.modality === "chat" ? <ModelPricingSource data={data} values={values} onChange={updates => setValues(current => ({ ...current, ...updates }))} /> : null}
              <div className="model-create-form-grid">
                {renderField("input_price_usd_per_1m")}
                {renderField("cache_read_price_usd_per_1m")}
                {renderField("output_price_usd_per_1m")}
                {renderField("embedding_price_usd_per_1m")}
                {renderField("search_unit_price_usd")}
                {renderField("text_price_usd")}
                {renderField("text_price_quantum")}
                {renderField("text_price_metric")}
                {renderField("retrieval_pricing_confirmed")}
                {renderField("context_tier_pricing_enabled")}
                {renderField("context_tier_prices_usd")}
              </div>
              <div className="model-create-pricing-note"><Info size={17} /><span>{tx(values.modality === "chat" && values.pricing_mode === "provider" ? "所选来源决定对外价格；各线路的真实成本仍按实际供应商核算。" : "Provider 模型价格继续用于真实成本审计，不会覆盖此处的对外统一价格。")}</span></div>
            </section>
          </div>
        )}

        <div className="modal-actions">
          <button className="secondary-button" disabled={loading} onClick={step === 0 ? onClose : () => setStep(0)} type="button">{tx(step === 0 ? "取消" : "上一步")}</button>
          <button className="button" disabled={loading || !selectedTemplate || (step === 1 && !hasInitialRoute)} type="submit">{tx(step === 0 ? "下一步：选择 Provider 模型" : "创建对外模型")}</button>
        </div>
      </form>
    </div>
  );
}
