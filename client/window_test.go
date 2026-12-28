package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestWindowNavigation(t *testing.T) {
	const home = "http://127.0.0.1:31999/"
	navigate := onlyHome(home)
	for _, target := range []string{
		home, home + "api/v1/events", home + "?target=other",
		"http://127.0.0.1:32000/", "https://example.org/", "about:blank", "data:text/html,ct0x",
	} {
		for _, user := range []bool{false, true} {
			event := &mygo.NavigateEvent{URL: target, UserInitiated: user}
			navigate(event)
			if event.DefaultPrevented() != (target != home) {
				t.Errorf("unexpected navigation decision for %q, user initiated %t", target, user)
			}
		}
	}
}
