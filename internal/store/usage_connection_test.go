package store

import (
	"database/sql"
	"testing"
)

func TestUsagePrefersResolvedConnectionModel(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := "WITH r(receipt_json, updated_at) AS (VALUES (?, 'now')), route(model) AS (VALUES (?)) SELECT " + runUsageEvidence + " FROM r, route"
	for _, tc := range []struct{ receipt, want string }{
		{`{"provider":{"connection":{"resolved_model":{"provider":"upstream","model":"actual"}}},"context_window":{"model":"window"}}`, "actual"},
		{`{"provider":{"connection":{"resolved_model":{"model":""}}},"context_window":{"model":"window"}}`, "window"},
		{`{"provider":{}}`, "planned"},
	} {
		var model string
		var at, calls, usage, accounting any
		if err := db.QueryRow(query, tc.receipt, "planned").Scan(&at, &model, &calls, &usage, &accounting); err != nil {
			t.Fatal(err)
		}
		if model != tc.want {
			t.Errorf("receipt %s: got %q, want %q", tc.receipt, model, tc.want)
		}
	}
}
