package provider

import (
	"encoding/json"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCodexPinnedVerificationCommandRequiresMatchingCompletion(t *testing.T) {
	var got []domain.NativeVerificationCommand
	state := codexTurnEvents{thread: "one", turn: "two", verifyCWD: "/snapshot",
		verifiedCommands: map[string]bool{}, verifyEvent: func(e domain.ProviderEvent) error {
			got = append(got, *e.VerificationCommand)
			return nil
		}}
	for _, raw := range []string{
		`{"threadId":"one","turnId":"other","item":{"type":"commandExecution","id":"wrong-turn","command":"go test","cwd":"/snapshot","status":"completed","exitCode":0}}`,
		`{"threadId":"one","turnId":"two","item":{"type":"commandExecution","id":"wrong-cwd","command":"go test","cwd":"/author","status":"completed","exitCode":0}}`,
		`{"threadId":"one","turnId":"two","item":{"type":"commandExecution","id":"no-exit","command":"go test","cwd":"/snapshot","status":"completed","exitCode":null}}`,
		`{"threadId":"one","turnId":"two","item":{"type":"commandExecution","id":"real","command":"go test","cwd":"/snapshot","status":"completed","exitCode":0}}`,
		`{"threadId":"one","turnId":"two","item":{"type":"commandExecution","id":"real","command":"go test","cwd":"/snapshot","status":"completed","exitCode":0}}`,
	} {
		if err := state.consume(codexFrame{Method: "item/completed", Params: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || got[0].ItemID != "real" || got[0].ExitCode != 0 || len(got[0].CommandSHA256) != 64 {
		t.Fatalf("unexpected verified command receipts: %+v", got)
	}
}
