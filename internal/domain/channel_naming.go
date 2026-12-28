package domain

import "context"

type ChannelDiscussion struct {
	Scope
	Question string
	Reply    string
}

type ChannelNamingRequest struct {
	ChannelDiscussion
	AdministratorID ID
	Route           ExecutionRoute
	Bind            func(ProviderEvent) error
}

type ChannelNamer interface {
	NameChannel(context.Context, ChannelNamingRequest) (string, error)
}
