package provider

import (
	"context"
	"encoding/json"
	"strings"

	"agentworkspace/internal/domain"
)

const channelNamingInstructions = "As the channel administrator, give this conversation a concise, specific title in Simplified Chinese. Use the topic of the first exchange. Return only the title field, at most 24 characters. Omit private details and formatting."

const channelNamingSchema = `{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string","minLength":1,"maxLength":24}}}`

func (g *MachineModelGateway) NameChannel(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
	if ctx.Err() != nil || req.Bind == nil || req.AdministratorID == "" || req.Route.ProviderID == "" ||
		req.Route.AccountID != "" || strings.TrimSpace(req.Question) == "" || strings.TrimSpace(req.Reply) == "" {
		return "", domain.Invalid
	}
	data, err := json.Marshal(map[string]string{"question": req.Question, "reply": req.Reply})
	if err != nil || len(data) > 8192 {
		return "", domain.Invalid
	}
	reply, err := g.runBoundMachine(ctx, req.Route.ProviderID, MachineModelRequest{
		Purpose: MachineModelNaming, Model: req.Route.Model, Prompt: string(data), Bind: req.Bind,
		Instructions: channelNamingInstructions, Developer: inspectionDeveloper,
		Schema: json.RawMessage(channelNamingSchema), MaxOutput: 512,
	})
	if err != nil {
		return "", domain.Unavailable
	}
	var title string
	if len(reply.Text) > 512 || decodeExactJSONObject([]byte(reply.Text), map[string]any{"title": &title}, false) != nil || !validDriverText(title) {
		return "", domain.Invalid
	}
	return title, nil
}
