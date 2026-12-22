package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func (s *Service) ProviderAccounts(ctx context.Context) ([]domain.ProviderAccountStatus, error) {
	assignments := make(map[domain.ID][]domain.AccountAssignment)
	accounts, err := view(ctx, s, func(r domain.Reader) ([]domain.ProviderAccount, error) {
		accounts, err := r.ProviderAccounts()
		if err != nil || len(accounts) == 0 {
			return accounts, err
		}
		refs, err := r.AccountAssignments()
		for _, ref := range refs {
			assignments[ref.AccountID] = append(assignments[ref.AccountID], ref)
		}
		return accounts, err
	})
	if err != nil {
		return nil, err
	}
	result := make([]domain.ProviderAccountStatus, 0, len(accounts))
	for _, a := range accounts {
		status := s.accountStatus(ctx, a)
		status.Assignments = assignments[a.ID]
		result = append(result, status)
	}
	return result, nil
}

func privateAccountDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0
}

func (s *Service) createAccountHome(id domain.ID) error {
	root, err := os.OpenRoot(s.cfg.DataDir)
	if err != nil {
		return domain.Unavailable
	}
	defer root.Close()
	if err := root.Mkdir("accounts", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return domain.Unavailable
	}
	home := domain.AccountHome(s.cfg.DataDir, id)
	if !privateAccountDir(filepath.Dir(home)) || root.Mkdir(filepath.Join("accounts", string(id)), 0700) != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "无法创建私有账号目录，请检查工作区数据目录和访问权限"}
	}
	return nil
}

type accountAuthChecker interface {
	AccountAuthPresent(context.Context, string, string) bool
}

func (s *Service) registeredSpec(id string) domain.DriverSpec {
	if catalog, ok := s.provider.(domain.DriverCatalog); ok {
		if spec, found := catalog.Spec(id); found {
			return spec
		}
	}
	return domain.DriverSpec{}
}

func (s *Service) accountSpec(id string) *domain.AccountSpec {
	spec := s.registeredSpec(id)
	if !spec.Capabilities.Accounts {
		return nil
	}
	return spec.AccountSpec
}

func (s *Service) accountStatus(ctx context.Context, a domain.ProviderAccount) domain.ProviderAccountStatus {
	status := domain.ProviderAccountStatus{ProviderAccount: a}
	spec := s.accountSpec(a.ProviderID)
	home := domain.AccountHome(s.cfg.DataDir, a.ID)
	if spec == nil || home == "" || strings.IndexFunc(home, unicode.IsControl) >= 0 || !privateAccountDir(filepath.Dir(home)) || !privateAccountDir(home) {
		return status
	}
	status.LoginCommand = `(cd '` + strings.ReplaceAll(home, "'", `'\''`) + `' && env -i PATH="$PATH" TERM="$TERM" HOME="$PWD" ` + spec.LoginCommandTemplate + ")"
	if probe, ok := s.provider.(accountAuthChecker); ok {
		status.AuthPresent = probe.AccountAuthPresent(ctx, a.ProviderID, home)
	}
	return status
}

func accountPeers(tx domain.Transaction, a domain.ProviderAccount) ([]domain.ProviderAccount, error) {
	accounts, err := tx.ProviderAccounts()
	if err != nil {
		return nil, err
	}
	peers := accounts[:0]
	for _, other := range accounts {
		if other.ProviderID == a.ProviderID && other.ID != a.ID {
			peers = append(peers, other)
		}
	}
	return peers, nil
}

func saveProviderAccount(tx domain.Transaction, events *[]domain.Event, a domain.ProviderAccount, peers []domain.ProviderAccount) error {
	if a.Label == "" || utf8.RuneCountInString(a.Label) > 64 || strings.IndexFunc(a.Label, unicode.IsControl) >= 0 {
		return domain.Problem{Code: domain.Invalid, Message: "请填写 1 至 64 个字符的账号名称"}
	}
	if a.Paused && a.Default {
		return domain.Problem{Code: domain.Invalid, Message: "请先恢复使用此账号，再设为默认账号"}
	}
	if a.Priority < 1 || a.Priority > len(peers)+1 {
		return domain.Invalid
	}
	for _, other := range peers {
		if strings.EqualFold(a.Label, other.Label) {
			return domain.Problem{Code: domain.Conflict, Message: "此服务商已有同名账号，请换一个名称"}
		}
	}
	if err := orderAccounts(tx, peers, a.Priority, a.Default); err != nil {
		return err
	}
	emit(events, domain.EventProvider, domain.Scope{}, domain.ID(a.ProviderID))
	return tx.SaveProviderAccount(a)
}

func orderAccounts(tx domain.Transaction, peers []domain.ProviderAccount, position int, replaceDefault bool) error {
	for i, other := range peers {
		priority := i + 1
		if position > 0 && priority >= position {
			priority++
		}
		if other.Priority != priority || replaceDefault && other.Default {
			other.Priority = priority
			if replaceDefault {
				other.Default = false
			}
			other.Revision++
			if err := tx.SaveProviderAccount(other); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) CreateProviderAccount(ctx context.Context, in domain.ProviderAccountInput, m domain.Mutation) (domain.ProviderAccountStatus, error) {
	account, err := mutate(ctx, s, "create_provider_account", domain.LocalUser, domain.ID(in.ProviderID), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProviderAccount, error) {
		if s.accountSpec(in.ProviderID) == nil {
			return domain.ProviderAccount{}, domain.Invalid
		}
		a := domain.ProviderAccount{ID: newID(), ProviderID: in.ProviderID, Label: strings.TrimSpace(in.Label), Revision: 1, AuthRevision: 1}
		peers, err := accountPeers(tx, a)
		if err != nil {
			return a, err
		}
		a.Priority = len(peers) + 1
		if err := saveProviderAccount(tx, events, a, peers); err != nil {
			return a, err
		}
		return a, s.createAccountHome(a.ID)
	})
	if err != nil {
		return domain.ProviderAccountStatus{}, err
	}
	return s.accountStatus(ctx, account), nil
}

func (s *Service) currentProviderAccount(tx domain.Transaction, id domain.ID, revision int64) (domain.ProviderAccount, error) {
	a, err := tx.ProviderAccount(id)
	if err == nil && s.accountSpec(a.ProviderID) == nil {
		return domain.ProviderAccount{}, domain.Problem{Code: domain.PreconditionFailed, Message: "服务商当前不支持账号管理，已保存的账号仅供查看"}
	}
	if err == nil && a.Revision != revision {
		return domain.ProviderAccount{}, domain.Problem{Code: domain.PreconditionFailed, Message: "账号设置有更新，请刷新后重试"}
	}
	return a, err
}

func (s *Service) UpdateProviderAccount(ctx context.Context, id domain.ID, in domain.ProviderAccountUpdate, m domain.Mutation) (domain.ProviderAccountStatus, error) {
	var authenticated bool
	if in.Default != nil && *in.Default {
		a, err := view(ctx, s, func(r domain.Reader) (domain.ProviderAccount, error) { return r.ProviderAccount(id) })
		authenticated = err == nil && a.Revision == in.Revision && s.accountStatus(ctx, a).AuthPresent
	}
	account, err := mutate(ctx, s, "update_provider_account", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProviderAccount, error) {
		a, err := s.currentProviderAccount(tx, id, in.Revision)
		if err != nil {
			return a, err
		}
		if in.Label == nil && in.Priority == nil && in.Paused == nil && in.Default == nil && !in.Reauth {
			return a, domain.Invalid
		}
		if in.Label != nil {
			a.Label = strings.TrimSpace(*in.Label)
		}
		if in.Priority != nil {
			a.Priority = *in.Priority
		}
		if in.Paused != nil {
			a.Paused = *in.Paused
			if a.Paused {
				a.Default = false
			}
		}
		if in.Default != nil {
			a.Default = *in.Default
			if a.Default && !a.Paused && !authenticated {
				return a, domain.Problem{Code: domain.PreconditionFailed, Message: "请先登录并检查账号凭据，再设为默认账号"}
			}
		}
		if in.Reauth {
			a.AuthRevision++
		}
		a.Revision++
		peers, err := accountPeers(tx, a)
		if err != nil {
			return a, err
		}
		return a, saveProviderAccount(tx, events, a, peers)
	})
	if err != nil {
		return domain.ProviderAccountStatus{}, err
	}
	return s.accountStatus(ctx, account), nil
}

func (s *Service) RemoveProviderAccount(ctx context.Context, id domain.ID, revision int64, m domain.Mutation) (domain.ProviderAccount, error) {
	return mutate(ctx, s, "remove_provider_account", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProviderAccount, error) {
		a, err := s.currentProviderAccount(tx, id, revision)
		if err != nil {
			return a, err
		}
		peers, err := accountPeers(tx, a)
		if err != nil {
			return a, err
		}
		refs, err := tx.AccountAssignments()
		if err != nil {
			return a, err
		}
		for _, ref := range refs {
			if ref.Fixed && ref.AccountID == id {
				return a, domain.Problem{Code: domain.Conflict, Message: "请先切换固定使用此账号的成员和模板"}
			}
		}
		if err := orderAccounts(tx, peers, 0, false); err != nil {
			return a, err
		}
		emit(events, domain.EventProvider, domain.Scope{}, domain.ID(a.ProviderID))
		return a, tx.DeleteProviderAccount(id)
	})
}
