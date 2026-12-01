import { appRole, canAccessView, canViewAdminAudit } from "./navigation";
import { type AdminResource, type AdminUser, type AppData, type ViewKey } from "./types";

export type LoadPlan = {
  overview: boolean;
  models: boolean;
  projectQuotaEvents: boolean;
  providers: boolean;
  providerResources: boolean;
  providerModels: boolean;
  keys: boolean;
  routes: boolean;
  logs: boolean;
  auditEvents: boolean;
  alerts: boolean;
  alertDeliveries: boolean;
  approvals: boolean;
  sqliteBackups: boolean;
  dailyUsage: boolean;
  breakdown: boolean;
  timeseries: boolean;
  users: boolean;
  providerCatalog: boolean;
  providerAdapters: boolean;
  providerMonitoring: boolean;
  plugins: boolean;
  pluginMarketplace: boolean;
  pluginChain: boolean;
  pluginUI: boolean;
  pluginActions: boolean;
  pluginBackgroundJobs: boolean;
	billingConnectors: boolean;
	billingRecords: boolean;
	billingSyncRuns: boolean;
	reconciliationRules: boolean;
	reconciliationRuns: boolean;
  resources: string[];
};

export type LoadedData = Partial<Omit<AppData, "resources">> & {
  resources?: Record<string, AdminResource[]>;
};

export function emptyLoadPlan(): LoadPlan {
  return {
    overview: false,
    models: false,
    projectQuotaEvents: false,
    providers: false,
    providerResources: false,
    providerModels: false,
    keys: false,
    routes: false,
    logs: false,
    auditEvents: false,
    alerts: false,
    alertDeliveries: false,
    approvals: false,
    sqliteBackups: false,
    dailyUsage: false,
    breakdown: false,
    timeseries: false,
    users: false,
    providerCatalog: false,
    providerAdapters: false,
    providerMonitoring: false,
    plugins: false,
    pluginMarketplace: false,
    pluginChain: false,
    pluginUI: false,
    pluginActions: false,
    pluginBackgroundJobs: false,
		billingConnectors: false,
		billingRecords: false,
		billingSyncRuns: false,
		reconciliationRules: false,
		reconciliationRuns: false,
    resources: [],
  };
}

export function addResourceDependency(plan: LoadPlan, kind: string) {
  if (!plan.resources.includes(kind)) {
    plan.resources.push(kind);
  }
}

export function loadPlanForView(user: AdminUser, view: ViewKey): LoadPlan {
  const plan = emptyLoadPlan();
  const can = (target: ViewKey) => canAccessView(user, target);

  switch (view) {
    case "overview":
      plan.overview = true;
      plan.breakdown = true;
      plan.timeseries = true;
      plan.plugins = true;
      plan.pluginMarketplace = true;
      plan.pluginChain = true;
      plan.pluginUI = true;
      plan.pluginActions = true;
      plan.pluginBackgroundJobs = true;
      plan.logs = can("audit");
      plan.users = appRole(user.role) === "team_leader";
      if (appRole(user.role) === "team_leader") {
        addResourceDependency(plan, "teams");
      }
      addResourceDependency(plan, "announcements");
      break;
    case "playground":
      plan.models = true;
      plan.overview = true;
      plan.routes = can("routes");
      break;
    case "gateway":
      plan.models = true;
      plan.overview = true;
      plan.keys = can("api-keys");
      plan.routes = can("routes");
      plan.logs = can("audit");
      if (appRole(user.role) === "user" || appRole(user.role) === "team_leader") {
        addResourceDependency(plan, "project-members");
      }
      break;
    case "usage":
      plan.models = can("models");
      plan.overview = true;
      plan.keys = can("api-keys");
      // The usage view loads one range-scoped report for all displayed metrics.
      plan.users = can("users") || appRole(user.role) === "team_leader";
      if (appRole(user.role) !== "user") {
        plan.pluginUI = true;
        plan.pluginActions = true;
        plan.pluginBackgroundJobs = true;
        addResourceDependency(plan, "teams");
        addResourceDependency(plan, "cost-centers");
      }
      break;
    case "billing":
      plan.overview = true;
      plan.breakdown = true;
      plan.users = appRole(user.role) === "team_leader";
		if (appRole(user.role) === "admin") {
			plan.models = true;
			plan.providerModels = true;
			plan.billingConnectors = true;
			plan.billingRecords = true;
			plan.billingSyncRuns = true;
			plan.reconciliationRules = true;
			plan.reconciliationRuns = true;
		}
      break;
    case "audit":
      plan.models = true;
      plan.overview = true;
      plan.keys = can("api-keys");
      plan.auditEvents = canViewAdminAudit(user);
      break;
    case "providers":
      plan.models = true;
      plan.providers = true;
      plan.plugins = true;
      plan.pluginUI = true;
      plan.pluginActions = true;
      plan.pluginBackgroundJobs = true;
      plan.providerResources = true;
      plan.overview = true;
      plan.routes = true;
      plan.logs = can("audit");
      plan.auditEvents = canViewAdminAudit(user);
      plan.breakdown = can("usage") || can("billing");
      plan.providerCatalog = true;
      plan.providerAdapters = true;
      plan.providerModels = true;
      plan.providerMonitoring = true;
      break;
    case "plugins":
    case "plugin-pages":
      plan.plugins = true;
      plan.pluginMarketplace = true;
      plan.providerAdapters = true;
      plan.pluginChain = true;
      plan.pluginUI = true;
      plan.pluginActions = true;
      plan.pluginBackgroundJobs = true;
      plan.overview = view === "plugin-pages";
      plan.models = plan.overview && can("models");
      addResourceDependency(plan, "settings");
      break;
    case "models":
      plan.models = true;
      plan.overview = true;
      plan.routes = can("routes");
      plan.providerModels = can("routes");
      plan.providerCatalog = can("routes");
      break;
    case "routes":
      plan.models = true;
      plan.overview = true;
      plan.routes = true;
      plan.providerModels = true;
      plan.pluginUI = true;
      plan.pluginActions = true;
      plan.pluginBackgroundJobs = true;
      break;
    case "routing-policies":
      plan.models = true;
      plan.overview = true;
      plan.keys = true;
      plan.routes = true;
      plan.providerResources = true;
      addResourceDependency(plan, "routing-policies");
      break;
    case "projects":
      plan.models = true;
      plan.projectQuotaEvents = true;
      plan.overview = true;
      plan.logs = true;
      plan.users = can("users") || appRole(user.role) === "team_leader";
      plan.approvals = can("approvals");
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, "cost-centers");
      addResourceDependency(plan, "quota-policies");
      addResourceDependency(plan, "project-members");
      break;
    case "project-members":
      plan.models = can("models");
      plan.overview = true;
      plan.users = true;
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, "project-members");
      break;
    case "api-keys":
      plan.models = true;
      plan.overview = true;
      plan.keys = true;
      plan.users = can("users") || appRole(user.role) === "team_leader";
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, "project-members");
      break;
    case "teams":
      plan.users = true;
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, "cost-centers");
      break;
    case "users":
      plan.users = true;
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, "role-configs");
      break;
    case "settings":
      plan.providers = true;
      plan.plugins = true;
      plan.pluginMarketplace = true;
      plan.pluginChain = true;
      plan.pluginUI = true;
      plan.pluginActions = true;
      plan.pluginBackgroundJobs = true;
      addResourceDependency(plan, "settings");
      addResourceDependency(plan, "role-configs");
      addResourceDependency(plan, "identity-providers");
      addResourceDependency(plan, "native-clients");
      break;
    case "security-policies":
      plan.models = can("models");
      plan.overview = true;
      addResourceDependency(plan, "security-policies");
      break;
    case "quota-policies":
      plan.models = can("models");
      plan.overview = true;
      plan.keys = true;
      plan.users = true;
      addResourceDependency(plan, "teams");
      addResourceDependency(plan, view);
      break;
    case "cost-centers":
    case "approval-flows":
    case "reports":
    case "notification-channels":
    case "monitors":
    case "announcements":
    case "identity-providers":
      addResourceDependency(plan, view);
      break;
    case "alerts":
      addResourceDependency(plan, "alert-rules");
      break;
    case "alert-events":
      // The history view owns server-side pagination and cancellation.
      break;
    case "alert-deliveries":
      plan.alertDeliveries = true;
      break;
    case "approvals":
      plan.approvals = true;
      break;
    case "sqlite-backups":
      plan.sqliteBackups = true;
      break;
  }

  return plan;
}

export function mergeLoadedData(current: AppData, loaded: LoadedData): AppData {
  return {
    ...current,
    summary: loaded.summary ?? current.summary,
    summaryStatus: loaded.summaryStatus ?? current.summaryStatus,
    projectQuotaEvents: loaded.projectQuotaEvents ?? current.projectQuotaEvents,
    projects: loaded.projects ?? current.projects,
    providers: loaded.providers ?? current.providers,
    providerResources: loaded.providerResources ?? current.providerResources,
    providerModels: loaded.providerModels ?? current.providerModels,
    models: loaded.models ?? current.models,
    routes: loaded.routes ?? current.routes,
    logs: loaded.logs ?? current.logs,
    auditEvents: loaded.auditEvents ?? current.auditEvents,
    alerts: loaded.alerts ?? current.alerts,
    alertDeliveries: loaded.alertDeliveries ?? current.alertDeliveries,
    approvals: loaded.approvals ?? current.approvals,
    sqliteBackups: loaded.sqliteBackups ?? current.sqliteBackups,
    users: loaded.users ?? current.users,
    breakdown: loaded.breakdown ?? current.breakdown,
    breakdownStatus: loaded.breakdownStatus ?? current.breakdownStatus,
    dailyUsage: loaded.dailyUsage ?? current.dailyUsage,
    timeseries: loaded.timeseries ?? current.timeseries,
    keys: loaded.keys ?? current.keys,
    providerCatalog: loaded.providerCatalog ?? current.providerCatalog,
    providerAdapters: loaded.providerAdapters ?? current.providerAdapters,
    providerMonitoring: loaded.providerMonitoring ?? current.providerMonitoring,
    plugins: loaded.plugins ?? current.plugins,
    pluginMarketplace: loaded.pluginMarketplace ?? current.pluginMarketplace,
    pluginMarketplaceSourceURL: loaded.pluginMarketplaceSourceURL ?? current.pluginMarketplaceSourceURL,
    pluginMarketplaceAvailable: loaded.pluginMarketplaceAvailable ?? current.pluginMarketplaceAvailable,
    pluginMarketplaceError: loaded.pluginMarketplaceError ?? current.pluginMarketplaceError,
    pluginChain: loaded.pluginChain ?? current.pluginChain,
    pluginUI: loaded.pluginUI ?? current.pluginUI,
    pluginActions: loaded.pluginActions ?? current.pluginActions,
    pluginBackgroundJobs: loaded.pluginBackgroundJobs ?? current.pluginBackgroundJobs,
    pluginBackgroundRuns: loaded.pluginBackgroundRuns ?? current.pluginBackgroundRuns,
		billingConnectors: loaded.billingConnectors ?? current.billingConnectors,
		billingRecords: loaded.billingRecords ?? current.billingRecords,
		billingSyncRuns: loaded.billingSyncRuns ?? current.billingSyncRuns,
		reconciliationRules: loaded.reconciliationRules ?? current.reconciliationRules,
		reconciliationRuns: loaded.reconciliationRuns ?? current.reconciliationRuns,
    resources: loaded.resources ? { ...current.resources, ...loaded.resources } : current.resources,
  };
}
