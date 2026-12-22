package provider

import (
	"context"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

type DriverSpec = domain.DriverSpec

type AgentDriver interface {
	Spec() DriverSpec
	Probe(context.Context) (domain.ProviderStatus, error)
	Run(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)
	Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error)
	Cancel(context.Context, domain.ProcessIdentity, string) error
	Close() error
}

type SessionCompactor interface {
	Compact(context.Context, domain.RunRequest) (domain.CompactionReceipt, error)
}

type TurnSteerer interface {
	domain.SteerProvider
	domain.SteerReconciler
}

type AccountAuthChecker interface {
	AccountAuthPresent(context.Context, string) bool
}

type QuotaReader interface {
	ReadQuota(context.Context, string) (domain.AccountQuota, error)
}

type BinarySelector interface {
	Installations(context.Context) (domain.ProviderInstallations, error)
	BindBinary(context.Context, domain.ProviderBinary) (domain.ProviderChoice, error)
	UseBinary(domain.ProviderChoice)
}

type ConnectionConfigurer interface {
	ConfigureConnection(domain.ConnectionModel)
	ConnectionObservation(domain.ProviderStatus) *domain.RouteObservation
}

type TerminalHost interface {
	OpenTerminal(context.Context, domain.TerminalStart, domain.TerminalCallbacks) (domain.TerminalProcess, error)
	InspectTerminal(context.Context, domain.TerminalLease) (domain.ProcessState, error)
}

type registeredDriver struct {
	spec       DriverSpec
	driver     AgentDriver
	compactor  SessionCompactor
	steerer    TurnSteerer
	auth       AccountAuthChecker
	quota      QuotaReader
	selector   BinarySelector
	connection ConnectionConfigurer
	machine    MachineModelRunner
	terminal   TerminalHost
}

var homeEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

func validDriverText(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func localDriverPath(path string) bool {
	return validDriverText(path) && filepath.IsLocal(path) && path != "." && filepath.Clean(path) == path
}

func validateDriverSpec(s DriverSpec) error {
	invalid := func(field string) error {
		return domain.Problem{Code: domain.Invalid, Message: "服务商登记信息无效，请检查" + field}
	}
	if !ValidID(s.ID) || !validDriverText(s.DisplayName) || !validDriverText(s.Transport) {
		return invalid("标识、名称和传输协议")
	}
	if s.Transport == domain.TerminalTransport && !s.Capabilities.Terminal {
		return invalid("终端协议与终端能力")
	}
	if (s.AccountSpec != nil) != s.Capabilities.Accounts {
		return invalid("账号能力与账号配置")
	}
	if a := s.AccountSpec; a != nil {
		if !homeEnvName.MatchString(a.HomeEnvVar) || !localDriverPath(a.CredentialFile) || filepath.Base(a.CredentialFile) != a.CredentialFile || !validDriverText(a.LoginCommandTemplate) {
			return invalid("账号环境变量、凭据文件和登录命令")
		}
	}
	if s.NativeSkillDir != "" && !localDriverPath(s.NativeSkillDir) {
		return invalid("技能目录")
	}
	for _, env := range s.ProtectedHomeEnvVars {
		if !homeEnvName.MatchString(env) {
			return invalid("受保护目录的环境变量")
		}
	}
	if s.Capabilities.SubscriptionModels && !s.Capabilities.Quota {
		return invalid("订阅模型所需的配额查询能力")
	}
	if s.Capabilities.OrdinaryKernel && (!s.Capabilities.GatedLaunch || s.Capabilities.Direct) {
		return invalid("内核隔离与启动方式")
	}
	return nil
}

func missingDriver(v any) bool {
	if v == nil {
		return true
	}
	x := reflect.ValueOf(v)
	switch x.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Func, reflect.Slice, reflect.Chan, reflect.Interface:
		return x.IsNil()
	}
	return false
}

func bindDriver(d AgentDriver) (*registeredDriver, error) {
	if missingDriver(d) {
		return nil, domain.Invalid
	}
	spec := d.Spec().Clone()
	if err := validateDriverSpec(spec); err != nil {
		return nil, err
	}
	entry := &registeredDriver{spec: spec, driver: d}
	entry.compactor, _ = d.(SessionCompactor)
	entry.steerer, _ = d.(TurnSteerer)
	entry.auth, _ = d.(AccountAuthChecker)
	entry.quota, _ = d.(QuotaReader)
	entry.selector, _ = d.(BinarySelector)
	entry.connection, _ = d.(ConnectionConfigurer)
	entry.machine, _ = d.(MachineModelRunner)
	entry.terminal, _ = d.(TerminalHost)
	c := spec.Capabilities
	for _, feature := range []struct {
		name           string
		enabled        bool
		implementation any
	}{
		{"会话压缩", c.Compact, entry.compactor},
		{"执行中补充输入", c.Steer, entry.steerer},
		{"账号", c.Accounts, entry.auth},
		{"配额", c.Quota, entry.quota},
		{"程序选择", c.BinarySelection, entry.selector},
		{"连接配置", c.ConnectionConfig, entry.connection},
		{"机器模型", c.MachineModel, entry.machine},
		{"终端", c.Terminal, entry.terminal},
	} {
		if feature.enabled == missingDriver(feature.implementation) {
			return nil, domain.Problem{Code: domain.Invalid, Message: "服务商 " + spec.ID + " 的" + feature.name + "能力与驱动实现不一致"}
		}
	}
	return entry, nil
}
