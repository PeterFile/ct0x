package domain

import (
	"encoding/hex"
	"path/filepath"
)

type ProviderAccount struct {
	ID           ID     `json:"id"`
	ProviderID   string `json:"provider_id"`
	Label        string `json:"label"`
	Priority     int    `json:"priority"`
	Paused       bool   `json:"paused"`
	Default      bool   `json:"default"`
	Revision     int64  `json:"revision"`
	AuthRevision int64  `json:"auth_revision"`
}

type AccountPolicy struct {
	AccountID    ID    `json:"account_id"`
	AuthRevision int64 `json:"auth_revision,omitempty"`
}

type AccountAssignment struct {
	AccountID ID     `json:"-"`
	OwnerID   ID     `json:"owner_id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Channel   string `json:"channel,omitempty"`
	Fixed     bool   `json:"fixed"`
}

type ProviderAccountStatus struct {
	Assignments []AccountAssignment `json:"assignments,omitempty"`
	ProviderAccount
	LoginCommand string `json:"login_command"`
	AuthPresent  bool   `json:"auth_present"`
}

type ProviderAccountInput struct {
	ProviderID string `json:"provider_id"`
	Label      string `json:"label"`
}

type ProviderAccountUpdate struct {
	Revision int64   `json:"revision"`
	Label    *string `json:"label,omitempty"`
	Priority *int    `json:"priority,omitempty"`
	Paused   *bool   `json:"paused,omitempty"`
	Default  *bool   `json:"default,omitempty"`
	Reauth   bool    `json:"reauth,omitempty"`
}

func AccountHome(dataDir string, id ID) string {
	if !filepath.IsAbs(dataDir) || len(id) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(string(id)); err != nil {
		return ""
	}
	return filepath.Join(dataDir, "accounts", string(id))
}
