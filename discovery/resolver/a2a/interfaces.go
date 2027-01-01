// Copyright AGNTCY Contributors (https://github.com/agntcy)
// SPDX-License-Identifier: Apache-2.0

package a2a

import (
	"net"
	"net/url"
	"strings"

	"github.com/agntcy/dir-runtime/discovery/types"
	runtimev1 "github.com/agntcy/dir/api/runtime/v1"
)

// cardInterfacesField is the agent card field listing the protocol bindings an agent answers on.
const cardInterfacesField = "supportedInterfaces"

// cardLocators returns a locator for every entry of the card's supportedInterfaces whose
// URL is dialable on its own and whose host an outside caller can reach. Entries naming
// only the agent, bindings outside the locator protocol vocabulary, and URLs that point
// at loopback, unspecified or cluster-internal hosts are dropped, see dialableURL and
// nonRoutableReason.
//
// Unlike the locators a runtime adapter observes, these are claims the workload makes about
// itself. A caller is expected to verify the peer when it dials, not to trust the inventory.
func cardLocators(card map[string]any) []*runtimev1.WorkloadLocator {
	interfaces, _ := card[cardInterfacesField].([]any)

	var locators []*runtimev1.WorkloadLocator

	for _, iface := range interfaces {
		entry, ok := iface.(map[string]any)
		if !ok {
			continue
		}

		rawURL, _ := entry["url"].(string)

		binding, _ := entry["protocolBinding"].(string)

		protocol, ok := locatorProtocol(binding)
		if !ok {
			if strings.TrimSpace(binding) != "" {
				logger.Warn("dropping A2A card interface with an unsupported protocolBinding",
					"protocolBinding", binding, "url", rawURL)
			}

			continue
		}

		dialable, ok := dialableURL(protocol, rawURL)
		if !ok {
			continue
		}

		if reason := nonRoutableReason(dialable); reason != "" {
			logger.Warn("dropping A2A card interface URL that no outside caller can dial",
				"url", dialable, "reason", reason)

			continue
		}

		locators = append(locators, &runtimev1.WorkloadLocator{Protocol: protocol, Url: dialable})
	}

	return locators
}

// locatorProtocol maps an A2A protocolBinding to the locator protocol vocabulary in
// discovery/types. Only listed bindings are emitted, so every locator protocol is one of
// the named constants a --locator-protocol or locatorProtocols caller can look up; an
// unknown binding is dropped with a warning instead of becoming a new protocol string.
func locatorProtocol(binding string) (string, bool) {
	switch normalized := strings.ToLower(strings.TrimSpace(binding)); normalized {
	case "slimrpc":
		return types.LocatorProtocolSLIM, true
	case "grpc":
		return types.LocatorProtocolGRPC, true
	case "jsonrpc":
		return types.LocatorProtocolJSONRPC, true
	case "http+json":
		return types.LocatorProtocolHTTPJSON, true
	case "http":
		return types.LocatorProtocolHTTP, true
	case "https":
		return types.LocatorProtocolHTTPS, true
	case "tcp":
		return types.LocatorProtocolTCP, true
	default:
		return "", false
	}
}

// dialableURL normalizes a card interface URL and reports whether it carries everything
// needed to open a connection, without relying on configuration the caller may not have.
//
// A unicast endpoint may arrive as a bare host:port, because the card library strips the
// scheme from GRPC interfaces. A bare endpoint gets the scheme of its protocol: grpc://
// for GRPC (the URL form a gRPC client takes) and http:// for the others.
//
// SLIM is the strict case: only the slim://host:port/name form survives. SLIM resolves a
// name to a route, but the node endpoint to connect to is not part of that resolution and
// has to come from the URL. The slimrpc://org/namespace/name form names the agent and not
// its node. Note that it does parse with a host, "org", so the port is what tells the two
// apart.
func dialableURL(protocol, rawURL string) (string, bool) {
	normalized := strings.TrimSpace(rawURL)
	if normalized == "" {
		return "", false
	}

	if !strings.Contains(normalized, "://") {
		if protocol == types.LocatorProtocolSLIM {
			return "", false
		}

		// A bare endpoint is parsed as http and rewritten below when its protocol
		// requires another scheme.
		normalized = "http://" + strings.TrimPrefix(normalized, "//")
	}

	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", false
	}

	if parsed.Host == "" {
		return "", false
	}

	if protocol == types.LocatorProtocolSLIM && parsed.Port() == "" {
		return "", false
	}

	if protocol == types.LocatorProtocolGRPC {
		// Every GRPC locator uses the grpc scheme, including one a card wrote as
		// http:// or https://.
		parsed.Scheme = types.LocatorProtocolGRPC
		normalized = parsed.String()
	}

	return normalized, true
}

// nonRoutableReason reports why a card interface URL cannot be dialed by a caller outside
// the workload's host or cluster, or "" when the host is routable. Such a URL is a
// declaration no consumer can use, so cardLocators drops it with a warning.
func nonRoutableReason(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return ""
	}

	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "loopback"
	}

	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return "loopback"
		}

		if ip.IsUnspecified() {
			return "unspecified"
		}
	}

	if host == "svc.cluster.local" || strings.HasSuffix(host, ".svc.cluster.local") {
		return "cluster-internal"
	}

	return ""
}
