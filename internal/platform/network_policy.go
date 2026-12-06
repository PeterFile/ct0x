package platform

import (
	"errors"

	"agentworkspace/internal/domain"
)

func validateNetworkMode(mode domain.NetworkMode) error {
	if mode == "" || mode.Valid() {
		return nil
	}
	return domain.Problem{Code: domain.Invalid, Message: "网络模式只能选择离线或公网准出"}
}

func policyNetworkMode(r domain.Reader, p domain.Policy) (domain.NetworkMode, error) {
	mode := p.NetworkMode
	if p.ID != "" && p.ThreadID != "" {
		channel := domain.Scope{ProjectID: p.ProjectID, ChannelID: p.ChannelID}
		base, err := r.Policy(channel)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return "", err
		}
		mode = base.NetworkMode
	}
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
