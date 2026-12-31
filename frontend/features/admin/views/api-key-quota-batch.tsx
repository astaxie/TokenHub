import { useState } from "react";
import { createPortal } from "react-dom";
import type { APIKey, AppData, ToolbarAction } from "../core/types";
import { projectName } from "../domain/entities";
import { formatNumber } from "../domain/formatting";
import { formatTranslationTemplate, tx } from "../i18n/runtime";
import { adminFetch, readAdminError } from "../resources/payloads";
import { useModalFocus } from "../shared/modal-focus";

function matchesLegacyDefaults(key: APIKey) {
  const limits = key.limits;
  if (!limits || key.rate_limit_rpm || key.token_limit_tpm || limits.rate_limit_rpm || limits.token_limit_tpm) return false;
  const defaultTokens = (limits.daily_tokens === 1_000_000 && limits.monthly_tokens === 20_000_000)
    || (limits.daily_tokens === 100_000_000 && limits.monthly_tokens === 2_000_000_000);
  return defaultTokens && limits.daily_requests === 1000 && limits.monthly_requests === 30000
    && limits.daily_cost_usd === 100 && limits.monthly_cost_usd === 2000 && limits.max_concurrency === 20;
}

function resetAction(selected: APIKey[]): ToolbarAction {
  const keys = Object.fromEntries(selected.map(({ id, limits, rate_limit_rpm, token_limit_tpm }) => [id, { limits, rate_limit_rpm, token_limit_tpm }]));
  let pending = false;
  return {
    label: tx("批量恢复额度继承"),
    async run(api) {
      const response = await adminFetch(api, "/api/admin/api-keys/batch/inherit-quota", {
        method: "PATCH", body: JSON.stringify({ keys }),
      });
      if (response.status === 409) throw new Error(tx("Key 状态或限额已变化，整批未修改。请刷新后重试。"));
      if (!response.ok) throw new Error(await readAdminError(response, tx("批量恢复额度继承")));
      pending = response.status === 202;
    },
    doneMessage: () => pending ? tx("整批额度变更已提交审批")
      : formatTranslationTemplate(tx("已为 {count} 个 Key 恢复额度继承"), { count: formatNumber(selected.length) }),
  };
}

type BatchProps = {
  keys: APIKey[];
  data: AppData;
  loading: boolean;
  onAction: (action: ToolbarAction) => void;
};

export function APIKeyQuotaBatch({ keys, data, loading, onAction }: BatchProps) {
  const [snapshot, setSnapshot] = useState<APIKey[] | null>(null);
  return <>
    <button className="secondary-button" type="button" disabled={loading || !keys.length} onClick={() => setSnapshot(keys)}>
      {tx("批量恢复额度继承")}
    </button>
    {snapshot && createPortal(<BatchDialog keys={snapshot} data={data} onClose={() => setSnapshot(null)} onAction={onAction} />, document.body)}
  </>;
}

function BatchDialog({ keys, data, onClose, onAction }: Omit<BatchProps, "loading"> & { onClose: () => void }) {
  const focus = useModalFocus(onClose);
  const [project, setProject] = useState("");
  const [includeCustom, setIncludeCustom] = useState(false);
  const projects = Array.from(new Set(keys.map(key => key.project_id)));
  const scoped = keys.filter(key => !project || project === key.project_id);
  const limited = scoped.filter(key => key.status === "active" && (key.rate_limit_rpm || key.token_limit_tpm || Object.values(key.limits ?? {}).some(value => value > 0)));
  const legacy = limited.filter(matchesLegacyDefaults);
  const selected = includeCustom ? limited : legacy;
  const customCount = limited.length - legacy.length;
  return (
    <div className="modal-backdrop" role="presentation">
      <div className="confirm-modal" role="dialog" aria-modal="true" aria-label={tx("批量恢复额度继承")} {...focus}>
        <h2>{tx("批量恢复额度继承")}</h2>
        <label className="field">
          <span>{tx("当前搜索结果中的项目（跨所有分页）")}</span>
          <select value={project} onChange={event => { setProject(event.target.value); setIncludeCustom(false); }}>
            <option value="">{tx("全部项目")}</option>
            {projects.map(id => <option key={id} value={id}>{projectName(data, id)} ({id})</option>)}
          </select>
        </label>
        <p>{formatTranslationTemplate(tx("共 {total} 个 Key，其中 {legacy} 个启用中的 Key 与旧版默认限额完全一致。"), {
          total: formatNumber(scoped.length), legacy: formatNumber(legacy.length),
        })}</p>
        {customCount > 0 && <label>
          <input type="checkbox" checked={includeCustom} onChange={event => setIncludeCustom(event.target.checked)} />
          {formatTranslationTemplate(tx("同时清除另外 {count} 个启用中 Key 的自定义限额"), { count: formatNumber(customCount) })}
        </label>}
        <p>{tx("将清除所选 Key 的速率、并发和日月限额，保留已有用量。没有适用策略的项目将失去对应限制。")}</p>
        <div className="modal-actions">
          <button className="secondary-button" type="button" onClick={onClose}>{tx("取消")}</button>
          <button className="button" type="button" disabled={!selected.length} onClick={() => {
            onClose();
            onAction(resetAction(selected));
          }}>{formatTranslationTemplate(tx("确认恢复 {count} 个 Key"), { count: formatNumber(selected.length) })}</button>
        </div>
      </div>
    </div>
  );
}
