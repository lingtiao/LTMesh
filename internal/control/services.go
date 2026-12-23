package control

import (
	"encoding/hex"
	"fmt"
	"strings"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

// normalizeService validates and canonicalizes one owner-published service.
// In strict mode unknown/duplicate allowed peers and oversized lists are
// rejected; in sanitize mode (loading or reloading persisted state) stale or
// duplicate entries are filtered out instead.
func normalizeService(ownerHex string, svc Service, members map[string]MemberConfig, strict bool) (Service, error) {
	svc.OwnerPublicKey = ownerHex
	svc.Name = strings.TrimSpace(svc.Name)
	if err := config.ValidateName("service name", svc.Name); err != nil {
		return Service{}, errorMessage(ErrorInvalidService, err.Error())
	}
	svc.Protocol = strings.ToLower(strings.TrimSpace(svc.Protocol))
	if svc.Protocol != "tcp" && svc.Protocol != "udp" {
		return Service{}, errorMessage(ErrorInvalidService, fmt.Sprintf("service %q protocol must be tcp or udp", svc.Name))
	}
	if svc.Port < 1 || svc.Port > 65535 {
		return Service{}, errorMessage(ErrorInvalidService, fmt.Sprintf("service %q port must be 1..65535", svc.Name))
	}
	if len(svc.AllowedPeers) > config.MaxPeers {
		if strict {
			return Service{}, errorMessage(ErrorInvalidService, fmt.Sprintf("service %q has too many allowed_peers", svc.Name))
		}
		svc.AllowedPeers = svc.AllowedPeers[:config.MaxPeers]
	}
	allowed := make([]string, 0, len(svc.AllowedPeers))
	seen := make(map[string]struct{}, len(svc.AllowedPeers))
	for _, raw := range svc.AllowedPeers {
		key, err := identity.ParsePublicKey(strings.TrimSpace(raw))
		if err != nil {
			if strict {
				return Service{}, errorMessage(ErrorInvalidService, fmt.Sprintf("service %q allowed_peers: %v", svc.Name, err))
			}
			continue
		}
		keyHex := hex.EncodeToString(key)
		if keyHex == ownerHex {
			if strict {
				return Service{}, errorMessage(ErrorUnauthorizedPeer, "service owner cannot be in allowed_peers")
			}
			continue
		}
		if _, exists := seen[keyHex]; exists {
			if strict {
				return Service{}, errorMessage(ErrorInvalidService, fmt.Sprintf("service %q duplicates an allowed peer", svc.Name))
			}
			continue
		}
		if _, ok := members[keyHex]; !ok {
			if strict {
				return Service{}, errorMessage(ErrorUnauthorizedPeer, "allowed_peers contains a node that is not a member of this network")
			}
			continue
		}
		seen[keyHex] = struct{}{}
		allowed = append(allowed, keyHex)
	}
	svc.AllowedPeers = allowed
	return svc, nil
}

// normalizeServiceList validates a full replacement service list. The list is
// the caller's complete published set: an empty list removes all old services.
func normalizeServiceList(ownerHex string, list []Service, members map[string]MemberConfig, strict bool) ([]Service, error) {
	if len(list) > config.MaxServices {
		if strict {
			return nil, errorMessage(ErrorTooManyServices, fmt.Sprintf("services has %d entries; maximum is %d", len(list), config.MaxServices))
		}
		list = list[:config.MaxServices]
	}
	normalized := make([]Service, 0, len(list))
	seenNames := make(map[string]struct{}, len(list))
	seenEndpoints := make(map[string]struct{}, len(list))
	for _, svc := range list {
		canonical, err := normalizeService(ownerHex, svc, members, strict)
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		if _, exists := seenNames[canonical.Name]; exists {
			if strict {
				return nil, errorMessage(ErrorInvalidService, fmt.Sprintf("duplicate service name %q", canonical.Name))
			}
			continue
		}
		endpoint := canonical.Protocol + "/" + fmt.Sprintf("%d", canonical.Port)
		if _, exists := seenEndpoints[endpoint]; exists {
			if strict {
				return nil, errorMessage(ErrorInvalidService, fmt.Sprintf("duplicate service endpoint %s", endpoint))
			}
			continue
		}
		seenNames[canonical.Name] = struct{}{}
		seenEndpoints[endpoint] = struct{}{}
		normalized = append(normalized, canonical)
	}
	return normalized, nil
}

func serviceAllows(service Service, peerHex string) bool {
	for _, key := range service.AllowedPeers {
		if key == peerHex {
			return true
		}
	}
	return false
}
