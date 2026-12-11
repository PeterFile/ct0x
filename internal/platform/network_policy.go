package platform

import "agentworkspace/internal/domain"

func validateNetworkMode(mode domain.NetworkMode) error {
	if mode == "" || mode.Valid() {
		return nil
	}
	return domain.Problem{Code: domain.Invalid, Message: "网络模式只能选择离线或公网准出"}
}

func policyNetworkMode(r domain.Reader, p domain.Policy) (domain.NetworkMode, error) {
	mode := p.NetworkMode
	if mode != nil {
		if err := validateNetworkMode(*mode); err != nil {
			return "", err
		}
		if *mode != "" {
			return *mode, nil
		}
	}
	if p.Tier == domain.AuthorizedWrite {
		return domain.NetworkPublicEgress, nil
	}
	return domain.NetworkOffline, nil
}
