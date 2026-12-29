import { overviewBoundsTranslations } from "./overview-bounds";
import { modelPricingSourceTranslations } from "./model-pricing-source";
import { providerPricingPeriodsTranslations } from "./provider-pricing-periods";
import { providerModelImportTranslations } from "./provider-model-import";
import { providerManualModelsTranslations } from "./provider-manual-models";
import { subscriptionTranslations } from "./subscriptions";
import { modelCatalogNoticeTranslations } from "./model-catalog-notices";
import { globalUsageTranslations } from "./global-usage";
import { retrievalGuidanceTranslations } from "./retrieval-guidance";
import { quotaPolicyTranslations } from "./quota-policy";
import { routeManagementTranslations } from "./route-management";
import { modelManagementTranslations } from "./model-management";
import { providerOnboardingTranslations } from "./provider-onboarding";
import { providerManagementTranslations } from "./provider-management";
import { rerankTranslations } from "./rerank";
import { embeddingTranslations } from "./embeddings";
import { semanticRoutingTranslations } from "./semantic-routing";
import { apiKeyAccessTranslations } from "./api-key-access";
import { adminUICopyTranslations } from "./admin-ui-copy";
import { billingCurrencyTranslations } from "./billing-currency";
import { billingStatementTranslations } from "./billing-statements";
import { billingPricingTranslations } from "./billing-pricing";
import { enTranslations } from "./en";
import { jaTranslations } from "./ja";
import { ruTranslations } from "./ru";
import { adminResourcesRuTranslations } from "./admin-resources-ru";
import { adminDomainRuTranslations } from "./admin-domain-ru";
import { adminWorkflowTranslations } from "./admin-workflows";
import { apiKeyUsageTranslations } from "./api-key-usage";
import { auditFilterTranslations } from "./audit-filters";
import { dbEvolutionTranslations } from "./db-evolution";
import { loginHomeTranslations } from "./login-home";
import { modelGovernanceTranslations } from "./model-governance";
import { gatewayDocsTranslations } from "./gateway-docs";
import { playgroundTranslations } from "./playground";
import { pluginTranslations } from "./plugins";
import { providerConnectionTranslations } from "./provider-connection";
import { providerMonitoringTranslations } from "./provider-monitoring";
import { providerUpstreamProtocolTranslations } from "./provider-upstream-protocol";
import { routingTranslations } from "./routing";
import { codexImageTranslations } from "./codex-image";
import { scopedRoutingPolicyTranslations } from "./scoped-routing-policy";
import { securityTranslations } from "./security";
import { usageTranslations } from "./usage";
import { notificationTranslations } from "./notifications";
import syntheticDNSTranslations from "./synthetic-dns";

export const translations: Record<"en" | "ja" | "ru", Record<string, string>> = {
  en: { ...modelPricingSourceTranslations.en, ...providerPricingPeriodsTranslations.en, ...providerModelImportTranslations.en, ...providerManualModelsTranslations.en, ...overviewBoundsTranslations.en, ...subscriptionTranslations.en, ...billingCurrencyTranslations.en, ...modelCatalogNoticeTranslations.en, ...globalUsageTranslations.en, ...retrievalGuidanceTranslations.en, ...quotaPolicyTranslations.en, ...routeManagementTranslations.en, ...modelManagementTranslations.en, ...providerOnboardingTranslations.en, ...providerManagementTranslations.en, ...rerankTranslations.en, ...embeddingTranslations.en, ...semanticRoutingTranslations.en, ...apiKeyAccessTranslations.en, ...adminUICopyTranslations.en, ...billingStatementTranslations.en, ...billingPricingTranslations.en, ...enTranslations, ...adminWorkflowTranslations.en, ...apiKeyUsageTranslations.en, ...auditFilterTranslations.en, ...dbEvolutionTranslations.en, ...routingTranslations.en, ...codexImageTranslations.en, ...scopedRoutingPolicyTranslations.en, ...modelGovernanceTranslations.en, ...gatewayDocsTranslations.en, ...loginHomeTranslations.en, ...providerConnectionTranslations.en, ...providerMonitoringTranslations.en, ...providerUpstreamProtocolTranslations.en, ...usageTranslations.en, ...playgroundTranslations.en, ...pluginTranslations.en, ...securityTranslations.en, ...notificationTranslations.en, ...syntheticDNSTranslations.en },
  ja: { ...modelPricingSourceTranslations.ja, ...providerPricingPeriodsTranslations.ja, ...providerModelImportTranslations.ja, ...providerManualModelsTranslations.ja, ...overviewBoundsTranslations.ja, ...subscriptionTranslations.ja, ...billingCurrencyTranslations.ja, ...modelCatalogNoticeTranslations.ja, ...globalUsageTranslations.ja, ...retrievalGuidanceTranslations.ja, ...quotaPolicyTranslations.ja, ...routeManagementTranslations.ja, ...modelManagementTranslations.ja, ...providerOnboardingTranslations.ja, ...providerManagementTranslations.ja, ...rerankTranslations.ja, ...embeddingTranslations.ja, ...semanticRoutingTranslations.ja, ...apiKeyAccessTranslations.ja, ...adminUICopyTranslations.ja, ...billingStatementTranslations.ja, ...billingPricingTranslations.ja, ...jaTranslations, ...adminWorkflowTranslations.ja, ...apiKeyUsageTranslations.ja, ...auditFilterTranslations.ja, ...dbEvolutionTranslations.ja, ...routingTranslations.ja, ...codexImageTranslations.ja, ...scopedRoutingPolicyTranslations.ja, ...modelGovernanceTranslations.ja, ...gatewayDocsTranslations.ja, ...loginHomeTranslations.ja, ...providerConnectionTranslations.ja, ...providerMonitoringTranslations.ja, ...providerUpstreamProtocolTranslations.ja, ...usageTranslations.ja, ...playgroundTranslations.ja, ...pluginTranslations.ja, ...securityTranslations.ja, ...notificationTranslations.ja, ...syntheticDNSTranslations.ja },
  ru: { ...modelPricingSourceTranslations.ru, ...providerPricingPeriodsTranslations.ru, ...providerModelImportTranslations.ru, ...providerManualModelsTranslations.ru, ...subscriptionTranslations.ru, ...billingCurrencyTranslations.ru, ...modelCatalogNoticeTranslations.ru, ...globalUsageTranslations.ru, ...retrievalGuidanceTranslations.ru, ...routeManagementTranslations.ru, ...modelManagementTranslations.ru, ...providerOnboardingTranslations.ru, ...providerManagementTranslations.ru, ...rerankTranslations.ru, ...embeddingTranslations.ru, ...semanticRoutingTranslations.ru, ...apiKeyAccessTranslations.ru, ...adminUICopyTranslations.ru, ...ruTranslations, ...adminResourcesRuTranslations, ...adminDomainRuTranslations, ...providerUpstreamProtocolTranslations.ru, ...modelGovernanceTranslations.ru },
};
