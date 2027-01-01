// Copyright AGNTCY Contributors (https://github.com/agntcy)
// SPDX-License-Identifier: Apache-2.0

package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/agntcy/dir-runtime/discovery/types"
	"github.com/agntcy/dir-runtime/utils"
	runtimev1 "github.com/agntcy/dir/api/runtime/v1"
)

const ResolverType types.WorkloadResolverType = "a2a"

var logger = utils.NewLogger("resolver", "a2a")

// resolver resolves A2A services on workloads.
type resolver struct {
	timeout    time.Duration
	paths      []string
	client     *http.Client
	labelKey   string
	labelValue string
}

// NewResolver creates a new A2A resolver.
func NewResolver(cfg Config) types.WorkloadResolver {
	return &resolver{
		timeout: cfg.Timeout,
		paths:   cfg.Paths,
		client: &http.Client{
			Timeout: cfg.Timeout,
		},
		labelKey:   cfg.LabelKey,
		labelValue: cfg.LabelValue,
	}
}

// Name returns the resolver name.
func (r *resolver) Name() types.WorkloadResolverType {
	return ResolverType
}

// CanResolve returns whether this resolver can resolve the workload.
func (r *resolver) CanResolve(workload *runtimev1.Workload) bool {
	// If workload does not have a label key with expected value, skip it
	labelValue, hasLabel := workload.GetLabels()[r.labelKey]
	if !hasLabel || !strings.EqualFold(labelValue, r.labelValue) {
		return false
	}

	// Only resolve workloads with an endpoint that can serve HTTP
	return len(probeOrigins(workload)) > 0
}

// Resolve probes A2A endpoints on the workload.
//
//nolint:nosprintfhostport
func (r *resolver) Resolve(ctx context.Context, workload *runtimev1.Workload) (any, error) {
	// Build list of URLs to try
	var urls []string

	for _, origin := range probeOrigins(workload) {
		for _, path := range r.paths {
			urls = append(urls, origin+path)
		}
	}

	logger.Info("probing URLs", "workload", workload.GetId(), "urls", strings.Join(urls, ","))

	// Try each URL
	for _, url := range urls {
		result := r.probeURL(ctx, url)
		if result != nil {
			logger.Info("scraped successfully", "workload", workload.GetId())

			return result, nil
		}
	}

	// All failed
	return nil, fmt.Errorf("no reachable A2A endpoints found for workload %s", workload.GetId())
}

// Apply implements types.WorkloadResolver.
func (r *resolver) Apply(ctx context.Context, workload *runtimev1.Workload, result any) error {
	// Convert result to map
	data, err := utils.InterfaceToStruct(result)
	if err != nil {
		return fmt.Errorf("failed to convert result to struct: %w", err)
	}

	// Update A2A field on workload
	if workload.GetServices() == nil {
		workload.Services = &runtimev1.WorkloadServices{}
	}

	workload.Services.A2A = data

	// Promote the bindings the card advertises into locators, so the workload carries the
	// addresses it answers on and not only the ones the runtime could observe. Promoted
	// locators join the observed ones rather than replacing them: CanResolve gates on an
	// HTTP-capable origin, and dropping those would leave the workload permanently
	// unresolvable.
	if card, ok := result.(map[string]any); ok {
		workload.Locators = types.MergeLocators(workload.GetLocators(), cardLocators(card))
	}

	return nil
}

// probeURL probes a single URL.
func (r *resolver) probeURL(ctx context.Context, url string) map[string]any {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}

	//nolint:gosec // G704: URL from workload discovery (addr/port) and configured paths; discovery source trusted, probe only.
	resp, err := r.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	// Expect HTTP 200 OK
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	// Read returned body as metadata
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || len(result) == 0 {
		return nil
	}

	return result
}

// probeOrigins returns the HTTP(S) origins (scheme://host:port) to probe for a workload's locators.
// The locator's declared protocol decides, not its URL scheme: a tcp locator's application
// protocol is unknown, so both http and https are tried; http and https locators are probed
// with that scheme; other protocols (slim, grpc, …) are skipped even if their URL looks like HTTP.
func probeOrigins(workload *runtimev1.Workload) []string {
	var origins []string

	for _, locator := range workload.GetLocators() {
		u, err := url.Parse(locator.GetUrl())
		if err != nil || u.Host == "" {
			continue
		}

		var schemes []string

		switch protocol := strings.ToLower(locator.GetProtocol()); protocol {
		case types.LocatorProtocolTCP:
			schemes = []string{types.LocatorProtocolHTTP, types.LocatorProtocolHTTPS}
		case types.LocatorProtocolHTTP, types.LocatorProtocolHTTPS:
			schemes = []string{protocol}
		}

		for _, scheme := range schemes {
			origins = append(origins, scheme+"://"+u.Host)
		}
	}

	return origins
}
