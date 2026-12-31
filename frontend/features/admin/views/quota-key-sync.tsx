import type { AdminResource, APIKey } from "../core/types";
import { formatNumber } from "../domain/formatting";
import { projectQuotaFields } from "../domain/project-quota";
import { formatTranslationTemplate, tx } from "../i18n/runtime";

type Props = {
  keys: APIKey[];
  projectID: string | null;
  quota?: AdminResource;
  values: Record<string, string>;
  checked: boolean;
  onChange: (checked: boolean) => void;
};

export function QuotaKeySync({ keys, projectID, quota, values, checked, onChange }: Props) {
  const changed = projectQuotaFields.filter(({ key }) => {
    const previous = quota?.status === "active" ? Number(quota.fields?.[key] || 0) : 0;
    return previous !== Number(values[key] || 0);
  });
  const affected = keys.filter(item => (projectID === null || item.project_id === projectID) && item.status !== "revoked" && changed.some(({ key }) => {
    if (key === "rate_limit_rpm" || key === "token_limit_tpm") return Boolean(item[key] || item.limits?.[key]);
    return Boolean(item.limits?.[key]);
  }));
  const global = projectID === null;
  const description = global
    ? tx("预计清除所有项目中 {count} 个 Key 在本次调整项上的独立限额（含自定义值）。其他策略和已用额度保留。")
    : tx("预计清除 {count} 个 Key 在本次调整项上的独立限额（含自定义值），改为跟随项目。其他限额和已用额度保留。");
  return (
    <label className="project-key-sync">
      <input type="checkbox" checked={checked} onChange={event => onChange(event.target.checked)} />
      <span>
        <strong>{global ? tx("将本次全局额度调整同步到所有项目的已有 Key") : tx("将本次额度调整同步到项目已有 Key")}</strong>
        <small>{checked
          ? formatTranslationTemplate(description, { count: formatNumber(affected.length) })
          : tx("保留 Key 独立限额，仍按各项最严格的上限执行。")}</small>
      </span>
    </label>
  );
}
