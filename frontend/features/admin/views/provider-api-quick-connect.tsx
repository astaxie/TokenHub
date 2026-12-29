import { ModelCatalogNotices } from "./model-catalog-notices";
import { ProviderManualModels } from "./provider-manual-models";
import { Check, CircleAlert, CircleCheck, Eye, EyeOff, KeyRound, LoaderCircle, Plus, RefreshCw, Search } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { type AdminUIContribution, type ApiContext, type PluginActionDescriptor, type ProviderCatalogEntry, type ProviderCatalogModel } from "../core/types";
import { providerTypeLabel } from "../domain/labels";
import { providerHeaderFormError, providerHeadersPayload } from "../domain/provider-headers";
import { formatModelPrice } from "../domain/formatting";
import { legacyProviderAuthModeField, providerAuthMode, providerAuthModeField, providerCatalogAPIKeyRequired, providerConnectionTestRunAfterUpdate } from "../domain/provider-custom-upstream";
import { clearCustomValidity, countRatioWithUnit, countWithUnit, handleRequiredFieldInvalid, tx } from "../i18n/runtime";
import { adminFetch, isAuthExpiredError, readAdminError } from "../resources/payloads";
import { providerTypeManagedHeaders, providerTypeSupportsCustomHeaders, type ProviderTypeOption } from "../shared/ui";
import { ProviderCustomHeaders } from "./provider-custom-headers";
import { ProviderAuthModeField, ProviderUpstreamProtocolField } from "./provider-editor-sections";

type ProviderConnectionTestState = {
  status: "idle" | "testing" | "success" | "error";
  latencyMS?: number;
  message?: string;
};

export function ProviderAPIQuickCatalog({
  entries,
  total,
  selectedID,
  query,
  onQueryChange,
  onSelect,
  onSelectCustom,
  pluginCatalogCards = [],
  providerTypeOptions = [],
}: {
  entries: ProviderCatalogEntry[];
  total: number;
  selectedID: string;
  query: string;
  onQueryChange: (value: string) => void;
  onSelect: (entry: ProviderCatalogEntry) => void;
  onSelectCustom: () => void;
  pluginCatalogCards?: AdminUIContribution[];
  providerTypeOptions?: ProviderTypeOption[];
}) {
  return (
    <section className="provider-catalog-pane provider-quick-catalog-pane">
      <div className="provider-catalog-head">
        <strong>{tx("选择渠道商")}</strong>
        <span>{countWithUnit(total, "个渠道", "provider", "Provider")}</span>
      </div>
      <div className="provider-template-search provider-quick-search">
        <Search size={14} />
        <input value={query} onChange={(event) => onQueryChange(event.target.value)} placeholder={tx("搜索渠道商名称或 ID")} />
      </div>
      <div className="provider-quick-catalog-list">
        {entries.length === 0 ? (
          <div className="empty compact-empty">{tx("没有匹配的渠道商")}</div>
        ) : entries.map((entry) => {
          const pluginCard = providerCatalogCardContribution(entry, pluginCatalogCards);
          const name = entry.display_name || entry.name;
          const title = pluginCard?.title || name;
          const description = schemaString(pluginCard?.schema?.description);
          const active = entry.id === selectedID;
          return (
            <button className={active ? "provider-quick-catalog-item active" : "provider-quick-catalog-item"} key={entry.id} onClick={() => onSelect(entry)} type="button">
              <span className="provider-quick-catalog-avatar">{title.slice(0, 1).toUpperCase()}</span>
              <span className="provider-quick-catalog-copy">
                <strong>{title}</strong>
                <em>{description || `${providerCatalogTypeLabel(entry, providerTypeOptions)} · ${countWithUnit(entry.models_count, "个模型", "model", "モデル")}`}</em>
              </span>
              {active ? <Check size={15} /> : null}
            </button>
          );
        })}
      </div>
      <button className={selectedID === "custom" ? "custom-provider-button provider-quick-custom active" : "custom-provider-button provider-quick-custom"} onClick={onSelectCustom} type="button">
        <Plus size={14} />
        <span>{tx("自定义渠道商")}</span>
        <em>{tx("填写名称和 Base URL")}</em>
      </button>
    </section>
  );
}

function providerCatalogCardContribution(entry: ProviderCatalogEntry, contributions: AdminUIContribution[]) {
  return contributions.find((contribution) =>
    contribution.slot === "provider.catalog.card" &&
    (contribution.provider_types ?? []).includes(entry.type),
  );
}

function schemaString(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

function providerCatalogTypeLabel(entry: ProviderCatalogEntry, providerTypeOptions: ProviderTypeOption[]) {
  const optionLabel = providerTypeOptions.find((option) => option.value === entry.type)?.label?.trim();
  if (optionLabel) return optionLabel;
  const metadataLabel = String(entry.display_name || entry.name || "").trim();
  const pluginCatalogEntry = String(entry.source || "").startsWith("plugin");
  if (pluginCatalogEntry && metadataLabel) return metadataLabel;
  return providerTypeLabel(entry.type);
}

export function ProviderAPIQuickConnect({
  api,
  catalogID,
  entry,
  modelCount,
  models,
  manualImport,
  modelsLoading,
  modelsError,
  modelQuery,
  selectedModelCount,
  selectedModels,
  modelSelectionControl,
  activeTab,
  values,
  onModelQueryChange,
  onModelToggle,
  onReloadModels,
  onTabChange,
  onUpdate,
  providerTypeOptions = [],
  accountProviderTypes = [],
  pluginActions = [],
  connectionFields,
  advancedFields,
}: {
  api: ApiContext;
  catalogID: string;
  entry?: ProviderCatalogEntry;
  modelCount: number;
  models: ProviderCatalogModel[];
  manualImport?: { models: ProviderCatalogModel[]; onChange: (models: ProviderCatalogModel[]) => void };
  modelsLoading: boolean;
  modelsError: string;
  modelQuery: string;
  selectedModelCount: number;
  selectedModels: Record<string, boolean>;
  modelSelectionControl?: ReactNode;
  activeTab: "connect" | "models" | "advanced";
  values: Record<string, string>;
  onModelQueryChange: (value: string) => void;
  onModelToggle: (modelID: string, enabled: boolean) => void;
  onReloadModels: () => void;
  onTabChange: (tab: "connect" | "models" | "advanced") => void;
  onUpdate: (key: string, value: string) => void;
  providerTypeOptions?: ProviderTypeOption[];
  accountProviderTypes?: string[];
  pluginActions?: PluginActionDescriptor[];
  connectionFields?: ReactNode;
  advancedFields?: ReactNode;
}) {
  const [showKey, setShowKey] = useState(false);
  const [connectionTest, setConnectionTest] = useState<ProviderConnectionTestState>({ status: "idle" });
  const connectionTestRun = useRef(0);
  const selectedModelCountRef = useRef(selectedModelCount);
  selectedModelCountRef.current = selectedModelCount;
  useEffect(() => () => {
    // A completed test must not reload another provider's draft after navigation.
    connectionTestRun.current += 1;
  }, []);
  const custom = catalogID === "custom";
  const effectiveProviderTypeOptions = providerTypeOptions.length > 0 ? providerTypeOptions : providerTypeOptionsForCurrentValue(values.type);
  const connectionProviderTypeOptions = effectiveProviderTypeOptions.filter((option) => !accountProviderTypes.includes(option.value));
  const apiKeyRequired = providerCatalogAPIKeyRequired(catalogID, entry, pluginActions, connectionProviderTypeOptions, values.type);
  const connectionReady = Boolean(values.base_url?.trim() && (!apiKeyRequired || values.api_key?.trim()));

  function updateConnectionValue(key: string, value: string) {
    const nextRun = providerConnectionTestRunAfterUpdate(connectionTestRun.current, key);
    if (nextRun !== connectionTestRun.current) {
      connectionTestRun.current = nextRun;
      setConnectionTest({ status: "idle" });
    }
    onUpdate(key, value);
  }

  function updateConnectionType(nextType: string) {
    updateConnectionValue("type", nextType);
    if (nextType !== values.type) onUpdate("upstream_protocol", "");
  }

  async function testConnection() {
    const headerError = providerHeaderFormError(values.custom_headers, providerTypeManagedHeaders(connectionProviderTypeOptions, values.type));
    if (headerError) { setConnectionTest({ status: "error", message: tx(headerError) }); return; }
    if (!connectionReady) {
      setConnectionTest({ status: "error", message: tx(apiKeyRequired ? "请填写 Base URL 和 API Key 后测试。" : "请填写 Base URL 后测试。") });
      return;
    }
    const run = connectionTestRun.current + 1;
    connectionTestRun.current = run;
    const startedAt = performance.now();
    setConnectionTest({ status: "testing" });
    try {
      const authMode = providerAuthMode(values, connectionProviderTypeOptions);
      const resp = await adminFetch(api, "/api/admin/providers/test-connection", {
        method: "POST",
        body: JSON.stringify({
          catalog_id: catalogID,
          name: values.name,
          type: values.type,
          base_url: values.base_url,
          api_key: values.api_key,
          ...providerHeadersPayload(values.custom_headers),
          [providerAuthModeField]: authMode,
          [legacyProviderAuthModeField]: authMode,
        }),
      });
      if (!resp.ok) throw new Error(await readAdminError(resp, tx("测试 Provider 连接")));
      const result = (await resp.json()) as { healthy: boolean; latency_ms: number };
      if (connectionTestRun.current !== run) return;
      setConnectionTest({
        status: "success",
        latencyMS: Math.max(0, result.latency_ms),
        message: tx(apiKeyRequired ? "API Key 配置有效" : "连接测试通过"),
      });
      // Refresh the upstream catalog when the user has not started a model
      // selection draft. Reloading resets the parent selection state, so keep
      // the draft intact after a successful connection test.
      if (selectedModelCountRef.current === 0) onReloadModels();
    } catch (err) {
      if (connectionTestRun.current !== run || isAuthExpiredError(err)) return;
      setConnectionTest({
        status: "error",
        latencyMS: Math.max(0, Math.round(performance.now() - startedAt)),
        message: err instanceof Error ? err.message : tx("Provider 连接测试失败"),
      });
    }
  }

  return (
    <section className="provider-api-quick-connect">
        <div className="provider-quick-tab-panel">
          <div className="provider-api-quick-intro">
            <span><KeyRound size={18} /></span>
            <div>
              <strong>{tx(custom ? "填写连接信息" : apiKeyRequired ? "只需填写 API Key" : "连接插件上游服务")}</strong>
              <p>{tx(custom && apiKeyRequired ? "自定义渠道需要填写名称、Base URL 和 API Key。" : apiKeyRequired ? "把上游 Key 保存到 Provider，适合单账号或兼容 API。" : "上游未启用认证时可留空；启用认证时填写密钥。")}</p>
            </div>
          </div>

          {custom ? (
            <div className="provider-quick-required-grid">
              <label className="field">
                <span>{tx("渠道名称")}</span>
                <input value={values.name ?? ""} onChange={(event) => onUpdate("name", event.target.value)} required />
              </label>
              <label className="field">
                <span>Base URL</span>
                <input value={values.base_url ?? ""} onChange={(event) => updateConnectionValue("base_url", event.target.value)} required />
              </label>
              <label className="field">
                <span>{tx("渠道商类型")}</span>
                <select value={values.type ?? ""} onChange={(event) => updateConnectionType(event.target.value)} required>
                  {connectionProviderTypeOptions.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
            </div>
          ) : (
            <label className="field">
              <span>Base URL</span>
              <input value={values.base_url ?? ""} onChange={(event) => updateConnectionValue("base_url", event.target.value)} />
            </label>
          )}

          <label className="field provider-quick-key-field">
            <span>{apiKeyRequired ? "API Key" : tx("认证密钥（可选）")}</span>
            <div className="provider-quick-key-input">
              <input
                autoComplete="new-password"
                autoFocus
                value={values.api_key ?? ""}
                type={showKey ? "text" : "password"}
                onChange={(event) => {
                  clearCustomValidity(event);
                  updateConnectionValue("api_key", event.target.value);
                }}
                onInvalid={handleRequiredFieldInvalid}
                required={apiKeyRequired}
              />
              <button aria-label={tx(showKey ? "隐藏 API Key" : "显示 API Key")} onClick={() => setShowKey((current) => !current)} type="button">
                {showKey ? <EyeOff size={17} /> : <Eye size={17} />}
              </button>
            </div>
            {entry?.doc_url ? <a href={entry.doc_url} rel="noreferrer" target="_blank">{tx(apiKeyRequired ? "获取 API Key" : "查看官方配置文档")}</a> : null}
          </label>
          <div className="provider-quick-test-row">
            <button
              className={connectionTest.status === "testing" ? "secondary-button provider-quick-test-button testing" : "secondary-button provider-quick-test-button"}
              disabled={!connectionReady || connectionTest.status === "testing"}
              onClick={() => void testConnection()}
              type="button"
            >
              {connectionTest.status === "testing" ? <LoaderCircle size={14} /> : <RefreshCw size={14} />}
              {tx(connectionTest.status === "testing" ? "正在测试" : "测试连接")}
            </button>
            {connectionTest.status !== "idle" && connectionTest.status !== "testing" ? (
              <div className={`provider-quick-test-status ${connectionTest.status}`} aria-live="polite" role="status">
                {connectionTest.status === "success" ? <CircleCheck size={15} /> : <CircleAlert size={15} />}
                <span>{connectionTest.message}</span>
                {connectionTest.latencyMS !== undefined ? <strong>{connectionTest.latencyMS} ms</strong> : null}
              </div>
            ) : null}
          </div>
        </div>
      {connectionFields}

        <div className="provider-quick-tab-panel provider-onboarding-models">
          <p className="provider-onboarding-model-hint">{tx("勾选模型后保存到供应商；发布给客户端请继续前往模型目录。")}</p>
          {custom && manualImport ? <ProviderManualModels models={manualImport.models} onChange={manualImport.onChange} /> : null}
          {custom && !values.base_url?.trim() ? (
            <p className="provider-quick-custom-note">{tx("填写上方连接信息后加载模型，勾选要引入的模型。")}</p>
          ) : (
            <>
              <div className="provider-quick-model-summary">
                <strong>{tx("模型列表")}</strong>
                <span>{modelsError ? tx("加载失败") : modelsLoading ? tx("加载中") : countRatioWithUnit(selectedModelCount, modelCount, "个待引入模型", "model to import", "件の取り込み予定モデル", "models to import")}</span>
              </div>
              <div className="provider-quick-model-tools">
                <div className="provider-template-search provider-quick-model-search">
                  <Search size={14} />
                  <input value={modelQuery} onChange={(event) => onModelQueryChange(event.target.value)} placeholder={tx("搜索模型、能力、参数")} />
                </div>
                {modelSelectionControl}
                <button className="secondary-button" onClick={onReloadModels} type="button"><RefreshCw size={14} />{tx("重新加载")}</button>
              </div>
              <div className="provider-quick-model-list">
                {modelsLoading ? (
                  <div className="empty">{tx("正在加载模型列表...")}</div>
                ) : modelsError ? (
                  <div className="empty">{modelsError}</div>
                ) : models.length === 0 ? (
                  <div className="empty">{tx("没有匹配的模型")}</div>
                ) : models.map((model) => {
                  const enabled = selectedModels[model.id] === true;
                  return (
                    <article className={enabled ? "provider-quick-model-item active" : "provider-quick-model-item"} key={model.id}>
                      <div>
                        <strong>{model.display_name || model.name}</strong><ModelCatalogNotices metadata={model.metadata} />
                        <span>{model.canonical_name || model.id} ← {model.id} · {model.family || model.category || model.type || "model"} · {tx("渠道成本")} {formatModelPrice(model)}</span>
                      </div>
                      <button
                        aria-checked={enabled}
                        aria-label={`${tx(enabled ? "移除" : "引入")} ${model.display_name || model.name}`}
                        className={enabled ? "provider-quick-model-switch active" : "provider-quick-model-switch"}
                        onClick={() => onModelToggle(model.id, !enabled)}
                        role="switch"
                        type="button"
                      />
                    </article>
                  );
                })}
              </div>
            </>
          )}
        </div>
      <details className="provider-onboarding-advanced" open={activeTab === "advanced"} onToggle={event => { const next = event.currentTarget.open ? "advanced" : "connect"; if (next !== activeTab) onTabChange(next); }}>
        <summary>{tx("高级连接设置")}</summary>
        <div className="provider-quick-tab-panel">
          <div className="provider-form-grid provider-quick-advanced-grid">
            <label className="field">
              <span>Provider ID</span>
              <input value={values.id ?? ""} onChange={(event) => onUpdate("id", event.target.value)} placeholder={custom ? tx("例如 prv_company_proxy") : tx("留空自动生成")} />
            </label>
            {!custom ? (
              <label className="field">
                <span>{tx("渠道名称")}</span>
                <input value={values.name ?? ""} onChange={(event) => onUpdate("name", event.target.value)} />
              </label>
            ) : null}
            {!custom ? <label className="field">
              <span>{tx("渠道商类型")}</span>
              <select value={values.type ?? ""} onChange={(event) => updateConnectionType(event.target.value)} required>
                {connectionProviderTypeOptions.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label> : null}
            <ProviderAuthModeField values={values} onUpdate={updateConnectionValue} providerTypeOptions={connectionProviderTypeOptions} />
            <ProviderUpstreamProtocolField values={values} onUpdate={updateConnectionValue} />
            <label className="field">
              <span>{tx("优先级")}</span>
              <input value={values.priority ?? "10"} type="number" onChange={(event) => onUpdate("priority", event.target.value)} />
            </label>
            <label className="field">
              <span>{tx("系统提示词转换")}</span>
              <select value={values.system_prompt_transform_policy ?? "preserve"} onChange={(event) => onUpdate("system_prompt_transform_policy", event.target.value)}>
                <option value="preserve">{tx("保留系统提示词块")}</option>
                <option value="strip">{tx("移除客户端归因块")}</option>
              </select>
              <small>{tx("Provider 插件可声明默认策略；未声明时默认移除客户端归因块。")}</small>
            </label>
          </div>
          <ProviderCustomHeaders
            disabled={!providerTypeSupportsCustomHeaders(connectionProviderTypeOptions, values.type)}
            managedHeaders={providerTypeManagedHeaders(connectionProviderTypeOptions, values.type)}
            onChange={(value) => onUpdate("custom_headers", value)}
            value={values.custom_headers ?? "[]"}
          />
          {advancedFields}
        </div>
      </details>
    </section>
  );
}

function providerTypeOptionsForCurrentValue(providerType: string): ProviderTypeOption[] {
  const value = providerType.trim();
  if (!value) return [];
  return [{
    value,
    label: providerTypeLabel(value),
    supportsCustomHeaders: providerTypeSupportsCustomHeaders([], value),
  }];
}
