package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

type adapterAccount struct {
	driver *adapterDriver
}

func (a adapterAccount) AccountAuthPresent(ctx context.Context, home string) bool {
	return a.driver.accountAuthPresent(ctx, home)
}

func (d *adapterDriver) accountAuthPresent(ctx context.Context, home string) bool {
	if ctx.Err() != nil || !d.Capabilities.Accounts || d.AccountSpec == nil {
		return false
	}
	_, err := accountCredential(home, d.AccountSpec.CredentialFile)
	return err == nil
}

func (d *adapterDriver) accountEnvironment(req domain.RunRequest) []string {
	if req.AccountHome == "" || !d.Capabilities.Accounts || d.AccountSpec == nil {
		return nil
	}
	return []string{d.AccountSpec.HomeEnvVar + "=" + req.AccountHome}
}

func (d *adapterDriver) withFeatures() AgentDriver {
	host := &terminalAdapterDriver{d}
	session := &compactAdapterDriver{d}
	account := adapterAccount{d}
	c := d.Capabilities
	switch {
	case c.Terminal && c.Compact && c.Accounts:
		return struct {
			*terminalAdapterDriver
			SessionCompactor
			adapterAccount
		}{host, session, account}
	case c.Terminal && c.Accounts:
		return struct {
			*terminalAdapterDriver
			adapterAccount
		}{host, account}
	case c.Terminal && c.Compact:
		return struct {
			*terminalAdapterDriver
			SessionCompactor
		}{host, session}
	case c.Terminal:
		return host
	case c.Compact && c.Accounts:
		return struct {
			*compactAdapterDriver
			adapterAccount
		}{session, account}
	case c.Compact:
		return session
	case c.Accounts:
		return struct {
			*adapterDriver
			adapterAccount
		}{d, account}
	default:
		return d
	}
}
