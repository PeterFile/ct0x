package domain

import "context"

type InspectionModel interface {
	InspectProject(context.Context, InspectionModelRequest) (InspectionModelReply, error)
}

type InspectionModelRequest struct {
	ProviderID string
	Model      string
	Prompt     string
	Bind       func(ProviderEvent) error
}

type InspectionModelReply struct {
	Proposals  []InspectionProposal
	Model      string
	Dispatched bool
	Accounting *InferenceAccounting
}

type InspectionProposal struct {
	Source int    `json:"source"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}
