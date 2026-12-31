package server

func playgroundRouteAttempts(attempts []RouteAttempt) []PlaygroundRouteAttempt {
	out := make([]PlaygroundRouteAttempt, 0, len(attempts))
	for _, attempt := range attempts {
		out = append(out, PlaygroundRouteAttempt{
			Route:          playgroundRouteSummary(attempt.Selection),
			Status:         attempt.Status,
			UpstreamStatus: attempt.UpstreamStatus,
			Code:           attempt.ErrorCode,
			Error:          attempt.Error,
			Invoked:        attempt.Invoked,
			LatencyMS:      attempt.LatencyMS,
			Usage:          attempt.Usage,
			StartedAt:      attempt.StartedAt,
			EndedAt:        attempt.EndedAt,
		})
	}
	return out
}

func playgroundRouteSummary(route RouteSelection) PlaygroundRouteSummary {
	summary := PlaygroundRouteSummary{
		RouteID:          route.Route.ID,
		ProviderID:       route.Provider.ID,
		ProviderName:     route.Provider.Name,
		ResourceID:       routeResourceID(route),
		ProviderModel:    route.ProviderModel,
		Priority:         route.Route.Priority,
		ResourcePriority: routeResourcePriority(route),
		Weight:           routeWeight(route.Route),
		QualityScore:     routeQualityScore(route.Route),
		CostScore:        routeCostScore(route.Route),
		Strategy:         routeStrategy(route.Route),
		EffectiveWeight:  routeEffectiveWeight(route),
		Samples:          route.Runtime.Samples,
		SuccessRate:      route.Runtime.SuccessRate,
		LatencyMS:        route.Runtime.LatencyMS,
	}
	if route.Resource != nil {
		summary.ResourceName = route.Resource.Name
	}
	return summary
}
