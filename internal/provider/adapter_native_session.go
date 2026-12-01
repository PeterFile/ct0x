package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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

// Preserve older exact pairs for their existing profiles. Each release pins
// both the entry and the parser; only the E3 pair supports the new profile.
const (
	piDigestBridgeEntrySHA        = "321fd2bc30c71322a140f5e022d96b2c005e90c0b5b4468697b59978decc8356"
	piDigestBridgeImplSHA         = "f983651f525fb411d9e8f50843b15447558f6d6b1f9f1a13563d96f3528a3061"
	piInvestigationBridgeEntrySHA = "84cca2d9f0ac4125a917841df4b15e62768269218a6d0e5f968e93c7bc6b71d2"
	piInvestigationBridgeImplSHA  = "c6e571fbeed7b6f78ea1a8b7b044babca691923297d1803a3aaaeb5b6c6eeb2b"
	// #200 used the same parser and tool contracts, with older descriptions.
	piInvestigationBridgeEntry200SHA = "39d5528abee0b6b39d0088d265dbe4d51c9c00eb9f43fe1d4d6be9d2383a7a82"
	// The earlier explanation pair remains eligible only for legacy profiles.
	// It cannot accept a fresh explanation grant without pre-send evidence.
	piPreJournalBridgeEntrySHA        = "dc5c17fe9f5d783d1be2becb1c47e38b01443d2f85e23e8243ddb3100853902b"
	piPreJournalBridgeImplSHA         = "85bfc85b5ebda50b7bcddb64966f1f730838c5437c4e2d9caef4251f0fe274d5"
	piDiscussionRelayBridgeEntrySHA   = "a9178ae8ad54ea8ce834c9594dbbf407222be70f60ccb35d45506cb7f9855737"
	piDiscussionRelayBridgeImplSHA    = "17c987936c185fd11ea8c5c26855aa15c9707d393fac1152c1bbb2d1eaa035d4"
	piOrdinaryQuoteBridgeEntrySHA     = "1a7c9c01d71c3d010c06586a6946b4c64f11e617a8f8a58722e408fd70bd9c0f"
	piIntegratedBridgeEntrySHA        = "35e10bcfef2635f1732747de667308ca6c79b449b73876667d819f4e501ababa"
	piIntegratedQuoteBridgeEntrySHA   = "326fb8c0fef8eb75deba1348231a345f99636728e058a24fe3c620ce2c1686ce"
	piIntegratedBridgeImplSHA         = "f138eb8b5203ab2a65c71c41f0cb7e4e8eaad0a0f509f029df5ed8a804d96cde"
	piProjectExperienceBridgeEntrySHA = "79ca668cfc6e1fd17422f87451ac1bee287262839dd7647870cfee8e577fab06"
	piProjectExperienceBridgeImplSHA  = "86dd5107ed03708bea1927bac5135695ed71888da0b6e4f8cb524c3b536c8b9a"
)

// PiNativeSessionBridgeSupported qualifies only the actual trusted native release
// pair. It never reads declarations from the extension, or probes the CLI.
func PiNativeSessionBridgeSupported(extensionPath string) bool {
	return qualifyPiNativeBridge(extensionPath).path != ""
}

// PiNativeSessionBridgeQuoteSupport reports the ordinary send_message schema of
// a qualified pair, not whether this turn has been granted send_message.
func PiNativeSessionBridgeQuoteSupport(extensionPath string) (quote, qualified bool) {
	bridge := qualifyPiNativeBridge(extensionPath)
	return bridge.sendMessageQuote, bridge.path != ""
}

type qualifiedPiBridge struct {
	path             string
	sendMessageQuote bool
}

func (b qualifiedPiBridge) quoteFor(names []string) bool {
	return b.sendMessageQuote && slices.Contains(names, "send_message")
}

func qualifyPiNativeBridge(extensionPath string) qualifiedPiBridge {
	if bridge := qualifyPiInvestigationBridge(extensionPath); bridge.path != "" {
		return bridge
	}
	return qualifyPiBridgePair(extensionPath, piDigestBridgeImplSHA, piDigestBridgeEntrySHA)
}

func PiInvestigationBridgeSupported(extensionPath string) bool {
	return qualifyPiInvestigationBridge(extensionPath).path != ""
}

// PiCombinedIntakeBridgeSupported requires the pair whose tool descriptions
// distinguish investigation from fresh Task Work continuation.
func PiCombinedIntakeBridgeSupported(extensionPath string) bool {
	return PiDiscussionRelayBridgeSupported(extensionPath) || PiRunExplanationBridgeSupported(extensionPath) ||
		qualifyPiBridgePair(extensionPath, piPreJournalBridgeImplSHA, piPreJournalBridgeEntrySHA).path != "" ||
		qualifyPiBridgePair(extensionPath, piInvestigationBridgeImplSHA, piInvestigationBridgeEntrySHA).path != ""
}

// PiDiscussionRelayBridgeSupported qualifies the installed relay-aware pair,
// not the per-turn permission to use it.
func PiDiscussionRelayBridgeSupported(extensionPath string) bool {
	return qualifyPiDiscussionRelayBridge(extensionPath).path != ""
}

func qualifyPiDiscussionRelayBridge(extensionPath string) qualifiedPiBridge {
	return qualifyPiBridgePair(extensionPath, piDiscussionRelayBridgeImplSHA, piDiscussionRelayBridgeEntrySHA, piOrdinaryQuoteBridgeEntrySHA)
}

func qualifyPiInvestigationBridge(extensionPath string) qualifiedPiBridge {
	if bridge := qualifyPiRunExplanationBridge(extensionPath); bridge.path != "" {
		return bridge
	}
	if bridge := qualifyPiDiscussionRelayBridge(extensionPath); bridge.path != "" {
		return bridge
	}
	if bridge := qualifyPiBridgePair(extensionPath, piPreJournalBridgeImplSHA, piPreJournalBridgeEntrySHA); bridge.path != "" {
		return bridge
	}
	return qualifyPiBridgePair(extensionPath, piInvestigationBridgeImplSHA, piInvestigationBridgeEntrySHA, piInvestigationBridgeEntry200SHA)
}

// PiProjectExperienceBridgeSupported qualifies the exact fresh history parser and entry.
func PiProjectExperienceBridgeSupported(extensionPath string) bool {
	return qualifyPiProjectExperienceBridge(extensionPath).path != ""
}

func qualifyPiProjectExperienceBridge(extensionPath string) qualifiedPiBridge {
	return qualifyPiBridgePair(extensionPath, piProjectExperienceBridgeImplSHA, piProjectExperienceBridgeEntrySHA)
}

func qualifyPiBridgePair(extensionPath, implSHA string, entrySHAs ...string) qualifiedPiBridge {
	if !filepath.IsAbs(extensionPath) {
		return qualifiedPiBridge{}
	}
	// Pass the physical entry to Pi so the loader and this check agree on the
	// base of the relative import, even with a configured symlink alias.
	entry, err := filepath.EvalSymlinks(extensionPath)
	if err != nil || filepath.Base(entry) != "index.ts" {
		return qualifiedPiBridge{}
	}
	impl := filepath.Join(filepath.Dir(entry), "bridge.mjs")
	// Classify the schema from the same entry bytes used for qualification.
	if entrySHA := piBridgeMatchingSHA(entry, entrySHAs...); entrySHA != "" && piBridgeBytesMatch(impl, implSHA) {
		return qualifiedPiBridge{path: entry, sendMessageQuote: entrySHA == piOrdinaryQuoteBridgeEntrySHA && implSHA == piDiscussionRelayBridgeImplSHA ||
			entrySHA == piProjectExperienceBridgeEntrySHA && implSHA == piProjectExperienceBridgeImplSHA}
	}
	// The integrated releases are exact alternatives to either optional
	// profile's original pair. Never accept a mix of entry and parser releases.
	integratedOK := implSHA == piRunExplanationImplSHA && slices.Contains(entrySHAs, piRunExplanationEntrySHA) ||
		implSHA == piDiscussionRelayBridgeImplSHA && slices.Contains(entrySHAs, piDiscussionRelayBridgeEntrySHA)
	if integratedOK {
		if piBridgeBytesMatch(entry, piProjectExperienceBridgeEntrySHA) && piBridgeBytesMatch(impl, piProjectExperienceBridgeImplSHA) {
			return qualifiedPiBridge{path: entry, sendMessageQuote: true}
		}
		if entrySHA := piBridgeMatchingSHA(entry, piIntegratedQuoteBridgeEntrySHA, piIntegratedBridgeEntrySHA); entrySHA != "" && piBridgeBytesMatch(impl, piIntegratedBridgeImplSHA) {
			return qualifiedPiBridge{path: entry, sendMessageQuote: entrySHA == piIntegratedQuoteBridgeEntrySHA}
		}
	}
	return qualifiedPiBridge{}
}

func piBridgeBytesMatch(path string, digests ...string) bool {
	return piBridgeMatchingSHA(path, digests...) != ""
}

func piBridgeMatchingSHA(path string, digests ...string) string {
	const maxSize = 64 << 10
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0444 == 0 || info.Size() > maxSize {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil || len(data) > maxSize {
		return ""
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if !slices.Contains(digests, digest) {
		return ""
	}
	return digest
}

// NewPiNativeSessionMemberToolAdapter is experimental and opt-in. It supports
// text tool profiles only, with exact model, explicit thinking and a qualified
// digest bridge. Legacy member tool execution does not require this bridge pair.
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
	var bridge qualifiedPiBridge
	if a.pi != nil {
		bridge = qualifyPiNativeBridge(a.extensionPath)
	}
	return a.capabilities(selected, bridge)
}

func (a nativeSessionMemberToolAdapter) capabilities(selected Provider, bridge qualifiedPiBridge) (AdapterCapabilities, error) {
	if !nativeTextSessionProviderSupported(selected) {
		return AdapterCapabilities{}, errExecutorConfiguration
	}
	caps, err := a.memberToolAdapter.Capabilities(selected)
	if err != nil {
		return AdapterCapabilities{}, err
	}
	if a.pi != nil && (bridge.path == "" || a.pi.ExpectedSendMessageQuote != nil && *a.pi.ExpectedSendMessageQuote != bridge.quoteFor(a.toolNames)) {
		return AdapterCapabilities{}, errPiMemberToolConfiguration
	}
	caps.NativeResume = SupportSupported
	return caps, nil
}

func (a nativeSessionMemberToolAdapter) NewExecutor(selected Provider, timeout time.Duration) (Executor, error) {
	if timeout < 0 {
		return nil, errExecutorConfiguration
	}
	var bridge qualifiedPiBridge
	if a.pi != nil {
		bridge = qualifyPiNativeBridge(a.extensionPath)
	}
	if _, err := a.capabilities(selected, bridge); err != nil {
		return nil, err
	}
	if a.configSHA256 == ([sha256.Size]byte{}) {
		return nil, errPiMemberToolConfiguration
	}
	if a.pi != nil {
		path := filepath.Clean(a.configPath)
		config, err := readPiMemberToolConfig(path, false)
		if err != nil || config.digest != a.configSHA256 || config.discussionRelay {
			return nil, errPiMemberToolConfiguration
		}
		native, err := NewPiSessionExecutor(selected, bridge.path, path, a.toolNames, *a.pi, timeout)
		if err != nil {
			return nil, err
		}
		// The bridge reopens the path; it must verify its own bytes before use.
		pi := native.(piExecutor)
		pi.memberTools.configSHA256 = a.configSHA256
		return piDigestBoundExecutor{piExecutor: pi, configuredBridge: a.extensionPath, sendMessageQuote: bridge.quoteFor(pi.memberTools.toolNames)}, nil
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

type piDigestBoundExecutor struct {
	piExecutor
	configuredBridge    string
	sendMessageQuote    bool // Effective native schema at construction, only for issued send_message.
	investigationBridge bool
	discussionRelay     bool
}

func (e piDigestBoundExecutor) Execute(ctx context.Context, request ExecuteRequest, onEvent func(Event) error) ExecutionReceipt {
	// Reconfirm both bytes and the exact import location at invocation. The
	// selected CLI/loader, its environment and the trusted extension ancestry
	// must still be stable through load; this is not a same-UID code sandbox.
	qualify := qualifyPiNativeBridge
	switch {
	case e.memberTools.runExplanation != "":
		if request.RunID != e.memberTools.runExplanation {
			return ExecutionReceipt{Outcome: OutcomeNotStarted, ExitCode: -1, Reason: "公开运行说明的运行绑定不匹配，执行未启动"}
		}
		qualify = qualifyPiRunExplanationBridge
	case e.memberTools.projectExperience:
		qualify = qualifyPiProjectExperienceBridge
	case e.discussionRelay:
		qualify = qualifyPiDiscussionRelayBridge
	case e.investigationBridge:
		qualify = qualifyPiInvestigationBridge
	}
	bridge := qualify(e.configuredBridge)
	if bridge.path != e.memberTools.extensionPath || e.piSession != nil && bridge.quoteFor(e.memberTools.toolNames) != e.sendMessageQuote {
		return ExecutionReceipt{Outcome: OutcomeUnknown, ExitCode: -1, Reason: "成员工具扩展无法确认，未调用进程，需对账"}
	}
	return e.piExecutor.Execute(ctx, request, onEvent)
}

func piMemberToolConfigMatches(path string, digest [sha256.Size]byte, investigation bool) bool {
	config, err := readPiMemberToolConfig(path, investigation)
	return err == nil && config.digest == digest
}
