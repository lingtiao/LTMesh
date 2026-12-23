package control

import (
	"encoding/hex"
	"fmt"
	"net"
	"strings"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

// normalizeRoute validates one gateway-published LAN route. In strict mode
// unknown/duplicate allowed peers and oversized lists are rejected; in
// sanitize mode persisted stale entries are filtered out.
func normalizeRoute(ownerHex string, route Route, members map[string]MemberConfig, strict bool) (Route, error) {
	route.OwnerPublicKey = ownerHex
	route.Name = strings.TrimSpace(route.Name)
	if err := config.ValidateName("route name", route.Name); err != nil {
		return Route{}, errorMessage(ErrorInvalidRoute, err.Error())
	}
	network, err := config.ParseLANCIDR("route cidr", route.CIDR)
	if err != nil {
		return Route{}, errorMessage(ErrorInvalidRoute, err.Error())
	}
	route.CIDR = network.String()
	if len(route.AllowedPeers) > config.MaxPeers {
		if strict {
			return Route{}, errorMessage(ErrorInvalidRoute, fmt.Sprintf("route %q has too many allowed_peers", route.Name))
		}
		route.AllowedPeers = route.AllowedPeers[:config.MaxPeers]
	}
	allowed := make([]string, 0, len(route.AllowedPeers))
	seen := make(map[string]struct{}, len(route.AllowedPeers))
	for _, raw := range route.AllowedPeers {
		key, err := identity.ParsePublicKey(strings.TrimSpace(raw))
		if err != nil {
			if strict {
				return Route{}, errorMessage(ErrorInvalidRoute, fmt.Sprintf("route %q allowed_peers: %v", route.Name, err))
			}
			continue
		}
		keyHex := hex.EncodeToString(key)
		if keyHex == ownerHex {
			if strict {
				return Route{}, errorMessage(ErrorUnauthorizedPeer, "route owner cannot be in allowed_peers")
			}
			continue
		}
		if _, exists := seen[keyHex]; exists {
			if strict {
				return Route{}, errorMessage(ErrorInvalidRoute, fmt.Sprintf("route %q duplicates an allowed peer", route.Name))
			}
			continue
		}
		if _, ok := members[keyHex]; !ok {
			if strict {
				return Route{}, errorMessage(ErrorUnauthorizedPeer, "allowed_peers contains a node that is not a member of this network")
			}
			continue
		}
		seen[keyHex] = struct{}{}
		allowed = append(allowed, keyHex)
	}
	route.AllowedPeers = allowed
	return route, nil
}

// normalizeRouteList validates a complete replacement route list for one
// gateway. Overlap inside one gateway is rejected as route_conflict.
func normalizeRouteList(ownerHex string, list []Route, members map[string]MemberConfig, strict bool) ([]Route, error) {
	if len(list) > config.MaxLANRoutes {
		if strict {
			return nil, errorMessage(ErrorTooManyRoutes, fmt.Sprintf("lan_routes has %d entries; maximum is %d", len(list), config.MaxLANRoutes))
		}
		list = list[:config.MaxLANRoutes]
	}
	kept := make([]Route, 0, len(list))
	seenNames := make(map[string]struct{}, len(list))
	keptNets := make([]*net.IPNet, 0, len(list))
	for _, raw := range list {
		route, err := normalizeRoute(ownerHex, raw, members, strict)
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		if _, exists := seenNames[route.Name]; exists {
			if strict {
				return nil, errorMessage(ErrorInvalidRoute, fmt.Sprintf("duplicate route name %q", route.Name))
			}
			continue
		}
		network, err := config.ParseLANCIDR("route cidr", route.CIDR)
		if err != nil {
			if strict {
				return nil, errorMessage(ErrorInvalidRoute, err.Error())
			}
			continue
		}
		overlapDuplicate := false
		for _, existing := range keptNets {
			if config.CIDRsOverlap(network, existing) && existing.String() == network.String() {
				overlapDuplicate = true
				break
			}
		}
		if overlapDuplicate {
			if strict {
				return nil, errorMessage(ErrorRouteConflict, fmt.Sprintf("route %q CIDR %s duplicates another route for the same owner", route.Name, route.CIDR))
			}
			continue
		}
		seenNames[route.Name] = struct{}{}
		keptNets = append(keptNets, network)
		kept = append(kept, route)
	}
	return kept, nil
}

func routesOverlap(a, b string) bool {
	an, err := config.ParseLANCIDR("route cidr", a)
	if err != nil {
		return false
	}
	bn, err := config.ParseLANCIDR("route cidr", b)
	if err != nil {
		return false
	}
	return config.CIDRsOverlap(an, bn)
}
