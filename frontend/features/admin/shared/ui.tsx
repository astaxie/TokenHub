import { useEffect, useMemo, useRef, useState } from "react";
import Select, { type MultiValue } from "react-select";
import { type AdminUser, type AppData, type FieldConfig, type Model } from "../core/types";
import { modelCategory, modelCategoryLabel } from "../domain/catalog";
import { modelDisplayName } from "../domain/model-display-name";
import { findProvider, modelRoutesFor } from "../domain/entities";
import { compactNumber, routeStrategyLabel } from "../domain/formatting";
import { enumOptionLabel, enumValueLabel, providerTypeLabel, splitList } from "../domain/labels";
import { providerCatalogEntriesFromPluginCapabilities } from "../domain/provider-plugin-catalog";
import { clearCustomValidity, formatLocaleNumber, formatTranslationTemplate, handleRequiredFieldInvalid, selectedModelsText, selectedOptionsText, translatedCell, tx } from "../i18n/runtime";
import { PaginationControls, usePagination } from "./pagination";
import { useModalFocus } from "./modal-focus";

function HiddenSelectIndicator() {
  return null;
}

export function SearchableSelect({
  id,
  label,
  help,
  placeholder,
  options,
  value,
  onChange,
  disabled,
  clearable,
  required,
}: {
  id: string;
  label: string;
  help?: string;
  placeholder?: string;
  options: { value: string; label: string }[];
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  clearable?: boolean;
  required?: boolean;
}) {
  const translatedOptions = options.map((option) => ({ ...option, label: tx(option.label) }));
  const selected = translatedOptions.find((option) => option.value === value) ?? (value ? { value, label: value } : null);
  return (
    <div className="field tag-select-field">
      <label htmlFor={id}>{tx(label)}</label>
      <Select
        className="tag-select"
        classNamePrefix="tag-select"
        components={{ IndicatorSeparator: HiddenSelectIndicator }}
        filterOption={(option, input) => !input || `${option.label} ${option.value}`.toLowerCase().includes(input.toLowerCase())}
        inputId={id}
        instanceId={id}
        isClearable={clearable ?? !required}
        isDisabled={disabled}
        isSearchable
        noOptionsMessage={() => tx("没有匹配的选项")}
        onChange={(next) => { onChange(next?.value ?? ""); }}
        openMenuOnFocus
        options={translatedOptions}
        placeholder={tx(placeholder ?? "请选择")}
        tabSelectsValue={false}
        value={selected}
      />
      {help ? <small>{tx(help)}</small> : null}
    </div>
  );
}

type KeyValueRow = { kind: string; price: string };

// Key-value fields store a JSON object of string keys to decimal string values.
// Rows are kept as a local draft so empty in-progress rows can be edited before
// they are serialized; empty rows never reach the stored value.
function parseKeyValueRows(value: string): KeyValueRow[] {
  if (!value.trim()) return [];
  try {
    const parsed: unknown = JSON.parse(value);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return [];
    return Object.entries(parsed as Record<string, unknown>).map(([kind, price]) => ({
      kind,
      price: typeof price === "string" || typeof price === "number" ? String(price) : "",
    }));
  } catch {
    return [];
  }
}

function serializeKeyValueRows(rows: KeyValueRow[]): string {
  const result: Record<string, string> = {};
  for (const row of rows) {
    const kind = row.kind.trim();
    const price = row.price.trim();
    if (!kind || !price) continue;
    result[kind] = price;
  }
  return Object.keys(result).length > 0 ? JSON.stringify(result) : "";
}

export function ConfirmDialog({
  title,
  message,
  confirmLabel = "删除",
  confirmClassName = "danger-confirm",
  loading,
  onCancel,
  onConfirm,
}: {
  title: string;
  message: string;
  confirmLabel?: string;
  confirmClassName?: string;
  loading: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const focus = useModalFocus(loading ? undefined : onCancel);
  return (
    <div className="modal-backdrop" role="presentation">
      <div className="confirm-modal" role="dialog" aria-modal="true" aria-label={tx(title)} {...focus}>
        <h2>{tx(title)}</h2>
        <p>{tx(message)}</p>
        <div className="modal-actions">
          <button className="secondary-button" onClick={onCancel} disabled={loading} type="button">{tx("取消")}</button>
          <button className={confirmClassName} onClick={onConfirm} disabled={loading} type="button">{tx(confirmLabel)}</button>
        </div>
      </div>
    </div>
  );
}

export function issuedKeyCloseCountdownLabel(seconds: number) {
  return formatTranslationTemplate(tx("{seconds}s 后可关闭"), {
    seconds: formatLocaleNumber(seconds),
  });
}

export function FieldInput({
  field,
  data,
  currentUser,
  values,
  value,
  editing,
  onChange,
}: {
  field: FieldConfig;
  data: AppData;
  currentUser?: AdminUser | null;
  values?: Record<string, string>;
  value: string;
  editing: boolean;
  onChange: (value: string) => void;
}) {
  const [filter, setFilter] = useState("");
  const [keyValueDraft, setKeyValueDraft] = useState<KeyValueRow[] | null>(null);
  const lastKeyValueValue = useRef(value);
  useEffect(() => {
    if (value !== lastKeyValueValue.current) setKeyValueDraft(null);
  }, [value]);
  const readOnly = editing && field.readOnlyOnEdit;
  const autoComplete = field.autoComplete ?? "off";
  const inputName = `tokenhub-${field.key}`;
  let options = field.optionsFromData?.(data, currentUser, values) ?? (field.options ?? []).map((option) => ({ value: option, label: enumOptionLabel(field.key, option) }));
  if (field.type !== "multi-select" && field.type !== "tag-select" && value && !options.some((option) => option.value === value)) {
    options = [...options, { value, label: value }];
  }
  if (field.type === "tag-select") {
    const translatedOptions = options.map((option) => ({ ...option, label: tx(option.label) }));
    const optionsByValue = new Map(translatedOptions.map((option) => [option.value, option]));
    const selected = splitList(value).map((item) => optionsByValue.get(item) ?? { value: item, label: item });
    return (
      <div className="field tag-select-field" data-field-key={field.key}>
        <label htmlFor={inputName}>{tx(field.label)}</label>
        <Select
          className="tag-select"
          classNamePrefix="tag-select"
          components={{ ClearIndicator: HiddenSelectIndicator, DropdownIndicator: HiddenSelectIndicator, IndicatorSeparator: HiddenSelectIndicator }}
          inputId={inputName}
          instanceId={inputName}
          isDisabled={readOnly}
          isMulti
          isSearchable
          noOptionsMessage={() => tx("没有匹配的选项")}
          onChange={(next: MultiValue<{ value: string; label: string }>) => onChange(next.map((option) => option.value).join(", "))}
          openMenuOnFocus
          options={translatedOptions}
          placeholder={tx(field.placeholder ?? "请选择")}
          required={field.required}
          value={selected}
        />
        {field.help ? <small>{tx(field.help)}</small> : null}
      </div>
    );
  }
  if (field.type === "multi-select" && (!editing || field.multiSelectOnEdit)) {
    const selected = new Set(splitList(value));
    const normalizedFilter = filter.trim().toLowerCase();
    const filteredOptions = normalizedFilter
      ? options.filter((option) => `${option.label} ${option.value}`.toLowerCase().includes(normalizedFilter))
      : options;
    const selectedCount = selected.size;
    const updateSelected = (next: Set<string>) => onChange(Array.from(next).join(", "));
    return (
      <div className="field multi-select-field" data-field-key={field.key}>
        <span>{tx(field.label)}</span>
        <div className="multi-select-tools">
          <input
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            placeholder={tx(field.placeholder ?? (field.key === "model_name" ? "搜索模型" : "搜索选项"))}
            type="search"
          />
          <button
            className="secondary-button"
            onClick={() => updateSelected(new Set([...selected, ...filteredOptions.map((option) => option.value)]))}
            type="button"
          >
            {tx("全选")}
          </button>
          <button className="secondary-button" onClick={() => onChange("")} type="button">
            {tx("清空")}
          </button>
        </div>
        <div className="multi-select-list">
          {filteredOptions.length === 0 ? (
            <div className="empty">{tx(options.length === 0 && field.emptyOptionsText ? field.emptyOptionsText : (field.key === "model_name" ? "没有匹配的模型" : "没有匹配的选项"))}</div>
          ) : filteredOptions.map((option) => (
            <label className="multi-select-option" key={option.value}>
              <input
                checked={selected.has(option.value)}
                onChange={(event) => {
                  const next = new Set(selected);
                  if (event.target.checked) {
                    next.add(option.value);
                  } else {
                    next.delete(option.value);
                  }
                  updateSelected(next);
                }}
                type="checkbox"
              />
              <span>{tx(option.label)}</span>
            </label>
          ))}
        </div>
        <small>{selectedCount > 0 ? (field.key === "model_name" ? selectedModelsText(selectedCount) : selectedOptionsText(selectedCount)) : tx(field.emptySelectionText ?? (field.key === "model_name" ? "请选择至少一个统一模型" : "请选择至少一个选项"))}</small>
        {field.help ? <small>{tx(field.help)}</small> : null}
      </div>
    );
  }
  if (field.type === "select" || field.type === "multi-select") {
    if (field.searchable) {
      return (
        <div data-field-key={field.key}>
          <SearchableSelect
            clearable={!field.required}
            disabled={readOnly}
            help={field.help}
            id={inputName}
            label={field.label}
            onChange={onChange}
            options={options}
            placeholder={field.placeholder}
            required={field.required}
            value={value}
          />
        </div>
      );
    }
    return (
      <label className="field" data-field-key={field.key}>
        <span>{tx(field.label)}</span>
        <select value={value} onChange={(event) => { clearCustomValidity(event); onChange(event.target.value); }} onInvalid={handleRequiredFieldInvalid} required={field.required} disabled={readOnly}>
          <option value="">{tx("请选择")}</option>
          {options.map((option) => (
            <option key={option.value} value={option.value}>{tx(option.label)}</option>
          ))}
        </select>
        {field.help ? <small>{tx(field.help)}</small> : null}
      </label>
    );
  }
  if (field.type === "textarea") {
    return (
      <label className="field" data-field-key={field.key}>
        <span>{tx(field.label)}</span>
        <textarea
          autoComplete={autoComplete}
          data-1p-ignore={autoComplete === "off" || autoComplete === "new-password" ? "true" : undefined}
          data-lpignore={autoComplete === "off" || autoComplete === "new-password" ? "true" : undefined}
          name={inputName}
          value={value}
          onChange={(event) => { clearCustomValidity(event); onChange(event.target.value); }}
          onInvalid={handleRequiredFieldInvalid}
          placeholder={tx(field.placeholder)}
          required={field.required}
          readOnly={readOnly}
        />
        {field.help ? <small>{tx(field.help)}</small> : null}
      </label>
    );
  }
  if (field.type === "key-value") {
    const rows = keyValueDraft ?? parseKeyValueRows(value);
    const commit = (next: KeyValueRow[]) => {
      setKeyValueDraft(next);
      const serialized = serializeKeyValueRows(next);
      lastKeyValueValue.current = serialized;
      onChange(serialized);
    };
    return (
      <div className="field key-value-field" data-field-key={field.key}>
        <span>{tx(field.label)}</span>
        <div className="key-value-rows">
          {rows.map((row, index) => (
            <div className="key-value-row" key={index}>
              <input
                aria-label={tx("工具类型")}
                disabled={readOnly}
                onChange={(event) => commit(rows.map((item, i) => i === index ? { ...item, kind: event.target.value } : item))}
                placeholder={tx("工具类型")}
                type="text"
                value={row.kind}
              />
              <input
                aria-label={tx("每次单价 USD")}
                disabled={readOnly}
                onChange={(event) => commit(rows.map((item, i) => i === index ? { ...item, price: event.target.value } : item))}
                placeholder={tx("每次单价 USD")}
                type="text"
                value={row.price}
              />
              <button
                aria-label={tx("删除")}
                className="icon-button"
                disabled={readOnly}
                onClick={() => commit(rows.filter((_, i) => i !== index))}
                title={tx("删除")}
                type="button"
              >
                ×
              </button>
            </div>
          ))}
        </div>
        <button className="secondary-button" disabled={readOnly} onClick={() => commit([...rows, { kind: "", price: "" }])} type="button">{tx("添加工具定价项")}</button>
        {field.help ? <small>{tx(field.help)}</small> : null}
      </div>
    );
  }
  if (field.type === "boolean") {
    const checked = value === "true";
    return (
      <label className="field" data-field-key={field.key}>
        <span>{tx(field.label)}</span>
        <div className="boolean-toggle" role="radiogroup" aria-label={tx(field.label)}>
          <button
            aria-checked={checked}
            className={checked ? "active" : ""}
            disabled={readOnly}
            onClick={() => onChange("true")}
            role="radio"
            type="button"
          >
            {tx("开启")}
          </button>
          <button
            aria-checked={!checked}
            className={!checked ? "active" : ""}
            disabled={readOnly}
            onClick={() => onChange("false")}
            role="radio"
            type="button"
          >
            {tx("关闭开关")}
          </button>
        </div>
        {field.help ? <small>{tx(field.help)}</small> : null}
      </label>
    );
  }
  return (
    <label className="field" data-field-key={field.key}>
      <span>{tx(field.label)}</span>
      <input
        autoComplete={autoComplete}
        data-1p-ignore={autoComplete === "off" || autoComplete === "new-password" ? "true" : undefined}
        data-lpignore={autoComplete === "off" || autoComplete === "new-password" ? "true" : undefined}
        name={inputName}
        value={value}
        type={field.type === "number" ? "number" : field.type === "password" ? "password" : "text"}
        step={field.step}
        onChange={(event) => { clearCustomValidity(event); onChange(event.target.value); }}
        onInvalid={handleRequiredFieldInvalid}
        placeholder={tx(field.placeholder)}
        required={field.required}
        readOnly={readOnly}
      />
      {field.help ? <small>{tx(field.help)}</small> : null}
    </label>
  );
}

export function DataSection({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  return (
    <section className="section">
      <div className="section-header">
        <h2>{tx(title)}</h2>
      </div>
      <div className="section-body">{children}</div>
    </section>
  );
}

export function SimpleTable({
  columns,
  rows,
  paginationKey,
}: {
  columns: string[];
  rows: React.ReactNode[][];
  paginationKey?: string;
}) {
  if (rows.length === 0) return <div className="empty">{tx("暂无数据")}</div>;
  if (paginationKey) {
    return <PaginatedSimpleTable columns={columns} rows={rows} paginationKey={paginationKey} />;
  }
  return (
    <div className="table-wrap">
      <table>
        <thead>
          <tr>{columns.map((column) => <th key={column}>{tx(column)}</th>)}</tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={index}>{row.map((cell, cellIndex) => <td key={cellIndex}>{translatedCell(cell)}</td>)}</tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function PaginatedSimpleTable({
  columns,
  rows,
  paginationKey,
}: {
  columns: string[];
  rows: React.ReactNode[][];
  paginationKey: string;
}) {
  const pagination = usePagination(rows.length, paginationKey);
  const visibleRows = useMemo(
    () => rows.slice(pagination.startIndex, pagination.endIndex),
    [rows, pagination.startIndex, pagination.endIndex],
  );
  return (
    <>
      <div className="table-wrap">
        <table>
          <thead>
            <tr>{columns.map((column) => <th key={column}>{tx(column)}</th>)}</tr>
          </thead>
          <tbody>
            {visibleRows.map((row, index) => (
              <tr key={pagination.startIndex + index}>{row.map((cell, cellIndex) => <td key={cellIndex}>{translatedCell(cell)}</td>)}</tr>
            ))}
          </tbody>
        </table>
      </div>
      <PaginationControls pagination={pagination} totalItems={rows.length} />
    </>
  );
}

export function StatusPill({ status, label }: { status: string; label?: string }) {
  const normalized = String(status).toLowerCase();
  const kind =
    normalized === "active" || normalized === "healthy" || normalized === "ok" || normalized === "confirmed" || normalized === "approved"
      ? "ok"
      : normalized === "warning" || normalized === "degraded" || normalized === "pending"
        ? "warn"
        : normalized === "error" || normalized === "down" || normalized === "disabled" || normalized === "rejected" || normalized === "failed" || normalized === "revoked" || normalized === "expired"
          ? "error"
          : "";
  return <span className={`pill ${kind}`}>{label ? tx(label) : enumValueLabel(status)}</span>;
}

export function ModelNameCell({ model, data }: { model: Model; data?: Pick<AppData, "plugins" | "providerAdapters"> }) {
  const title = modelDisplayName(model.metadata, model.name);
  const category = modelCategory(model, data);
  return (
    <div className="model-name-cell">
      <strong>{title}</strong>
      <span>{title !== model.name ? `${model.name} · ` : ""}{modelCategoryLabel(category, data)} · {model.family || "-"} · {model.modality || "chat"} · {model.context_window ? `${compactNumber(model.context_window)} ctx` : "ctx -"}</span>
    </div>
  );
}

export function ModelRouteProviders({ model, data }: { model: Model; data: AppData }) {
  const routes = modelRoutesFor(model, data);
  if (routes.length === 0) {
    return <span className="muted-inline">{tx("未配置线路")}</span>;
  }
  return (
    <div className="route-provider-list">
      {routes.slice(0, 4).map((route) => {
        const provider = findProvider(data, route.provider_id);
        return (
          <div className="route-provider-chip" key={route.id}>
            <span className={route.status === "active" ? "route-dot ok" : "route-dot"} />
            <strong>{provider?.name || route.provider_id}</strong>
            <em>{route.provider_model}</em>
            <small>{routeStrategyLabel(route.strategy)} · P{route.priority} · W{route.weight}</small>
          </div>
        );
      })}
      {routes.length > 4 ? <span className="route-overflow">+{routes.length - 4}</span> : null}
    </div>
  );
}

export type ProviderTypeOption = {
  value: string;
  label: string;
  supportsCustomHeaders: boolean;
  apiKeyRequired?: boolean;
  managedHeaders?: string[];
  authModes?: string[];
  routeProtocols?: string[];
  systemPromptTransformDefault?: string;
  claudeCodeAttributionDefault?: string;
  reasoningConfigurable?: boolean;
  defaultBaseURL?: string;
  defaultCatalogProviderType?: boolean;
  modelDiscovery?: {
    path?: string;
    auth?: string;
    apiKeyQueryParam?: string;
    headers?: Record<string, string>;
  };
};

export function providerTypeOptionsFromData(data: Pick<AppData, "plugins" | "providerCatalog" | "providerAdapters" | "providers">, values?: Record<string, string>) {
  const types = new Set<string>();
  const labelByType = new Map<string, string>();
  const policyByType = new Map<string, boolean>();
  const apiKeyRequiredByType = new Map<string, boolean>();
  const managedHeadersByType = new Map<string, Set<string>>();
  const authModesByType = new Map<string, Set<string>>();
  const routeProtocolsByType = new Map<string, Set<string>>();
  const systemPromptTransformDefaultByType = new Map<string, string>();
  const reasoningConfigurableByType = new Map<string, boolean>();
  const defaultBaseURLByType = new Map<string, string>();
  const defaultCatalogProviderTypeByType = new Map<string, boolean>();
  const modelDiscoveryByType = new Map<string, ProviderTypeOption["modelDiscovery"]>();
  for (const adapter of data.providerAdapters ?? []) {
    if (!adapter.type) continue;
    types.add(adapter.type);
    const pluginLabel = providerAdapterPluginLabel(data.plugins, adapter.plugin_id);
    if (pluginLabel) labelByType.set(adapter.type, pluginLabel);
    policyByType.set(adapter.type, adapter.provider_policy?.supports_custom_headers ?? true);
    apiKeyRequiredByType.set(adapter.type, adapter.provider_policy?.api_key_required ?? true);
    for (const header of adapter.provider_policy?.managed_headers ?? []) {
      addProviderManagedHeader(managedHeadersByType, adapter.type, header);
    }
    const systemPromptTransformDefault = adapter.provider_policy?.system_prompt_transform_default || adapter.provider_policy?.claude_code_attribution_default;
    if (systemPromptTransformDefault) {
      systemPromptTransformDefaultByType.set(adapter.type, systemPromptTransformDefault);
    }
    if (typeof adapter.provider_policy?.reasoning_configurable === "boolean") {
      reasoningConfigurableByType.set(adapter.type, adapter.provider_policy.reasoning_configurable);
    }
    if (adapter.provider_policy?.default_base_url?.trim()) {
      defaultBaseURLByType.set(adapter.type, adapter.provider_policy.default_base_url.trim().replace(/\/+$/, ""));
    }
    if (adapter.provider_policy?.default_catalog_provider_type) {
      defaultCatalogProviderTypeByType.set(adapter.type, true);
    }
    const modelDiscovery = providerTypeModelDiscoveryFromAdapter(adapter.provider_policy?.model_discovery);
    if (modelDiscovery) modelDiscoveryByType.set(adapter.type, modelDiscovery);
    for (const authMode of adapter.provider_policy?.auth_modes ?? []) {
      addProviderAuthMode(authModesByType, adapter.type, authMode);
    }
    for (const protocol of adapter.provider_policy?.route_protocols ?? []) {
      addProviderRouteProtocol(routeProtocolsByType, adapter.type, protocol);
    }
  }
  for (const plugin of data.plugins ?? []) {
    for (const capability of plugin.capabilities ?? []) {
      if (capability.kind === "provider") {
        const providerType = String(capability.subject || capability.name || "").trim();
        if (providerType) types.add(providerType);
        if (providerType && plugin.name) labelByType.set(providerType, plugin.name);
      }
      if (capability.kind === "provider_policy" && capability.name === "supports_custom_headers") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        policyByType.set(providerType, capability.value !== "false");
      }
      if (capability.kind === "provider_policy" && capability.name === "api_key_required") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        apiKeyRequiredByType.set(providerType, capability.value !== "false");
      }
      if (capability.kind === "provider_policy" && capability.name === "managed_header") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        addProviderManagedHeader(managedHeadersByType, providerType, capability.value);
      }
      if (capability.kind === "provider_policy" && capability.name === "route_protocol") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        addProviderRouteProtocol(routeProtocolsByType, providerType, capability.value);
      }
      if (capability.kind === "provider_policy" && capability.name === "auth_mode") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        addProviderAuthMode(authModesByType, providerType, capability.value);
      }
      if (capability.kind === "provider_policy" && capability.name === "default_base_url") {
        const providerType = String(capability.subject || "").trim();
        const baseURL = String(capability.value || "").trim().replace(/\/+$/, "");
        if (!providerType || !baseURL) continue;
        types.add(providerType);
        defaultBaseURLByType.set(providerType, baseURL);
      }
      if (capability.kind === "provider_policy" && capability.name === "default_catalog_provider_type") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        defaultCatalogProviderTypeByType.set(providerType, capability.value !== "false");
      }
      if (capability.kind === "provider_policy" && capability.name.startsWith("model_discovery_")) {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        applyProviderModelDiscoveryCapability(modelDiscoveryByType, providerType, capability.name, capability.value);
      }
      if (capability.kind === "provider_policy" && (capability.name === "system_prompt_transform_default" || capability.name === "claude_code_attribution_default")) {
        const providerType = String(capability.subject || "").trim();
        const policy = String(capability.value || "").trim();
        if (!providerType || !policy) continue;
        types.add(providerType);
        if (capability.name === "system_prompt_transform_default" || !systemPromptTransformDefaultByType.has(providerType)) {
          systemPromptTransformDefaultByType.set(providerType, policy);
        }
      }
      if (capability.kind === "provider_policy" && capability.name === "reasoning_configurable") {
        const providerType = String(capability.subject || "").trim();
        if (!providerType) continue;
        types.add(providerType);
        reasoningConfigurableByType.set(providerType, capability.value !== "false");
      }
    }
  }
  for (const entry of [...providerCatalogEntriesFromPluginCapabilities(data.plugins), ...(data.providerCatalog ?? [])]) {
    if (!entry.type) continue;
    types.add(entry.type);
    const label = String(entry.display_name || entry.name || entry.type).trim();
    if (label) labelByType.set(entry.type, label);
    if (entry.base_url?.trim() && !defaultBaseURLByType.has(entry.type)) {
      defaultBaseURLByType.set(entry.type, entry.base_url.trim().replace(/\/+$/, ""));
    }
  }
  for (const provider of data.providers ?? []) {
    if (provider.type) {
      types.add(provider.type);
    }
  }
  if (values?.type) types.add(values.type);
  return [...types].map((value) => ({
    value,
    label: providerTypeOptionLabel(value, labelByType),
    supportsCustomHeaders: policyByType.get(value) ?? defaultProviderTypeSupportsCustomHeaders(),
    apiKeyRequired: apiKeyRequiredByType.get(value) ?? true,
    managedHeaders: providerManagedHeaderList(managedHeadersByType.get(value)),
    authModes: providerAuthModeList(authModesByType.get(value)),
    routeProtocols: providerRouteProtocolList(routeProtocolsByType.get(value)),
    systemPromptTransformDefault: systemPromptTransformDefaultByType.get(value),
    claudeCodeAttributionDefault: systemPromptTransformDefaultByType.get(value),
    reasoningConfigurable: reasoningConfigurableByType.get(value),
    defaultBaseURL: defaultBaseURLByType.get(value),
    defaultCatalogProviderType: defaultCatalogProviderTypeByType.get(value),
    modelDiscovery: modelDiscoveryByType.get(value),
  }));
}

function providerTypeOptionLabel(providerType: string, labels: Map<string, string>) {
  if (providerType === "mock") return providerTypeLabel(providerType);
  return labels.get(providerType) ?? providerTypeLabel(providerType);
}

function providerAdapterPluginLabel(plugins: Pick<AppData, "plugins">["plugins"] | undefined, pluginID: string | undefined) {
  if (!pluginID) return "";
  const plugin = (plugins ?? []).find((item) => item.id === pluginID);
  return String(plugin?.name || "").trim();
}

function applyProviderModelDiscoveryCapability(
  policies: Map<string, ProviderTypeOption["modelDiscovery"]>,
  providerType: string,
  name: string,
  rawValue: string | undefined,
) {
  const value = String(rawValue || "").trim();
  if (!value) return;
  const policy = { ...(policies.get(providerType) ?? {}) };
  if (name === "model_discovery_path") policy.path = value;
  if (name === "model_discovery_auth") policy.auth = value;
  if (name === "model_discovery_api_key_query_param") policy.apiKeyQueryParam = value;
  if (name === "model_discovery_headers") {
    try {
      const parsed = JSON.parse(value) as unknown;
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        policy.headers = Object.fromEntries(Object.entries(parsed).map(([key, item]) => [key, String(item)]));
      }
    } catch {
      return;
    }
  }
  policies.set(providerType, policy);
}

export function providerTypeSupportsCustomHeaders(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.supportsCustomHeaders ?? defaultProviderTypeSupportsCustomHeaders();
}

export function providerTypeRequiresAPIKey(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.apiKeyRequired ?? true;
}

export function providerTypeManagedHeaders(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.managedHeaders ?? [];
}

export function providerTypeRouteProtocols(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.routeProtocols ?? [];
}

export function providerTypeAuthModes(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.authModes ?? [];
}

export function providerTypePreferredAuthMode(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  const modes = providerTypeAuthModes(providerTypeOptions, providerType);
  return modes.includes("x-api-key") ? "x-api-key" : modes[0] ?? "";
}

export function providerTypeModelDiscovery(providerTypeOptions: ProviderTypeOption[], providerType: string) {
  return providerTypeOptions.find((option) => option.value === providerType)?.modelDiscovery;
}

function defaultProviderTypeSupportsCustomHeaders() {
  return true;
}

function addProviderManagedHeader(policies: Map<string, Set<string>>, providerType: string, rawValue: string | undefined) {
  const value = String(rawValue || "").trim().toLowerCase();
  if (!value) return;
  const headers = policies.get(providerType) ?? new Set<string>();
  headers.add(value);
  policies.set(providerType, headers);
}

function providerManagedHeaderList(headers?: Set<string>) {
  return Array.from(headers ?? []).sort();
}

function providerTypeModelDiscoveryFromAdapter(policy?: {
  path?: string;
  auth?: string;
  api_key_query_param?: string;
  headers?: Record<string, string>;
}): ProviderTypeOption["modelDiscovery"] {
  if (!policy) return undefined;
  const result = {
    path: stringOrUndefined(policy.path),
    auth: stringOrUndefined(policy.auth),
    apiKeyQueryParam: stringOrUndefined(policy.api_key_query_param),
    headers: providerModelDiscoveryHeaders(policy.headers),
  };
  if (!result.path && !result.auth && !result.apiKeyQueryParam && !result.headers) return undefined;
  return result;
}

function providerModelDiscoveryHeaders(headers?: Record<string, string>) {
  if (!headers) return undefined;
  const normalized = Object.fromEntries(Object.entries(headers)
    .map(([key, value]) => [key.trim(), value.trim()])
    .filter(([key, value]) => key && value));
  return Object.keys(normalized).length > 0 ? normalized : undefined;
}

function stringOrUndefined(value?: string) {
  const text = value?.trim();
  return text || undefined;
}

function addProviderAuthMode(authModesByType: Map<string, Set<string>>, providerType: string, authMode?: string) {
  authMode = String(authMode || "").trim();
  if (!providerType || !authMode) return;
  const authModes = authModesByType.get(providerType) ?? new Set<string>();
  authModes.add(authMode);
  authModesByType.set(providerType, authModes);
}

function addProviderRouteProtocol(protocolsByType: Map<string, Set<string>>, providerType: string, protocol?: string) {
  protocol = String(protocol || "").trim().toLowerCase();
  if (!providerType || !protocol) return;
  const protocols = protocolsByType.get(providerType) ?? new Set<string>();
  protocols.add(protocol);
  protocolsByType.set(providerType, protocols);
}

function providerAuthModeList(authModes?: Set<string>) {
  return authModes ? [...authModes].sort() : undefined;
}

function providerRouteProtocolList(protocols?: Set<string>) {
  return protocols ? [...protocols].sort() : undefined;
}
