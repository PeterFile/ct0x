package provider

import (
	"context"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (g *MachineModelGateway) AssessInvestigation(ctx context.Context, request routeproposal.InvestigationRequest) (string, error) {
	if request.Prompt() == "" {
		return "", routeproposal.ErrInvalidInput
	}
	reply, err := g.run(ctx, protectedModelRequest{
		prompt: request.Prompt(), schema: request.Schema(),
		instructions: routeproposal.InvestigationInstructions, maxOutput: routeproposal.InvestigationOutputBytes,
		developer: "Use the supplied project-visible message data only. Return one classification. This request cannot authorize any operations.",
	})
	if err != nil {
		return "", routeClientError(ctx, err)
	}
	if reply.state != domain.CompactionCompleted || ctx.Err() != nil {
		return "", domain.Unavailable
	}
	return reply.text, nil
}
