package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
	"agentworkspace/internal/usage"
)

//go:embed pi_thin_mcp.mjs
var piExtension []byte

const piQuestionGuide = `Use aw_ask_user only when you need the user's decision on one question.
Send a JSON object with a nonempty "question" string and one "method".
- "select" asks for one choice. Include "options", an array of 2 to 20 objects. Each needs a "label" and may include "impact" and "recommended_reason". All three fields are strings.
- "confirm" asks a yes-or-no question.
- "input" asks for a short text reply.
- "editor" asks for a multiline reply.
Omit "options" unless the method is "select". Do not add other fields.
For multiple selections or questions, use propose_task_decision if available.
Never ask for secrets, credentials, permissions, or approvals. Do not send notifications.`

var piRejected = errors.New("Pi 已拒绝执行请求")

var piAccountUnavailable = domain.Problem{Code: domain.Unavailable, Message: "所选提供方的账户尚未就绪，请重新检测"}
var piModelMismatch = domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 实际使用的厂商或模型与所选模型不一致，请核对模型 ID"}

type piAccountBinding struct {
	named               bool
	model, defaultModel domain.ConnectionModel
	source              string
	profile             piProfile
	api, baseURL        string
	config              executableFile
}

func (p *piBinding) qualifiedModel(ref string) domain.ConnectionModel {
	for _, candidate := range p.models {
		if ref == candidate.Provider+"/"+candidate.Model {
			return candidate.ConnectionModel
		}
	}
	return domain.ConnectionModel{}
}

func (p *piBinding) alternateModel(ref string) domain.ConnectionModel {
	vendor, model, qualified := strings.Cut(ref, "/")
	alternate := domain.ConnectionModel{Provider: vendor, Model: model}
	if !qualified || !alternate.Valid() || p.account.defaultModel.MatchesReference(ref, p.models) {
		return domain.ConnectionModel{}
	}
	return alternate
}

func (p *piDriver) AlternateModelCandidate(selection domain.ProviderSelection) func(string) bool {
	if selection.ID != p.spec.ID || !selection.Bound() {
		return nil
	}
	binding, _ := p.observedExecutable()
	if binding == nil || binding.selection != selection || binding.pi().account.source == "" {
		return nil
	}
	pi := binding.pi()
	return func(ref string) bool { return pi.alternateModel(ref).Valid() }
}

func (b *executableBinding) piAccountModel(ctx context.Context, ref string) (domain.ConnectionModel, error) {
	pi := b.pi()
	account := pi.account
	if b.accountReady && (ref == "" || account.model.MatchesReference(ref, pi.models)) {
		return account.model, nil
	}
	model := pi.alternateModel(ref)
	if b.accountReady && !strings.Contains(ref, "/") {
		model = domain.ConnectionModel{Provider: account.model.Provider, Model: ref}
	}
	if account.source == "" || !model.Valid() {
		return domain.ConnectionModel{}, piAccountUnavailable
	}
	if !b.accountReady {
		return model, nil
	}
	model, err := b.resolvePiModelReference(ctx, ref)
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	if !model.Valid() || !model.MatchesReference(ref, pi.models) {
		return domain.ConnectionModel{}, piModelMismatch
	}
	return model, nil
}

func (p *piDriver) ConfigureConnection(model domain.ConnectionModel) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.piModel == model {
		return
	}
	p.piModel = model
	p.probed = true
	p.observed = nil
	p.piRouteBinding, p.piRoute = nil, nil
}

func (p *piDriver) piModelChoice() domain.ConnectionModel {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	return p.piModel
}

func hostDir(env string, parts ...string) string {
	if dir := os.Getenv(env); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(append([]string{home}, parts...)...)
}

func linkProfileFiles(source, dir string, names ...string) error {
	if source == "" {
		return nil
	}
	for _, name := range names {
		target, err := filepath.EvalSymlinks(filepath.Join(source, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func snapshotProfile(source, dir, settings string, names ...string) error {
	if source == "" {
		return nil
	}
	if err := linkProfileFiles(source, dir, names...); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(source, settings))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, settings), data, 0600)
}

func isConflictingPiOrchestrationName(name string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	switch ext := filepath.Ext(base); ext {
	case ".ts", ".js", ".mjs", ".cjs":
		base = strings.TrimSuffix(base, ext)
	}
	switch base {
	case "pi-subagents", "pi-intercom", "intercom", "subagent", "contact_supervisor":
		return true
	}
	return false
}

var piOrchestrationRegistration = regexp.MustCompile(`(?i)\bregisterTool\s*\(\s*\{[^{};]{0,512}\b["']?name["']?\s*:\s*["'](?:intercom|subagent|contact_supervisor)["']`)

func piFileDeclaresConflictingOrchestration(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 256<<10))
	return err == nil && piOrchestrationRegistration.Match(raw)
}

func isConflictingPiPackageDir(pkgName, pkgDir string) bool {
	if isConflictingPiOrchestrationName(pkgName) {
		return true
	}
	raw, ok := readSmallRegularFile(filepath.Join(pkgDir, "package.json"), 256<<10)
	if !ok {
		return false
	}
	var pkg struct {
		Name string
		Pi   struct {
			Extensions []string
		}
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return false
	}
	if isConflictingPiOrchestrationName(pkg.Name) {
		return true
	}
	for _, entry := range pkg.Pi.Extensions {
		if filepath.IsLocal(entry) && piFileDeclaresConflictingOrchestration(filepath.Join(pkgDir, entry)) {
			return true
		}
	}
	return false
}

func isConflictingPiExtensionEntry(name, fullPath string) bool {
	if isConflictingPiOrchestrationName(name) {
		return true
	}
	target, err := filepath.EvalSymlinks(fullPath)
	if err != nil {
		target = fullPath
	}
	info, err := os.Stat(target)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		switch strings.ToLower(filepath.Ext(target)) {
		case ".ts", ".js", ".mjs", ".cjs", ".json":
			return piFileDeclaresConflictingOrchestration(target)
		}
		return false
	}
	if isConflictingPiPackageDir(name, target) {
		return true
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".ts", ".js", ".mjs", ".cjs":
			if piFileDeclaresConflictingOrchestration(filepath.Join(target, entry.Name())) {
				return true
			}
		}
	}
	return false
}

func piNpmPackageName(spec string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(spec), "npm:")
	if !ok || rest == "" {
		return ""
	}
	if strings.HasPrefix(rest, "@") {
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return rest
		}
		if at := strings.IndexByte(rest[slash+1:], '@'); at >= 0 {
			return rest[:slash+1+at]
		}
		return rest
	}
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		return rest[:at]
	}
	return rest
}

func isConflictingPiSettingsSource(src, profileSource string) bool {
	if isConflictingPiOrchestrationName(src) {
		return true
	}
	if pkg := piNpmPackageName(src); pkg != "" {
		return isConflictingPiOrchestrationName(pkg) || profileSource != "" && filepath.IsLocal(pkg) &&
			isConflictingPiPackageDir(pkg, filepath.Join(profileSource, "npm", "node_modules", pkg))
	}
	trimmed := strings.TrimSpace(src)
	if trimmed == "" || strings.Contains(trimmed, ":") {
		return false
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) && profileSource != "" {
		candidate = filepath.Join(profileSource, candidate)
	}
	if _, err := os.Stat(candidate); err == nil {
		return isConflictingPiExtensionEntry(filepath.Base(candidate), candidate)
	}
	return false
}

func stagePiSettings(source, profile string) error {
	if source == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(source, "settings.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return os.WriteFile(filepath.Join(profile, "settings.json"), data, 0600)
	}
	changed := false
	for _, key := range []string{"packages", "extensions"} {
		var entries []json.RawMessage
		if json.Unmarshal(doc[key], &entries) != nil {
			continue
		}
		filtered := entries[:0]
		for _, entry := range entries {
			var item struct {
				Source string
				Name   string
			}
			if json.Unmarshal(entry, &item.Source) != nil {
				_ = json.Unmarshal(entry, &item)
			}
			if !isConflictingPiSettingsSource(item.Source, source) && !isConflictingPiOrchestrationName(item.Name) {
				filtered = append(filtered, entry)
			}
		}
		if len(filtered) != len(entries) {
			doc[key], err = json.Marshal(filtered)
			if err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		data, err = json.Marshal(doc)
		if err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(profile, "settings.json"), data, 0600)
}

func stagePiDirectory(source, profile, subdir string) error {
	if source == "" {
		return nil
	}
	srcPath := filepath.Join(source, subdir)
	target, err := filepath.EvalSymlinks(srcPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.Symlink(target, filepath.Join(profile, subdir))
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	hasConflict := false
	for _, entry := range entries {
		if isConflictingPiExtensionEntry(entry.Name(), filepath.Join(target, entry.Name())) {
			hasConflict = true
			break
		}
	}
	if !hasConflict {
		return os.Symlink(target, filepath.Join(profile, subdir))
	}
	dstDir := filepath.Join(profile, subdir)
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	for _, entry := range entries {
		entryPath := filepath.Join(target, entry.Name())
		if isConflictingPiExtensionEntry(entry.Name(), entryPath) {
			continue
		}
		entryTarget, err := filepath.EvalSymlinks(entryPath)
		if err != nil {
			continue
		}
		if err := os.Symlink(entryTarget, filepath.Join(dstDir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func stagePiPackages(source, profile string) error {
	if source == "" {
		return nil
	}
	modules := filepath.Join(source, "npm", "node_modules")
	npm := filepath.Join(profile, "npm")
	dependencies := make(map[string]string)
	for _, pattern := range []string{"[^.@]*/package.json", "@*/[^.]*/package.json"} {
		manifests, err := fs.Glob(os.DirFS(modules), pattern)
		if err != nil {
			return err
		}
		for _, manifest := range manifests {
			name := filepath.Dir(manifest)
			target := filepath.Join(modules, name)
			if isConflictingPiPackageDir(name, target) {
				continue
			}
			link := filepath.Join(npm, "node_modules", name)
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				return err
			}
			if err := os.Symlink(target, link); err != nil {
				return err
			}
			dependencies[name] = "file:" + target
		}
	}
	if len(dependencies) == 0 {
		return nil
	}
	data, err := json.Marshal(map[string]any{"private": true, "dependencies": dependencies})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(npm, "package.json"), data, 0600)
}

func (r *piRun) stageLoginFile(source, profile string) (string, string, error) {
	if source == "" {
		return "", "", nil
	}
	auth, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if os.IsNotExist(err) {
		return "", "", nil
	}
	unavailable := domain.Problem{Code: domain.Unavailable, Message: "无法为 Pi 创建只读登录文件和临时锁，请检查登录文件与运行目录"}
	if err != nil {
		return "", "", unavailable
	}
	original, err := os.Lstat(auth)
	if err != nil || !original.Mode().IsRegular() {
		return "", "", unavailable
	}
	sourcePath := auth
	if runtime.GOOS == "linux" {
		if r.bindingDir == "" {
			r.bindingDir, err = os.MkdirTemp(filepath.Dir(r.dir), "pi-binding-")
			if err != nil {
				return "", "", unavailable
			}
		}
		view := filepath.Join(r.bindingDir, "auth.json")
		mount, err := os.OpenFile(view, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
		if err != nil {
			return "", "", unavailable
		}
		if err := mount.Close(); err != nil {
			return "", "", unavailable
		}
		auth = view
	}
	if err := os.Symlink(auth, filepath.Join(profile, "auth.json")); err != nil {
		return "", "", unavailable
	}
	return auth, sourcePath, nil
}

var piProfileLinks = []string{"models.json", "mcp.json", "AGENTS.md", "SYSTEM.md", "APPEND_SYSTEM.md", "skills", "prompts", "themes", "node_modules"}

func (p *piDriver) piCommand(run *piRun, req domain.RunRequest, account piAccountBinding, binding string) (*exec.Cmd, error) {
	path, dir := run.scope.binary.Path, run.dir
	profile := filepath.Join(dir, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		return nil, err
	}
	links := piProfileLinks
	var login, loginSource string
	if req.Boundary != nil && !account.named {
		var err error
		login, loginSource, err = run.stageLoginFile(account.source, profile)
		if err != nil {
			return nil, err
		}
	} else {
		links = append(links, "auth.json")
	}
	if err := linkProfileFiles(account.source, profile, links...); err != nil {
		return nil, err
	}
	if err := stagePiSettings(account.source, profile); err != nil {
		return nil, err
	}
	if err := stagePiDirectory(account.source, profile, "extensions"); err != nil {
		return nil, err
	}
	if err := stagePiDirectory(account.source, profile, "packages"); err != nil {
		return nil, err
	}
	if err := stagePiPackages(account.source, profile); err != nil {
		return nil, err
	}
	extension := filepath.Join(dir, "pi_thin_mcp.mjs")
	if err := os.WriteFile(extension, piExtension, 0400); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(extension)
	if err != nil || sha256.Sum256(data) != sha256.Sum256(piExtension) {
		return nil, protocolError
	}
	sessionDir, err := preparePiSessionDir(p.runtimeDir, req.SessionID)
	if err != nil {
		return nil, err
	}
	args, err := appendPiSessionArgs(piRPCArgs(sessionDir, extension, run.questions), sessionDir, req.NativeSessionID)
	if err != nil {
		return nil, err
	}
	prompt := req.SystemPrompt
	if run.questions {
		if err := os.WriteFile(filepath.Join(dir, "aw_ask_user.md"), []byte(piQuestionGuide), 0400); err != nil {
			return nil, err
		}
		if prompt != "" {
			prompt += "\n\n"
		}
		prompt += "For aw_ask_user usage, call it with {} to read its guide."
	}
	if prompt != "" {
		system := filepath.Join(dir, "instructions.md")
		if err := os.WriteFile(system, []byte(prompt), 0400); err != nil {
			return nil, err
		}
		args = append(args, "--append-system-prompt", system)
	}
	if req.Model != "" && !account.model.MatchesReference(req.Model, run.scope.binding.pi().models) {
		args = append(args, "--model", req.Model)
	} else {
		args = append(args, "--provider", account.model.Provider, "--model", account.model.Model)
	}
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = req.CWD
	env := os.Environ()
	if account.named {
		env = namedEnvironment(dir)
	}
	cmd.Env = cleanProcessEnv(append(env, "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+profile,
		"AW_MEMBER_MCP_URL="+req.MCPURL, "AW_MEMBER_MCP_TOKEN=", "AW_MEMBER_MCP_BINDING_FILE="+binding), req.CWD)
	if req.Boundary != nil {
		tmp := filepath.Join(dir, "tmp")
		if err := os.Mkdir(tmp, 0700); err != nil {
			return nil, err
		}
		cmd.Env = setEnvValue(cmd.Env, "TMPDIR", tmp)
		var files []executableFile
		if run.scope.binding != nil {
			files = run.scope.binding.files
		}
		roRoots := profileReadRoots(account.source, append(links, "extensions", "packages", "npm/node_modules")...)
		var lock string
		if login != "" {
			roRoots = append(roRoots, login)
			lock = login + ".lock"
		}
		if run.bindingDir != "" {
			roRoots = append(roRoots, run.bindingDir)
		}
		rwRoots := []string{dir, sessionDir}
		if account.named && account.source != "" {
			rwRoots = append(rwRoots, account.source)
		}
		res, err := wrapBoundaryCommand(cmd, req.Boundary, boundaryLaunch{
			DirectoryLock:   lock,
			LockSource:      loginSource,
			PolicyDir:       dir,
			ExecutableFiles: files,
			ReadOnlyRoots:   roRoots,
			WritableRoots:   rwRoots,
		})
		if err != nil {
			return nil, err
		}
		run.boundary = res
	}
	return cmd, nil
}

func preparePiSessionDir(runtimeDir string, id domain.ID) (string, error) {
	dir := filepath.Join(runtimeDir, "pi-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	return dir, os.MkdirAll(dir, 0700)
}

func piRPCArgs(sessionDir, extension string, questions bool) []string {
	args := []string{"--mode", "rpc", "--session-dir", sessionDir, "-e", "builtin:mcp", "-e", extension}
	if questions {
		args = append(args, "--aw-questions")
	}
	return args
}

func appendPiSessionArgs(args []string, directory, nativeID string) ([]string, error) {
	if nativeID == "" {
		return args, nil
	}
	files, err := filepath.Glob(filepath.Join(directory, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var match string
	for _, file := range files {
		if piSessionFile(file, nativeID) {
			if match != "" {
				return nil, protocolError
			}
			match = file
		}
	}
	if match == "" {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "找不到待续接的 Pi 原生会话"}
	}
	return append(args, "--session", match), nil
}

func piSessionFile(path, id string) bool {
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var header struct{ Type, ID string }
	scan := bufio.NewScanner(file)
	return scan.Scan() && json.Unmarshal(scan.Bytes(), &header) == nil && header.Type == "session" && header.ID == id
}

type piFrame struct {
	Error                 json.RawMessage
	ID, Type, Command     string
	Success, Aborted      *bool
	Data                  json.RawMessage
	Message               json.RawMessage
	AssistantMessageEvent struct{ Type, Delta string }
	ToolCallID, ToolName  string
	Args, Result          json.RawMessage
	IsError               *bool
}

func piResponse(w *wire, command string, params map[string]any) (json.RawMessage, error) {
	return piResponseWithID(w, command, command, params)
}

func piResponseWithID(w *wire, command, id string, params map[string]any) (json.RawMessage, error) {
	params["id"], params["type"] = id, command
	if err := w.send(params); err != nil {
		return nil, err
	}
	for {
		var frame piFrame
		if err := w.read(&frame); err != nil {
			return nil, err
		}
		if frame.Type == "response" && frame.ID == id && frame.Command == command {
			if frame.Success == nil {
				return nil, protocolError
			}
			if !*frame.Success {
				return nil, piRejected
			}
			return frame.Data, nil
		}
	}
}

type piState struct {
	ThinkingLevel, SteeringMode string
	SessionID, SessionFile      string
	IsStreaming, IsCompacting   bool
	Model                       struct {
		piModelInfo
		Provider, ID, API, BaseURL string
		Cost                       usage.Price
	}
}

func (s piState) canSteer() bool {
	return s.SteeringMode == "all" || s.SteeringMode == "one-at-a-time"
}

func (s piState) model() domain.ConnectionModel {
	model := domain.ConnectionModel{Provider: s.Model.Provider, Model: s.Model.ID}
	if s.Model.API == "pi-virtual" || !model.Valid() {
		return domain.ConnectionModel{}
	}
	return model
}

func readPiState(w *wire) (piState, error) {
	return readPiStateWithID(w, "get_state")
}

func readPiStateWithID(w *wire, id string) (state piState, err error) {
	data, err := piResponseWithID(w, "get_state", id, map[string]any{})
	if err != nil {
		return state, err
	}
	if json.Unmarshal(data, &state) != nil || !nativeID.MatchString(state.SessionID) {
		return state, protocolError
	}
	return state, nil
}

func samplePiContextWindow(w *wire, state piState, generation string) (*domain.ContextWindowObservation, error) {
	model := state.model()
	if generation == "" || !model.Valid() {
		return nil, nil
	}
	parent := w.ctx
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	w.ctx = ctx
	defer func() { w.ctx = parent }()

	id := "context-" + rand.Text()
	data, err := piResponseWithID(w, "get_session_stats", id, map[string]any{})
	if err != nil {
		return nil, err
	}
	var stats struct {
		SessionID    string
		ContextUsage *struct {
			Tokens, ContextWindow *int64
		}
	}
	if json.Unmarshal(data, &stats) != nil || stats.SessionID != state.SessionID {
		return nil, nil
	}
	usage := stats.ContextUsage
	if usage == nil || usage.Tokens == nil || *usage.Tokens < 0 || usage.ContextWindow == nil || *usage.ContextWindow <= 0 {
		return nil, nil
	}
	current, err := readPiStateWithID(w, id+"-state")
	if err != nil {
		return nil, err
	}
	if current.IsStreaming || current.IsCompacting || current.SessionID != state.SessionID ||
		current.SessionFile != state.SessionFile || current.model() != model {
		return nil, protocolError
	}
	return &domain.ContextWindowObservation{
		NativeSessionID: state.SessionID, Generation: generation, Model: model.Provider + "/" + model.Model,
		Basis: domain.ContextWindowEstimated, WindowTokens: *usage.ContextWindow, LatestTokens: usage.Tokens, ObservedAt: time.Now().UTC(),
	}, nil
}

func runPi(w *wire, req domain.RunRequest, state piState, r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error, compact bool, steering *piSteering) error {
	model := state.model()
	r.NativeSessionID = state.SessionID
	r.Provider = &domain.ProviderRunEvidence{Connection: domain.ConnectionEvidence{ResolvedModel: model, AccountProvider: model.Provider}, ObservedAt: time.Now().UTC()}
	r.State = domain.RunUnknown
	if compact {
		data, err := piResponse(w, "compact", map[string]any{})
		if errors.Is(err, piRejected) {
			r.State = domain.RunFailed
			r.Reason = "Pi 已拒绝本次会话压缩"
			return err
		}
		var result struct{ FirstKeptEntryID string }
		if err != nil || json.Unmarshal(data, &result) != nil || result.FirstKeptEntryID == "" ||
			!piSessionFile(state.SessionFile, state.SessionID) {
			return protocolError
		}
		r.State = domain.RunSucceeded
		return nil
	}
	promptID := "prompt"
	if steering != nil {
		promptID += "-" + rand.Text()
		defer steering.end()
	}
	w.captureSession()
	if err := w.send(map[string]any{"type": "prompt", "id": promptID, "message": req.Prompt}); err != nil {
		return err
	}
	var lastStop string
	var refused bool
	var settled *bool
	accepted, sawAssistant := false, false
	seen := make(map[piCallKey]bool)
	activity := activitySink{event: event, token: req.MCPToken, cwd: req.CWD}
	questions := piQuestions{session: state.SessionID, open: req.OpenQuestion}
	defer questions.close()
	defer func() {
		if questions.blocked && r.State == domain.RunSucceeded {
			r.State, r.Reason = domain.RunFailed, approvalBlocked
		}
	}()
	var liveStarted, liveAssistant, newText bool
	for !accepted || settled == nil {
		var frame piFrame
		if err := questions.read(w, &frame, steering); err != nil {
			return err
		}
		switch frame.Type {
		case "response":
			if steering != nil && frame.Command == "steer" {
				steering.response(frame)
				continue
			}
			if frame.ID != promptID || frame.Command != "prompt" {
				continue
			}
			if !accepted && frame.Success != nil && !*frame.Success {
				var problem string
				r.Reason = "Pi 拒绝接收本轮输入，执行情况待核对"
				if json.Unmarshal(frame.Error, &problem) == nil && strings.HasPrefix(problem, "Credential store read failed for ") {
					r.Reason = "Pi 无法读取登录凭据，请检查登录状态和文件权限，本轮执行情况待核对"
				}
				return piRejected
			}
			var data struct{ Disposition string }
			if frame.Success == nil || !*frame.Success || json.Unmarshal(frame.Data, &data) != nil || data.Disposition != "started" {
				return protocolError
			}
			accepted = true
			if err := acknowledge(r, event); err != nil {
				return err
			}
		case "agent_start":
			liveStarted = accepted
		case "message_start":
			if !liveStarted {
				continue
			}
			var msg struct{ Role, Provider, Model string }
			liveAssistant = json.Unmarshal(frame.Message, &msg) == nil && msg.Role == "assistant" &&
				msg.Provider == model.Provider && msg.Model == model.Model
			newText = liveAssistant
			if liveAssistant {
				if err := questions.resumed(w.ctx); err != nil {
					return err
				}
			}
		case "message_update":
			if !liveAssistant {
				continue
			}
			update := frame.AssistantMessageEvent
			switch update.Type {
			case "text_delta":
				if update.Delta == "" {
					continue
				}
				if err := activity.emit(domain.ProviderActivity{Text: update.Delta, ReplaceText: newText, Phase: domain.LiveResponding}); err != nil {
					return err
				}
				newText = false
			case "thinking_start", "thinking_delta", "thinking_end":
				phase := domain.LiveThinking
				var summary string
				if update.Type == "thinking_delta" {
					summary = update.Delta
				} else if update.Type == "thinking_end" {
					phase = domain.LiveWorking
				}
				if err := activity.emit(domain.ProviderActivity{Phase: phase, PhaseSummary: summary}); err != nil {
					return err
				}
			}
		case "tool_execution_start", "tool_execution_update", "tool_execution_end":
			if liveStarted {
				if frame.ToolName == piQuestionTool {
					if err := questions.tool(w.ctx, frame); err != nil {
						return err
					}
				}
				if err := publishPiTool(&activity, frame); err != nil {
					return err
				}
			}
		case "message_end":
			liveAssistant = false
			var msg struct {
				Role, StopReason, Provider, Model, ResponseID string
				ErrorMessage                                  json.RawMessage
				Timestamp                                     json.RawMessage
				Content                                       json.RawMessage
				Usage                                         *piCallUsage
			}
			if json.Unmarshal(frame.Message, &msg) != nil {
				return protocolError
			}
			if steering != nil && liveStarted && msg.Role == "user" {
				steering.userMessage(state.SessionID, promptID, msg.Content)
			}
			if msg.Role != "assistant" {
				continue
			}
			if msg.Provider != model.Provider || msg.Model != model.Model {
				r.Provider = nil
				r.Reason = "Pi 的模型回执与本轮核验不一致，需对账"
				return protocolError
			}
			var content []struct{ Type, Text, ID, Name string }
			if json.Unmarshal(msg.Content, &content) != nil {
				return protocolError
			}
			first := !sawAssistant
			sawAssistant = true
			lastStop = msg.StopReason
			refused = false
			if lastStop == "error" {
				var detail string
				if json.Unmarshal(msg.ErrorMessage, &detail) == nil {
					refused = strings.HasPrefix(detail, "Connection error.: ECONNREFUSED:") || strings.HasPrefix(detail, "ECONNREFUSED:")
				}
			}
			var text strings.Builder
			for _, block := range content {
				if liveStarted && msg.StopReason == "toolUse" && block.Type == "toolCall" && block.Name == piQuestionTool {
					questions.offer(block.ID)
				}
				if block.Type == "text" {
					text.WriteString(block.Text)
				}
			}
			r.Text = text.String()
			if lastStop == "error" {
				r.Text = ""
			}
			if liveStarted && r.Text != "" {
				if err := activity.emit(domain.ProviderActivity{Text: r.Text, ReplaceText: true, Phase: domain.LiveResponding}); err != nil {
					return err
				}
			}
			if call, ok := msg.Usage.call(model.Model, state.Model.Cost); ok {
				key := piCallKey{msg.ResponseID, string(msg.Timestamp), call.UsageTokens}
				if key.responseID != "" {
					if seen[key] {
						continue
					}
					seen[key] = true
				}
				r.UsageCalls = append(r.UsageCalls, call)
				count := domain.Usage{InputTokens: call.Input + call.CacheRead + call.CacheWrite, CacheReadTokens: call.CacheRead, OutputTokens: call.Output}
				if r.Usage == nil {
					r.Usage = &domain.Usage{}
				}
				r.Usage.InputTokens += count.InputTokens
				r.Usage.CacheReadTokens += count.CacheReadTokens
				r.Usage.OutputTokens += count.OutputTokens
				if first && lastStop != "error" && lastStop != "aborted" {
					r.FirstCallUsage = &count
				}
			}
		case "agent_end":
			if steering != nil {
				steering.end()
			}
		case "agent_settled":
			settled = frame.Aborted
		}
	}
	if !piSessionFile(state.SessionFile, state.SessionID) {
		return protocolError
	}
	switch {
	case *settled || lastStop == "aborted":
		r.State = domain.RunAborted
	case lastStop == "error":
		r.State = domain.RunFailed
		r.Reason = "Pi 报告模型执行失败"
		if refused {
			r.Reason = "Pi 连接模型服务被拒绝，请检查服务是否已启动及连接地址，恢复后重试。"
			r.Provider.Outcome, r.Provider.ObservedAt = domain.ModelNetworkFailure, time.Now().UTC()
		}
	case lastStop == "stop" && r.Text != "":
		r.State = domain.RunSucceeded
	case lastStop == "length":
		r.State = domain.RunTruncated
	default:
		return protocolError
	}
	if r.State == domain.RunSucceeded || r.State == domain.RunTruncated {
		r.Provider.Outcome, r.Provider.ObservedAt = domain.ModelResponse, time.Now().UTC()
	}
	return nil
}

func publishPiTool(activity *activitySink, frame piFrame) error {
	var kind domain.LiveToolKind
	switch frame.ToolName {
	case "read", "grep", "find", "ls":
		kind = domain.LiveRead
	case "write":
		kind = domain.LiveWrite
	case "edit":
		kind = domain.LiveEdit
	case "bash":
		kind = domain.LiveCommand
	default:
		kind = domain.LiveTool
	}
	state := domain.LiveToolRunning
	if frame.Type == "tool_execution_end" {
		if frame.IsError == nil {
			return nil
		}
		state = domain.LiveToolSucceeded
		if *frame.IsError {
			state = domain.LiveToolFailed
		}
	}
	var errRaw json.RawMessage
	if state == domain.LiveToolFailed {
		errRaw = frame.Result
	}
	if name, ok := strings.CutPrefix(frame.ToolName, "mcp__"); ok {
		server, tool, _ := strings.Cut(name, "__")
		return activity.connectorWithMeta(frame.ToolCallID, server, tool, frame.Args, errRaw, state)
	}
	var details domain.LiveToolDetails
	if kind != domain.LiveTool {
		details.Name = frame.ToolName
	}
	var args struct{ Path, Command, Pattern string }
	if len(frame.Args) <= 64<<10 && json.Unmarshal(frame.Args, &args) == nil {
		switch frame.ToolName {
		case "bash":
			details.Summary = commandActivitySummary(args.Command)
			details.Detail = traceCommandDetail(args.Command)
		case "read", "write", "edit":
			details.Summary = activity.fileSummary(args.Path)
			details.Detail = details.Summary
		case "grep", "find", "ls":
			details.Summary = activity.fileSummary(args.Path)
			details.Detail = searchToolDetail(args.Pattern, details.Summary)
		}
	}
	if state == domain.LiveToolFailed {
		details.Error = traceErrorText(frame.Result, nil)
	}
	return activity.tool(frame.ToolCallID, kind, state, details)
}
