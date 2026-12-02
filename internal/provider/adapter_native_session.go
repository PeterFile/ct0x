package provider

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Native profile versions are distinct from the registry transport protocol.
const (
	CodexNativeSessionAdapterVersion  = codexSessionAdapter
	CodexNativeSessionProtocolVersion = codexSessionProtocol
	PiNativeSessionAdapterVersion     = piSessionAdapter
	PiNativeSessionProtocolVersion    = piSessionProtocol
)

// PiNativeTextSessionProfileSupported checks declared Pi metadata only, not
// account readiness, authority, or eligibility of any historical reference.
func PiNativeTextSessionProfileSupported(selected Provider, model, thinking string) bool {
	return selected.Name == Pi && nativeTextSessionProviderSupported(selected) &&
		utf8.ValidString(model) && len(model) <= 256 && piSessionModel.MatchString(model) && validPiThinking(thinking)
}

// CodexNativeTextSessionProfileSupported checks declared metadata only, not
// installation, account readiness, authority, or eligibility of a reference.
func CodexNativeTextSessionProfileSupported(selected Provider, model, thinking string) bool {
	return selected.Name == Codex && nativeTextSessionProviderSupported(selected) &&
		utf8.ValidString(model) && codexAppServerIdentity(model) && thinking == ""
}

func nativeTextSessionProviderSupported(selected Provider) bool {
	return utf8.ValidString(selected.Path) && strings.TrimSpace(selected.Path) == selected.Path && nativeSessionPath(selected.Path) &&
		(selected.Name == Pi && SupportsPiVersion(selected.Version) || selected.Name == Codex && SupportsCodexVersion(selected.Version))
}

// NativeMemberToolConfig carries issuance facts across the trusted builder only.
// It is not a run profile, receipt or model argument. A zero value samples capabilities only.
type NativeMemberToolConfig struct {
	Path   string            `json:"-"`
	SHA256 [sha256.Size]byte `json:"-"`
}

// NewPiNativeSessionMemberToolAdapter is experimental and opt-in. It supports
// text tool profiles only, with exact model and explicit thinking.
func NewPiNativeSessionMemberToolAdapter(extensionPath string, config NativeMemberToolConfig, toolNames []string, options PiSessionOptions) Adapter {
	options.Resume, options.Binding = cloneNativeSessionReference(options.Resume), bytes.Clone(options.Binding)
	if options.ExpectedSendMessageQuote != nil {
		quote := *options.ExpectedSendMessageQuote
		options.ExpectedSendMessageQuote = &quote
	}
	return nativeSessionMemberToolAdapter{
		memberToolAdapter: NewPiMemberToolAdapter(extensionPath, config.Path, toolNames).(memberToolAdapter),
		configSHA256:      config.SHA256,
		pi:                &options,
	}
}

// NewCodexAppServerNativeSessionMemberToolAdapter constructs the explicit
// native text path. Capability sampling does not validate a claim or a reference.
// Execution requires the current issued config digest and, on resume, a qualified
// reference supplied by the caller. This does not register or enable the path.
func NewCodexAppServerNativeSessionMemberToolAdapter(config NativeMemberToolConfig, toolNames []string, options CodexAppServerSessionOptions) Adapter {
	return nativeSessionMemberToolAdapter{
		memberToolAdapter: NewCodexAppServerMemberToolAdapter(config.Path, toolNames).(memberToolAdapter),
		configSHA256:      config.SHA256,
		codex:             &CodexAppServerSessionOptions{Resume: cloneNativeSessionReference(options.Resume), Binding: bytes.Clone(options.Binding)},
	}
}

type nativeSessionMemberToolAdapter struct {
	memberToolAdapter
	configSHA256 [sha256.Size]byte
	pi           *PiSessionOptions
	codex        *CodexAppServerSessionOptions
}

func (a nativeSessionMemberToolAdapter) Capabilities(selected Provider) (AdapterCapabilities, error) {
	if !nativeTextSessionProviderSupported(selected) {
		return AdapterCapabilities{}, errExecutorConfiguration
	}
	caps, err := a.memberToolAdapter.Capabilities(selected)
	if err != nil {
		return AdapterCapabilities{}, err
	}
	caps.NativeResume = SupportSupported
	return caps, nil
}

func (a nativeSessionMemberToolAdapter) NewExecutor(selected Provider, timeout time.Duration) (Executor, error) {
	if timeout < 0 {
		return nil, errExecutorConfiguration
	}
	if _, err := a.Capabilities(selected); err != nil {
		return nil, err
	}
	if a.configSHA256 == ([sha256.Size]byte{}) {
		return nil, errPiMemberToolConfiguration
	}
	if a.pi != nil {
		path := filepath.Clean(a.configPath)
		config, err := readMemberToolConfig(path)
		if err != nil || config.digest != a.configSHA256 {
			return nil, errPiMemberToolConfiguration
		}
		native, err := NewPiSessionExecutor(selected, filepath.Clean(a.extensionPath), path, a.toolNames, *a.pi, timeout)
		if err != nil {
			return nil, err
		}
		pi := native.(piExecutor)
		pi.memberTools.configSHA256 = a.configSHA256
		return pi, nil
	}
	native, err := NewCodexAppServerSessionExecutor(selected, a.configPath, a.toolNames, *a.codex, timeout)
	if err != nil {
		return nil, err
	}
	// Codex already verifies this constructor snapshot again in Execute and
	// uses its validated bytes to form the child transport, without a reopen.
	if native.(codexAppServerMemberToolExecutor).digest != a.configSHA256 {
		return nil, errPiMemberToolConfiguration
	}
	return native, nil
}
