import { useEffect, useState } from "react";
import { type AdminUser, type ApiContext } from "../core/types";
import { type AppLanguage, formatTranslationTemplate, languageLocale, tx } from "../i18n/runtime";
import { adminFetch, isAuthExpiredError, readAdminError } from "../resources/payloads";
import { LoginUtilityActions } from "../shared/auth";

// A native client sends the user here (RFC 8252) to approve or deny its
// browser sign-in. The console signs the user in first and keeps this URL.

type OAuthConsent = {
  client_name: string;
  redirect_port: string;
  project_selectable: boolean;
  projects: Array<{ id: string; name: string }>;
  access_token_ttl_seconds: number;
  refresh_idle_ttl_seconds: number;
  sign_in_lifetime_seconds: number;
};

type ConsentState = { status: "loading" } | { status: "gone" } | { status: "failed"; message: string } | { status: "ready"; consent: OAuthConsent };

export function OAuthConsentView({
  api,
  user,
  language,
  theme,
  onLanguageChange,
  onThemeToggle,
  onSwitchAccount,
}: {
  api: ApiContext;
  user: AdminUser;
  language: AppLanguage;
  theme: "light" | "dark";
  onLanguageChange: (language: AppLanguage) => void;
  onThemeToggle: () => void;
  onSwitchAccount: () => void;
}) {
  const [requestID] = useState(() => new URLSearchParams(window.location.search).get("request") ?? "");
  const [state, setState] = useState<ConsentState>(() => (requestID ? { status: "loading" } : { status: "gone" }));
  const [projectID, setProjectID] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const requestPath = `/api/admin/oauth/authorizations/${encodeURIComponent(requestID)}`;

  useEffect(() => {
    if (!requestID) return;
    const controller = new AbortController();
    void (async () => {
      try {
        const resp = await adminFetch(api, requestPath, { signal: controller.signal });
        if (resp.status === 404) {
          setState({ status: "gone" });
          return;
        }
        if (!resp.ok) throw new Error(await readAdminError(resp, tx("读取登录请求失败")));
        const consent = (await resp.json()) as OAuthConsent;
        setProjectID(consent.projects[0]?.id ?? "");
        setState({ status: "ready", consent });
      } catch (reason) {
        if (controller.signal.aborted || isAuthExpiredError(reason)) return;
        setState({ status: "failed", message: reason instanceof Error ? reason.message : tx("连接失败") });
      }
    })();
    return () => controller.abort();
  }, [api, requestID, requestPath]);

  async function decide(decision: "approve" | "deny") {
    setSubmitting(true);
    setError("");
    try {
      const resp = await adminFetch(api, `${requestPath}/${decision}`, {
        method: "POST",
        body: JSON.stringify(decision === "approve" ? { project_id: projectID } : {}),
      });
      if (resp.status === 404) {
        setState({ status: "gone" });
        return;
      }
      if (!resp.ok) throw new Error(await consentErrorMessage(resp));
      const payload = (await resp.json()) as { redirect_url: string };
      window.location.assign(payload.redirect_url);
    } catch (reason) {
      if (isAuthExpiredError(reason)) return;
      setError(reason instanceof Error ? reason.message : tx("连接失败"));
      setSubmitting(false);
    }
  }

  return (
    <main className="login-shell" data-theme={theme}>
      <LoginUtilityActions language={language} theme={theme} onLanguageChange={onLanguageChange} onThemeToggle={onThemeToggle} />
      <section className="login-stage oauth-consent-stage">
        <div className="login-card oauth-consent">
          <div className="login-card-head">
            <h1>{tx("授权应用登录")}</h1>
          </div>
          {state.status === "loading" ? <p className="oauth-consent-status">{tx("正在读取登录请求…")}</p> : null}
          {state.status === "gone" ? <p className="oauth-consent-status">{tx("这个登录请求已失效（已处理或已过期），请回到应用重新登录。")}</p> : null}
          {state.status === "failed" ? <div className="login-error">{state.message}</div> : null}
          {state.status === "ready" ? (
            <ConsentDetails
              consent={state.consent}
              user={user}
              projectID={projectID}
              submitting={submitting}
              error={error}
              onProjectChange={setProjectID}
              onSwitchAccount={onSwitchAccount}
              onDecide={(decision) => void decide(decision)}
            />
          ) : null}
        </div>
      </section>
    </main>
  );
}

function ConsentDetails({
  consent,
  user,
  projectID,
  submitting,
  error,
  onProjectChange,
  onSwitchAccount,
  onDecide,
}: {
  consent: OAuthConsent;
  user: AdminUser;
  projectID: string;
  submitting: boolean;
  error: string;
  onProjectChange: (projectID: string) => void;
  onSwitchAccount: () => void;
  onDecide: (decision: "approve" | "deny") => void;
}) {
  const project = consent.projects.find((item) => item.id === projectID);
  return (
    <>
      <p className="oauth-consent-lead">{formatTranslationTemplate(tx("{client} 请求登录你的 TokenHub 账号，用来调用模型。"), { client: consent.client_name })}</p>
      <dl className="oauth-consent-details">
        <div>
          <dt>{tx("当前账号")}</dt>
          <dd>
            {user.name || user.username}
            <button className="text-button" disabled={submitting} onClick={onSwitchAccount} type="button">{tx("切换账号")}</button>
          </dd>
        </div>
        <div>
          <dt>{tx("项目")}</dt>
          <dd>
            {consent.project_selectable && consent.projects.length > 1 ? (
              <select aria-label={tx("项目")} disabled={submitting} value={projectID} onChange={(event) => onProjectChange(event.target.value)}>
                {consent.projects.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
              </select>
            ) : project?.name ?? "-"}
          </dd>
        </div>
        <div>
          <dt>{tx("完成后返回")}</dt>
          <dd>{formatTranslationTemplate(tx("本机端口 {port}"), { port: consent.redirect_port })}</dd>
        </div>
      </dl>
      {project ? (
        <>
          <p className="oauth-consent-note">{tx("允许后，应用会获得一把登录 Key，权限和你在这个项目创建的 API Key 相同，可以随时在 Key 管理中撤销。")}</p>
          <p className="oauth-consent-note">
            {formatTranslationTemplate(tx("访问凭据有效期 {access}，到期自动续期；连续 {idle} 未使用或登录满 {lifetime} 后，需要重新登录。"), {
              access: durationLabel(consent.access_token_ttl_seconds),
              idle: durationLabel(consent.refresh_idle_ttl_seconds),
              lifetime: durationLabel(consent.sign_in_lifetime_seconds),
            })}
          </p>
        </>
      ) : (
        <div className="login-error">{tx("你没有可以创建 API Key 的项目，无法授权。")}</div>
      )}
      {error ? <div className="login-error">{error}</div> : null}
      <div className="oauth-consent-actions">
        <button className="secondary-button" disabled={submitting} onClick={() => onDecide("deny")} type="button">{tx("拒绝")}</button>
        <button className="button login-submit" disabled={submitting || !project} onClick={() => onDecide("approve")} type="button">
          {submitting ? tx("正在返回应用…") : tx("允许")}
        </button>
      </div>
    </>
  );
}

function durationLabel(seconds: number) {
  const hours = seconds / 3600;
  const [value, unit] = hours < 24 ? [hours, "hour"] : [hours / 24, "day"];
  return new Intl.NumberFormat(languageLocale(), { style: "unit", unit, unitDisplay: "long" }).format(value);
}

async function consentErrorMessage(resp: Response) {
  const payload = (await resp.clone().json().catch(() => null)) as { error?: { code?: string } } | null;
  switch (payload?.error?.code) {
    case "api_key_approval_required":
      return tx("在这个项目创建 API Key 需要审批，所以不能通过浏览器登录。");
    case "project_forbidden":
      return tx("你不能在这个项目创建 API Key。");
    case "api_key_create_forbidden":
      return tx("你的角色不能创建 API Key。");
    default:
      return readAdminError(resp, tx("授权失败"));
  }
}
