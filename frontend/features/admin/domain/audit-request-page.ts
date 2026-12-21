export type AuditRequestStatus = "all" | "ok" | "error";
export type AuditRequestTimeRange = "all" | "15m" | "1h" | "24h";

export type AuditRequestPageParameters = {
  page: number;
  pageSize: number;
  includeSummary?: boolean;
	status: AuditRequestStatus;
	query: string;
	model?: string;
	apiKeyID?: string;
	timeRange?: string;
	since?: string;
	until?: string;
};

export type AuditRequestFilterParameters = Omit<AuditRequestPageParameters, "page" | "pageSize" | "includeSummary">;

export function auditRequestTimeRangeParameters(range: AuditRequestTimeRange, now: Date) {
	const durations: Record<Exclude<AuditRequestTimeRange, "all">, number> = {
		"15m": 15 * 60 * 1000,
		"1h": 60 * 60 * 1000,
		"24h": 24 * 60 * 60 * 1000,
	};
	if (range === "all") return { since: "", until: "", timeRange: "all" };
	return {
		since: new Date(now.getTime() - durations[range]).toISOString(),
		until: now.toISOString(),
	};
}

function auditRequestFilterQuery(parameters: AuditRequestFilterParameters) {
	const query = new URLSearchParams();
	query.set("status", parameters.status);
	query.set("q", parameters.query.trim());
	if (parameters.model?.trim()) query.set("model", parameters.model.trim());
	if (parameters.apiKeyID?.trim()) query.set("api_key_id", parameters.apiKeyID.trim());
	if (parameters.timeRange) query.set("time_range", parameters.timeRange);
	if (parameters.since) query.set("since", parameters.since);
	if (parameters.until) query.set("until", parameters.until);
	return query;
}

export function auditRequestPagePath(parameters: AuditRequestPageParameters) {
	const query = auditRequestFilterQuery(parameters);
	query.set("page", String(parameters.page));
	query.set("page_size", String(parameters.pageSize));
	if (parameters.includeSummary === false) query.set("include_summary", "false");
	return `/api/admin/audit/requests?${query.toString()}`;
}

export function auditRequestSummaryPath(parameters: AuditRequestFilterParameters) {
	return `/api/admin/audit/requests/summary?${auditRequestFilterQuery(parameters).toString()}`;
}
