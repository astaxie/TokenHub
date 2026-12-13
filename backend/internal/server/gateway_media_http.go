package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	pluginmeta "tokenhub/backend/internal/plugin"
)

func (s *Server) registerMediaRoutes() {
	for _, path := range []string{"/v1/audio/speech", "/v1/audio/transcriptions", "/v1/audio/translations", "/v1/images/variations", "/v1/videos/generations"} {
		s.registerPublicSingleMethodRoute(http.MethodPost, path, s.gatewayInFlight(s.handleMedia), jsonMethodNotAllowed(http.MethodPost))
	}
	s.registerPublicSingleMethodRoute(http.MethodGet, "/v1/tasks/{task_id}", s.gatewayInFlight(s.handleMediaTask), jsonMethodNotAllowed(http.MethodGet))
}

// Preserve managed image jobs and native client aliases, while allowing ordinary
// published image models to use the provider's complete Images API contract.
func (s *Server) handleCompatibleImages(w http.ResponseWriter, r *http.Request) {
	project, key, err := s.authenticate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit := max(s.config.MaxMultimodalRequestBytes, int64(maxImageEditRequestBytes))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeError(w, r, NewHTTPError(413, "request_too_large", "Image request exceeds the configured request size limit"))
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	request, decodeErr := decodeMediaRequest(w, r, limit)
	model := request.model()
	managed, _ := s.imageGenerationModelsAndDefault()
	alias := imageGenerationRequest{Model: model}
	s.applyImageGenerationRequestAliases(r, &alias)
	if model == "" || imageModelIsSupported(model, managed) || alias.Model != model {
		r.Body = io.NopCloser(bytes.NewReader(data))
		if strings.HasSuffix(r.URL.Path, "/edits") {
			s.handleImageEdits(w, r)
		} else {
			s.handleImageGenerations(w, r)
		}
		return
	}
	if int64(len(data)) > s.config.MaxMultimodalRequestBytes {
		writeError(w, r, NewHTTPError(413, "request_too_large", "Image request exceeds the configured request size limit"))
		return
	}
	if decodeErr != nil {
		writeError(w, r, decodeErr)
		return
	}
	s.handleAdmittedMedia(w, r, project, key, request)
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	project, key, err := s.authenticate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	request, err := decodeMediaRequest(w, r, s.config.MaxMultimodalRequestBytes)
	if err == nil {
		err = s.resolveMediaTaskReferences(r.Context(), project, key, &request)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.handleAdmittedMedia(w, r, project, key, request)
}

func (s *Server) handleAdmittedMedia(w http.ResponseWriter, r *http.Request, project Project, key APIKey, request mediaRequest) {
	model := request.model()
	audit := guardrailAuditSummary{Model: model}
	admittedAt := time.Now().UTC()
	call, err := s.admitRoutedCall(w, r, project, key, model, request.stream(), request.tokenReservation())
	if err != nil {
		w.Header().Set("x-request-id", s.finishRejectedCall(r, admittedAt, project, key, model, request.stream(), err, audit))
		writeError(w, r, err)
		return
	}
	call.RouteProtocol = strings.TrimPrefix(r.URL.Path, "/v1/")
	if request.Task != nil {
		call.RouteProtocol = "tasks"
	}
	err = s.runMediaPreflight(r, &call, &request)
	if err == nil {
		err = s.validateMediaTaskOwnership(call, request)
	}
	if err == nil {
		audit.Guardrail, err = s.evaluateOutboundGuardrails(r.Context(), call.Project.ID, mediaGuardrailTargets(request.Fields))
		if err == nil && len(audit.Guardrail.Replacements) > 0 {
			err = request.validateAudioGuardrailBounds()
		}
		audit.Guardrail.Replacements = nil
	}
	if err != nil {
		err = sanitizeMediaError(call.RouteProtocol, err)
		s.finishFailedRoutedCall(r, RoutedCall{Call: call}, nil, Usage{}, err, audit)
		writeError(w, r, err)
		return
	}
	routed, err := s.prepareAdmittedRoutedCall(r.Context(), call, model)
	if err != nil {
		err = sanitizeMediaError(call.RouteProtocol, err)
		s.finishFailedRoutedCall(r, routed, nil, Usage{}, err, audit)
		writeError(w, r, err)
		return
	}
	routes := routed.Routes[:0]
	for _, route := range routed.Routes {
		if s.routeSupportsMedia(routed.Call, route, request) && request.matchesTaskRoute(route) {
			routes = append(routes, route)
		}
	}
	routed.Routes = routes
	if len(routes) == 0 {
		var err error = NewHTTPError(501, "provider_capability_not_supported", "Publish a media model with a compatible provider or matching provider_call hook")
		if request.requiresNativeTranscription() {
			err = NewHTTPError(501, "provider_capability_not_supported", "Multipart audio requires a native transcription adapter")
		} else if request.hasTaskBinding() {
			err = mediaTaskRouteUnavailable()
		}
		s.finishFailedRoutedCall(r, routed, nil, Usage{}, err, audit)
		writeError(w, r, err)
		return
	}
	var textEvidence *TextUsageEvidence
	result, route, usage, attempts, err := executeRoutedWithStore(r.Context(), s.store, routed, false, func(ctx context.Context, route RouteSelection, _ bool, _ int) (result mediaResponse, usage Usage, err error) {
		defer func() { err = sanitizeMediaError(call.RouteProtocol, err) }()
		prepared, err := s.prepareRouteForUpstream(ctx, route)
		if err != nil {
			return mediaResponse{}, Usage{}, err
		}
		if !s.mediaTaskAccountMatches(request, prepared) {
			return mediaResponse{}, Usage{}, mediaTaskRouteUnavailable()
		}
		upstream := request
		upstream.Fields = cloneRawJSON(request.Fields, 0)
		if err := s.runGatewayRequestTransformHooks(ctx, routed.Call, prepared, upstream.Fields, call.RouteProtocol, upstream.applyPatch); err != nil {
			return mediaResponse{}, Usage{}, err
		}
		endpoint := strings.TrimPrefix(r.URL.Path, "/v1")
		if request.Task != nil {
			endpoint = "/tasks"
		}
		var providerEvidence *TextUsageEvidence
		if endpoint == "/audio/speech" {
			// Both sides measure the input sent after request transforms, using
			// their own counting rules.
			metric, _ := textPriceMetric(routed.Call.Model.Metadata)
			textEvidence = captureTextEvidence(upstream.Fields, metric)
			if snapshot := route.MeteringSnapshot; snapshot != nil && snapshot.LegacyModel != nil {
				metric, _ = textPriceMetric(snapshot.LegacyModel.Metadata)
				if evidence := captureTextEvidence(upstream.Fields, metric); evidence != nil {
					providerEvidence = evidence
				}
			}
		}
		result, usage, err = s.invokeMediaRoute(ctx, routed.Call, prepared, endpoint, upstream)
		if mediaProviderTextEvidenceBillable(err) {
			usage.providerTextEvidence = providerEvidence
		}
		result.BindingRoute = &prepared
		if request.Task != nil {
			usage = Usage{}
		}
		return result, usage, err
	})
	if err != nil {
		err = sanitizeMediaError(call.RouteProtocol, err)
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, audit)
		writeError(w, r, err)
		return
	}
	s.store.MarkRouteUsed(route.Route.ID)
	s.store.MarkProviderResourceUsed(routeResourceID(route))
	bindingRoute := route
	if result.BindingRoute != nil {
		bindingRoute = *result.BindingRoute
	}
	if request.Task != nil {
		err = rewriteMediaTaskResult(&result, *request.Task, request.UpstreamTaskID)
	} else {
		err = s.bindMediaSubmission(r, routed.Call, bindingRoute, &result)
	}
	protectTaskIdentity := request.Task != nil || mediaTaskSubmissionPath(r.URL.Path)
	identity := mediaTaskResponseIdentity(result, request.Task != nil)
	if err == nil {
		if request.Task != nil {
			err = redactMediaTaskResult(&result, bindingRoute.Provider)
		}
		if err == nil {
			providerEvidence := usage.providerTextEvidence
			result, usage, err = s.finishMediaHooks(r.Context(), routed.Call, route, result, usage)
			usage.providerTextEvidence = providerEvidence
		}
	}
	if err == nil && protectTaskIdentity && identity != mediaTaskResponseIdentity(result, request.Task != nil) {
		err = NewHTTPError(502, "gateway_hook_response_invalid", "Gateway plugin cannot change media task identifiers")
	}
	if request.Task != nil {
		if err == nil {
			err = redactMediaTaskResult(&result, bindingRoute.Provider)
		}
		usage = Usage{}
	}
	if err == nil && request.Task == nil {
		usage = s.attributeTextUsage(routed.Call, textEvidence, usage)
	}
	attempts = attemptsWithAttributedUsage(routed.Call, attempts, route, usage)
	if err != nil {
		err = sanitizeMediaError(call.RouteProtocol, err)
		s.finishFailedRoutedCall(r, routed, attempts, usage, err, audit)
		writeError(w, r, err)
		return
	}
	s.finishRoutedCall(r, GatewayCallCompletion{Call: routed.Call, Route: route, Usage: usage, Attempts: attempts, StatusCode: result.Status, RequestPayload: audit, ResponsePayload: map[string]any{"content_type": result.ContentType, "bytes": len(result.Body)}})
	s.writeRouteHeaders(w, routed.Call, route, len(attempts))
	w.Header().Set("Content-Type", firstNonEmpty(result.ContentType, "application/octet-stream"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(result.Status)
	_, _ = w.Write(result.Body)
}

// Only a successful invocation or an ambiguous outcome can represent text the
// provider may have accepted. Local policy/client rejections and known egress
// failures happen before a billable request reaches the upstream.
func mediaProviderTextEvidenceBillable(err error) bool {
	if err == nil {
		return true
	}
	switch providerErrorDisposition(err) {
	case ProviderErrorOutcomeUnknown, ProviderErrorStreamCommitted:
		return true
	default:
		return false
	}
}

func (m *mediaRequest) applyPatch(data json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := decodeGatewayHookRequestPatch(data, &fields); err != nil {
		return err
	}
	patched := *m
	patched.Fields = fields
	if m.Task != nil && (!mediaTaskStringFieldEqual(m.Fields, fields, "task_id") || !mediaTaskStringFieldEqual(m.Fields, fields, "language")) {
		return mediaTaskPatchInvalid("Gateway plugin cannot change the media task identity or language")
	}
	if err := m.validateTaskReferencePatch(fields); err != nil {
		return err
	}
	if err := patched.validateStream(); err != nil {
		return NewHTTPError(http.StatusBadGateway, "gateway_hook_patch_invalid", "Gateway plugin returned an invalid media stream mode")
	}
	if err := validateGatewayHookRequestInvariant(m.model(), m.stream(), patched.model(), patched.stream()); err != nil {
		return err
	}
	if err := patched.validateAudioFiles(); err != nil {
		return NewHTTPError(http.StatusBadGateway, "gateway_hook_patch_invalid", "Gateway plugin returned invalid transcription file fields")
	}
	if err := patched.validateAudioPatchBounds(patched.model()); err != nil {
		return err
	}
	m.Fields = fields
	m.patched = true
	m.guardrailMasked = false
	return nil
}

func mediaGuardrailTargets(fields map[string]json.RawMessage) []guardrailTextTarget {
	var targets []guardrailTextTarget
	for _, name := range []string{"input", "instructions", "prompt", "negative_prompt", "text", "multi_prompt"} {
		var value any
		if decodeResponsesJSON(fields[name], &value) == nil {
			appendMediaResponseTextTargets(&targets, value, name, func(value any) {
				setRawJSONField(fields, name, value, true)
			})
		}
	}
	return targets
}

func (s *Server) runMediaPreflight(r *http.Request, call *CallContext, request *mediaRequest) error {
	ctx := r.Context()
	if err := s.runGatewayAuthContextHooks(ctx, call, r.Header); err != nil {
		return err
	}
	if err := s.runGatewayDecodeNormalizeHooks(ctx, *call, r.Header, request.Fields, request.applyPatch); err != nil {
		return err
	}
	if err := s.runGatewayAdmissionHooks(ctx, *call, r.Header, request.Fields, request.tokenReservation()); err != nil {
		return err
	}
	if err := s.runGatewayPrivacyPreHooks(ctx, *call, r.Header, request.Fields, request.applyPatch); err != nil {
		return err
	}
	if err := s.runGatewayGuardrailPreHooks(ctx, *call, request.Fields, mediaGuardrailTargets(request.Fields), request.applyPatch); err != nil {
		return err
	}
	return s.runGatewayContextOptimizeHooks(ctx, *call, request.Fields, request.applyPatch)
}

func (s *Server) finishMediaHooks(ctx context.Context, call CallContext, route RouteSelection, result mediaResponse, usage Usage) (mediaResponse, Usage, error) {
	if mediaResponseIsSSE(result.ContentType) {
		return s.finishMediaStreamHooks(ctx, call, route, result, usage)
	}
	hasHooks := false
	for _, stage := range []pluginmeta.GatewayHookStage{pluginmeta.StageResponsePost, pluginmeta.StageGuardrailPost, pluginmeta.StageUsageAttribution} {
		hasHooks = hasHooks || len(s.gatewayRouteHooksForRoute(stage, route, call.RouteProtocol, true)) > 0
	}
	if !hasHooks {
		return result, usage, nil
	}
	jsonResponse := mediaResponseIsJSON(result.ContentType)
	var payload any
	if jsonResponse {
		payload = json.RawMessage(result.Body)
	} else {
		payload = map[string]any{"data_base64": base64.StdEncoding.EncodeToString(result.Body)}
	}
	payload, err := s.runGatewayResponsePostHooks(ctx, call, route, payload, call.RouteProtocol)
	if err != nil {
		return result, usage, err
	}
	payload, err = s.runGatewayGuardrailPostHooks(ctx, call, route, payload, usage, call.RouteProtocol)
	if err != nil {
		return result, usage, err
	}
	attributed, err := s.runGatewayUsageAttributionHooks(ctx, call, route, payload, usage, call.RouteProtocol)
	if err != nil {
		return result, usage, err
	}
	usage = attributed
	data, err := encodeMediaPostHookResponse(payload, jsonResponse, maxMediaResponseBytes)
	if err != nil {
		return result, usage, err
	}
	result.Body = data
	return result, usage, nil
}
