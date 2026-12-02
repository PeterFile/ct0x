package platform

import "agentworkspace/internal/domain"

func validWriteGrant(g domain.WorkspaceGrant, member domain.ID) bool {
	return g.MemberID == member && g.Status == domain.GrantActive && g.GrantInput.Scope == domain.ReadWrite
}

func writeGrants(r domain.Reader, scope domain.Scope, member domain.ID) ([]domain.WorkspaceGrant, error) {
	var grants []domain.WorkspaceGrant
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Grants(scope, q)
		if err != nil {
			return nil, err
		}
		for _, grant := range page.Items {
			if validWriteGrant(grant, member) {
				grants = append(grants, grant)
			}
		}
		if page.NextCursor == "" {
			return grants, nil
		}
		q.Before = page.NextCursor
	}
}

func policyWriteAllowed(p domain.Policy, member domain.ID, grants []domain.ID) bool {
	if p.TopicWrite != nil {
		return p.TopicWrite.MemberID == member && len(grants) == 1 && p.TopicWrite.GrantID == grants[0]
	}
	return p.Enabled && p.Tier == domain.AuthorizedWrite && p.AllowWorkspaceChanges
}

func policyAuthorityCurrent(p domain.Policy, t domain.TaskDetails) bool {
	if t.Mandate.AuthorityKind != domain.PolicyAuthority {
		return true
	}
	if t.Mandate.PolicyRevision != p.Revision {
		return false
	}
	if t.WorkspaceWrite {
		return policyWriteAllowed(p, t.Mandate.AssigneeMemberID, t.Mandate.GrantIDs)
	}
	return p.Enabled
}
