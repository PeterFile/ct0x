package contextpack

import (
	"errors"
	"strings"
	"testing"
)

func TestSummaryModelPromptAcceptsBoundManifest(t *testing.T) {
	snapshot, evidence := summaryFixture()
	request, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(request.ModelInput())
	if err := ValidateSummaryModelPrompt([]byte(prompt)); err != nil {
		t.Fatalf("bound manifest rejected: %v", err)
	}
	for name, invalid := range map[string]string{
		"oversized":          prompt + strings.Repeat(" ", 96<<10),
		"legacy schema":      strings.Replace(prompt, `"schema":2`, `"schema":1`, 1),
		"top-level scope":    strings.Replace(prompt, `"sources":`, `"scope":{},"sources":`, 1),
		"nested identity":    strings.Replace(prompt, `"content":`, `"message_id":"internal","content":`, 1),
		"duplicate field":    strings.Replace(prompt, `"handle":"s1"`, `"handle":"s1","handle":"s1"`, 1),
		"wrong handle":       strings.Replace(prompt, `"handle":"s1"`, `"handle":"foreign"`, 1),
		"wrong source type":  strings.Replace(prompt, `"source_kind":"local_user_chat"`, `"source_kind":null`, 1),
		"punctured sequence": strings.Replace(prompt, `"sequence":7`, `"sequence":3`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateSummaryModelPrompt([]byte(invalid)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected invalid manifest, got %v", err)
			}
		})
	}
}

func TestSummaryModelOutputSeparatesShapeFromSourceBinding(t *testing.T) {
	if err := ValidateSummaryModelOutput([]byte(validProposal)); err != nil {
		t.Fatal(err)
	}
	control := strings.Replace(validProposal, `"schema":2`, `"schema":2,"scope":{"project_id":"outside"}`, 1)
	if err := ValidateSummaryModelOutput([]byte(control)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted output carrying control fields: %v", err)
	}
	foreign := []byte(strings.Replace(validProposal, `"s3"`, `"s4"`, 1))
	if err := ValidateSummaryModelOutput(foreign); err != nil {
		t.Fatalf("shape validator resolved references: %v", err)
	}
	snapshot, evidence := summaryFixture()
	request, err := PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := request.BindProposal(foreign); !errors.Is(err, ErrInvalid) {
		t.Fatalf("binding accepted a foreign reference: %v", err)
	}
}
