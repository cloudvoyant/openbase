package testutils

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils"
)

// Public API -----------------------------------------------------------------

const (
	// DefaultDestroyTimeout is the default timeout for destroying a live E2E Pulumi stack during cleanup.
	DefaultDestroyTimeout = 8 * time.Minute
	// GKEDestroyTimeout is the extended timeout for destroying GKE cluster stacks during live E2E cleanup.
	GKEDestroyTimeout = 20 * time.Minute
	// DefaultE2ETTL is the default expiration duration stamped in openbase-expires-at TTL labels for E2E resources.
	DefaultE2ETTL = 90 * time.Minute
)

// RunManifest records non-secret stack and workspace metadata under e2e/outputs/components/<Test>/run-manifest.json.
type RunManifest struct {
	TestName              string            `json:"testName"`
	Fixture               string            `json:"fixture"`
	Project               string            `json:"project"`
	WorkspaceDir          string            `json:"workspaceDir"`
	PulumiHome            string            `json:"pulumiHome"`
	BackendURL            string            `json:"backendUrl"`
	Stacks                []string          `json:"stacks"`
	Env                   map[string]string `json:"env,omitempty"`
	LiveURLs              map[string]string `json:"liveUrls,omitempty"`
	VercelProjectID       string            `json:"vercelProjectId,omitempty"`
	VercelTeamID          string            `json:"vercelTeamId,omitempty"`
	BlobBaseURL           string            `json:"blobBaseUrl,omitempty"`
	E2ERunID              string            `json:"e2eRunId,omitempty"`
	ExpiresAt             int64             `json:"expiresAt,omitempty"`
	DestroyTimeoutSeconds int               `json:"destroyTimeoutSeconds,omitempty"`
	CleanedUp             bool              `json:"cleanedUp"`
	UpdatedAt             string            `json:"updatedAt"`
}

// E2ETTLLabels builds canonical GCP resource labels stamping E2E ownership and Unix-epoch expiration for e2e:clean-orphaned-sandboxes.
func E2ETTLLabels(runID string, ttl time.Duration, now ...time.Time) map[string]string {
	base := time.Now().UTC()
	if len(now) > 0 && !now[0].IsZero() {
		base = now[0].UTC()
	}
	if ttl <= 0 {
		ttl = DefaultE2ETTL
	}
	labels := map[string]string{
		"openbase-e2e":        "true",
		"openbase-expires-at": fmt.Sprintf("%d", base.Add(ttl).Unix()),
	}
	if clean := strings.TrimSpace(runID); clean != "" {
		labels["openbase-e2e-run"] = clean
	}
	return labels
}

// LiveStackHarness manages an isolated Pulumi consumer checkout, output-dir state, artifact capture, and cleanup.
type LiveStackHarness struct {
	TestName        string
	Fixture         string
	Dir             string
	Project         string
	BackendURL      string
	PulumiHome      string
	OutputDir       string
	Keep            bool
	DestroyTimeout  time.Duration
	E2ERunID        string
	ExpiresAt       int64
	extraEnv        []string
	order           []string
	touched         map[string]bool
	liveURLs        map[string]string
	vercelProjectID string
	vercelTeamID    string
	blobBaseURL     string
	beforeDestroy   map[string][]func(t *testing.T)
	verifiers       []func(t *testing.T)
	mu              sync.Mutex
	secrets         []string
}

// NewLiveHarness materializes fixtureName + Pulumi state under e2e/outputs/components/<Test>, logs in, and registers cleanup.
func NewLiveHarness(t *testing.T, fixtureName, pulumiProject, baseBackend string, extraEnv ...string) *LiveStackHarness {
	t.Helper()
	suiteTest, _, _ := strings.Cut(t.Name(), "/")
	outDir := prepareArtifactDir(t, suiteTest)
	dir := CopyFixtureTo(t, fixtureName, filepath.Join(outDir, "workspace"))
	pulumiHome := filepath.Join(outDir, "pulumi-home")
	if err := os.MkdirAll(pulumiHome, 0o755); err != nil {
		t.Fatal(err)
	}
	runBackend := prepareBackendPath(t, outDir, baseBackend)
	h := &LiveStackHarness{
		TestName:       suiteTest,
		Fixture:        fixtureName,
		Dir:            dir,
		Project:        pulumiProject,
		BackendURL:     runBackend,
		PulumiHome:     pulumiHome,
		OutputDir:      outDir,
		Keep:           isKeepEnabled(),
		DestroyTimeout: DefaultDestroyTimeout,
		extraEnv:       extraEnv,
		touched:        map[string]bool{},
		liveURLs:       map[string]string{},
		beforeDestroy:  map[string][]func(t *testing.T){},
	}
	h.seedAmbientSecrets(extraEnv)
	h.writeWorkspaceMiseFile(t)
	h.Pulumi(t, nil, "login", runBackend)
	t.Cleanup(func() { h.cleanup(t) })
	return h
}

// SkipIfKeep skips destructive teardown subtests when OPENBASE_E2E_KEEP=1 so live deployments remain inspectable.
func (h *LiveStackHarness) SkipIfKeep(t *testing.T) {
	t.Helper()
	if h.Keep {
		t.Skip("skipping destructive preview teardown check because OPENBASE_E2E_KEEP=1 is set")
	}
}

// RecordLiveURL records a deployed stack URL for retained-run output and run-manifest.json.
func (h *LiveStackHarness) RecordLiveURL(stack, rawURL string) {
	if rawURL == "" {
		return
	}
	h.liveURLs[stack] = rawURL
	h.saveManifest(false)
}

// RecordVercelBlobStore records non-secret Vercel IDs so e2e:cleanup can purge blobs before destroying shared.
func (h *LiveStackHarness) RecordVercelBlobStore(projectID, teamID, blobBaseURL string) {
	h.vercelProjectID = projectID
	h.vercelTeamID = teamID
	h.blobBaseURL = blobBaseURL
	h.saveManifest(false)
}

// RegisterSecret registers a sensitive value so command transcripts and saved artifacts redact it.
func (h *LiveStackHarness) RegisterSecret(values ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, v := range values {
		h.addSecretLocked(v)
	}
}

// WriteArtifact writes secret-redacted text to e2e/outputs/components/<Test>/<filename> for human inspection.
func (h *LiveStackHarness) WriteArtifact(t *testing.T, filename, content string) string {
	t.Helper()
	target := filepath.Join(h.OutputDir, filename)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir artifact dir: %v", err)
	}
	if err := os.WriteFile(target, []byte(h.redact(content)), 0o644); err != nil {
		t.Fatalf("write artifact %s: %v", filename, err)
	}
	return target
}

// WriteJSONArtifact marshals v as indented JSON and writes a secret-redacted snapshot under e2e/outputs/components/<Test>.
func (h *LiveStackHarness) WriteJSONArtifact(t *testing.T, filename string, v any) string {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal artifact %s: %v", filename, err)
	}
	return h.WriteArtifact(t, filename, string(raw)+"\n")
}

// InitStack initializes stack and records it in run-manifest.json for reverse-order cleanup.
func (h *LiveStackHarness) InitStack(t *testing.T, stack string) {
	t.Helper()
	if !h.touched[stack] {
		h.touched[stack] = true
		h.order = append(h.order, stack)
	}
	h.Pulumi(t, nil, "stack", "init", stack, "--non-interactive")
	h.saveManifest(false)
}

// Pulumi executes a pulumi CLI command expected to succeed and appends to commands.log.
func (h *LiveStackHarness) Pulumi(t *testing.T, callEnv []string, args ...string) string {
	t.Helper()
	h.seedEnvSliceSecrets(callEnv)
	workDir := h.dirForStack(stackFromArgs(args))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	out, err := goutils.RunCommand(ctx, workDir, CommandEnvOverrides(RepoRoot(t), workDir, h.env(callEnv)), "pulumi", args...)
	require.NoError(t, err)
	if hasArg(args, "--show-secrets") {
		h.maybeRegisterSecretOutput(args, strings.TrimSpace(out))
	}
	h.appendTranscript(t.Name(), args, 0, out)
	return out
}

// PulumiFail executes a pulumi CLI command expected to fail, records commands.log, and returns combined output.
func (h *LiveStackHarness) PulumiFail(t *testing.T, callEnv []string, args ...string) string {
	t.Helper()
	h.seedEnvSliceSecrets(callEnv)
	workDir := h.dirForStack(stackFromArgs(args))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := goutils.RunCommandCombined(ctx, workDir, CommandEnvOverrides(RepoRoot(t), workDir, h.env(callEnv)), "pulumi", args...)
	require.Error(t, err, "pulumi %v unexpectedly succeeded:\n%s", args, out)
	h.appendTranscript(t.Name(), args, 1, out)
	return out
}

// Output returns a trimmed stack output (decrypting secrets when present).
func (h *LiveStackHarness) Output(t *testing.T, stack, key string) string {
	t.Helper()
	out := h.Pulumi(t, nil, "stack", "output", key, "--stack", stack, "--show-secrets")
	return strings.TrimSpace(out)
}

// SetDestroyTimeout overrides the per-stack destroy timeout (use GKEDestroyTimeout for GKE cluster stacks).
func (h *LiveStackHarness) SetDestroyTimeout(d time.Duration) {
	if d > 0 {
		h.DestroyTimeout = d
		h.saveManifest(false)
	}
}

// RecordE2ETTL records the E2E run ID and Unix-epoch expiration in run-manifest.json for e2e:clean-orphaned-sandboxes.
func (h *LiveStackHarness) RecordE2ETTL(runID string, expiresAt time.Time) {
	h.E2ERunID = strings.TrimSpace(runID)
	if !expiresAt.IsZero() {
		h.ExpiresAt = expiresAt.UTC().Unix()
	}
	h.saveManifest(false)
}

// BeforeDestroyStack registers a hook executed immediately before stack is destroyed during cleanup (for example waiting for GCP Load Balancers and Persistent Disks to drain before destroying a GKE cluster).
func (h *LiveStackHarness) BeforeDestroyStack(stack string, fn func(t *testing.T)) {
	if fn == nil {
		return
	}
	if h.beforeDestroy == nil {
		h.beforeDestroy = map[string][]func(t *testing.T){}
	}
	h.beforeDestroy[stack] = append(h.beforeDestroy[stack], fn)
}

// OnCleanupVerify appends a post-destroy verification hook run during t.Cleanup.
func (h *LiveStackHarness) OnCleanupVerify(fn func(t *testing.T)) {
	h.verifiers = append(h.verifiers, fn)
}

// LogEvent appends a secret-redacted JSONL record to events.log and a formatted entry to events.pretty.log.
func (h *LiveStackHarness) LogEvent(level, logger, message string, fields map[string]any) {
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      strings.ToUpper(strings.TrimSpace(level)),
		"logger":     logger,
		"message":    message,
	}
	for k, v := range fields {
		rec[k] = v
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line := h.redact(string(raw)) + "\n"
	h.appendDualLog("events.log", "events.pretty.log", line)
}

// AssertLogEvent verifies that a structured JSONL event (logger + message) was recorded in both <base>.log and <base>.pretty.log.
func (h *LiveStackHarness) AssertLogEvent(t *testing.T, baseName, logger, message string) {
	t.Helper()
	rawPath := filepath.Join(h.OutputDir, baseName+".log")
	prettyPath := filepath.Join(h.OutputDir, baseName+".pretty.log")
	rawBytes, err := os.ReadFile(rawPath)
	require.NoError(t, err, "read %s", rawPath)
	prettyBytes, err := os.ReadFile(prettyPath)
	require.NoError(t, err, "read %s", prettyPath)

	rawText := string(rawBytes)
	prettyText := string(prettyBytes)
	require.Contains(t, rawText, `"logger":"`+logger+`"`, "expected logger %q in %s", logger, rawPath)
	require.Contains(t, rawText, `"message":"`+message+`"`, "expected message %q in %s", message, rawPath)
	require.Contains(t, prettyText, "["+logger+"] "+message, "expected pretty entry for [%s] %s in %s", logger, message, prettyPath)
}

// Private helpers ------------------------------------------------------------

var ambientSecretEnvKeys = []string{
	"VERCEL_TOKEN",
	"NEON_API_KEY",
	"KINDE_NONPROD_M2M_CLIENT_SECRET",
	"KINDE_DEV_M2M_CLIENT_SECRET",
	"KINDE_PROD_M2M_CLIENT_SECRET",
	"KINDE_E2E_PASSWORD",
	"AGENTMAIL_API_KEY",
	"OPENBASE_TEST_SECRET_VALUE",
}

func prepareBackendPath(t *testing.T, outDir, baseBackend string) string {
	t.Helper()
	if strings.TrimSpace(baseBackend) == "" {
		stateDir := filepath.Join(outDir, "state")
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		return "file://" + filepath.ToSlash(stateDir)
	}
	runBackend := fmt.Sprintf("%s/run-%d", strings.TrimRight(baseBackend, "/"), time.Now().UnixNano())
	if strings.HasPrefix(runBackend, "file://") {
		if err := os.MkdirAll(strings.TrimPrefix(runBackend, "file://"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return runBackend
}

func prepareArtifactDir(t *testing.T, suiteTest string) string {
	t.Helper()
	outDir := filepath.Join(RepoRoot(t), "e2e", "outputs", "components", suiteTest)
	assertNoUncleanManifest(t, outDir)
	if err := os.RemoveAll(outDir); err != nil {
		t.Fatalf("clean artifact dir: %v", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("create artifact dir: %v", err)
	}
	return outDir
}

func assertNoUncleanManifest(t *testing.T, outDir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(outDir, "run-manifest.json"))
	if err != nil {
		return
	}
	var m RunManifest
	if json.Unmarshal(raw, &m) == nil && !m.CleanedUp && len(m.Stacks) > 0 {
		t.Fatalf(
			"leftover live stacks found in %s (%s); run 'mise run e2e:cleanup' before re-running",
			outDir,
			strings.Join(m.Stacks, ", "),
		)
	}
}

func (h *LiveStackHarness) writeWorkspaceMiseFile(t *testing.T) {
	t.Helper()
	var b strings.Builder
	b.WriteString("[env]\n")
	b.WriteString("GOWORK = \"off\"\n")
	_, _ = fmt.Fprintf(&b, "PULUMI_HOME = %q\n", h.PulumiHome)
	_, _ = fmt.Fprintf(&b, "PULUMI_BACKEND_URL = %q\n", h.BackendURL)
	b.WriteString("PULUMI_CONFIG_PASSPHRASE = \"\"\n")
	b.WriteString("PULUMI_SKIP_UPDATE_CHECK = \"true\"\n")
	nonSecret := nonSecretEnvMap(h.extraEnv)
	keys := make([]string, 0, len(nonSecret))
	for k := range nonSecret {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(&b, "%s = %q\n", k, nonSecret[k])
	}
	_ = os.WriteFile(filepath.Join(h.Dir, "mise.toml"), []byte(b.String()), 0o644)
	premiseManifest := filepath.Join(h.Dir, "premise.yaml")
	if raw, err := os.ReadFile(premiseManifest); err == nil {
		rendered := strings.ReplaceAll(string(raw), "{{BACKEND_URL}}", h.BackendURL)
		_ = os.WriteFile(premiseManifest, []byte(rendered), 0o644)
	}
}

func (h *LiveStackHarness) dirForStack(stack string) string {
	switch stack {
	case "platform":
		if dir := existingPulumiDir(filepath.Join(h.Dir, "infra", "platform")); dir != "" {
			return dir
		}
	case "shared":
		if dir := existingPulumiDir(filepath.Join(h.Dir, "infra", "shared")); dir != "" {
			return dir
		}
	}
	if dir := existingPulumiDir(filepath.Join(h.Dir, "infra", "env")); dir != "" {
		return dir
	}
	return h.Dir
}

func existingPulumiDir(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "Pulumi.yaml")); err == nil {
		return dir
	}
	return ""
}

func stackFromArgs(args []string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--stack" || args[i] == "-s" {
			return args[i+1]
		}
	}
	if len(args) >= 3 && args[0] == "stack" && (args[1] == "init" || args[1] == "select" || args[1] == "rm") {
		return args[2]
	}
	return ""
}

func (h *LiveStackHarness) saveManifest(cleanedUp bool) {
	m := RunManifest{
		TestName:              h.TestName,
		Fixture:               h.Fixture,
		Project:               h.Project,
		WorkspaceDir:          h.Dir,
		PulumiHome:            h.PulumiHome,
		BackendURL:            h.BackendURL,
		Stacks:                append([]string{}, h.order...),
		Env:                   nonSecretEnvMap(h.extraEnv),
		LiveURLs:              h.liveURLs,
		VercelProjectID:       h.vercelProjectID,
		VercelTeamID:          h.vercelTeamID,
		BlobBaseURL:           h.blobBaseURL,
		E2ERunID:              h.E2ERunID,
		ExpiresAt:             h.ExpiresAt,
		DestroyTimeoutSeconds: int(h.effectiveDestroyTimeout().Seconds()),
		CleanedUp:             cleanedUp,
		UpdatedAt:             time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(h.OutputDir, "run-manifest.json"), append(raw, '\n'), 0o644)
}

func nonSecretEnvMap(entries []string) map[string]string {
	out := map[string]string{}
	for _, kv := range entries {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || v == "" || isSensitiveKey(k) {
			continue
		}
		out[k] = v
	}
	return out
}

func isSensitiveKey(key string) bool {
	u := strings.ToUpper(key)
	return strings.Contains(u, "SECRET") || strings.Contains(u, "TOKEN") || strings.Contains(u, "PASSWORD") || strings.Contains(u, "KEY")
}

func (h *LiveStackHarness) seedAmbientSecrets(extraEnv []string) {
	for _, key := range ambientSecretEnvKeys {
		if v := os.Getenv(key); v != "" {
			h.RegisterSecret(v)
		}
	}
	h.seedEnvSliceSecrets(extraEnv)
}

func (h *LiveStackHarness) seedEnvSliceSecrets(entries []string) {
	for _, kv := range entries {
		k, v, ok := strings.Cut(kv, "=")
		if ok && v != "" && isSensitiveKey(k) {
			h.RegisterSecret(v)
		}
	}
}

func (h *LiveStackHarness) maybeRegisterSecretOutput(args []string, val string) {
	if val == "" || len(args) < 3 {
		return
	}
	lowerKey := strings.ToLower(args[2])
	if isSensitiveKey(lowerKey) || strings.HasPrefix(val, "postgres") {
		h.RegisterSecret(val)
	}
}

func (h *LiveStackHarness) addSecretLocked(raw string) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 6 {
		return
	}
	h.secrets = append(h.secrets, trimmed)
	if parsed, err := url.Parse(trimmed); err == nil && parsed.User != nil {
		if pw, ok := parsed.User.Password(); ok && len(pw) >= 6 {
			h.secrets = append(h.secrets, pw)
		}
	}
}

func (h *LiveStackHarness) redact(input string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := input
	for _, s := range h.secrets {
		out = strings.ReplaceAll(out, s, "[REDACTED]")
	}
	return out
}

func (h *LiveStackHarness) appendTranscript(testName string, args []string, exitCode int, output string) {
	entry := fmt.Sprintf(
		"=== %s [%s] ===\n$ pulumi %s\nexit_code: %d\n%s\n\n",
		time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		testName,
		h.redact(strings.Join(args, " ")),
		exitCode,
		strings.TrimSpace(h.redact(output)),
	)
	h.appendDualLog("commands.log", "commands.pretty.log", entry)
}

func (h *LiveStackHarness) appendDualLog(rawFile, prettyFile, chunk string) {
	appendLogFile(filepath.Join(h.OutputDir, rawFile), chunk)
	appendLogFile(filepath.Join(h.OutputDir, prettyFile), FormatPrettyLogChunk(chunk))
}

func appendLogFile(path, content string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(content)
}

func hasArg(args []string, target string) bool {
	return slices.Contains(args, target)
}

func isKeepEnabled() bool {
	return os.Getenv("OPENBASE_E2E_KEEP") == "1" || os.Getenv("OPENBASE_TEST_KEEP") == "1"
}

func (h *LiveStackHarness) env(callEnv []string) []string {
	base := []string{
		"PULUMI_HOME=" + h.PulumiHome,
		"PULUMI_BACKEND_URL=" + h.BackendURL,
		"PULUMI_CONFIG_PASSPHRASE=",
		"PULUMI_SKIP_UPDATE_CHECK=true",
	}
	base = append(base, h.extraEnv...)
	return append(base, callEnv...)
}

func (h *LiveStackHarness) cleanup(t *testing.T) {
	t.Helper()
	if h.Keep {
		h.saveManifest(false)
		h.logRetainedSummary(t)
		return
	}
	allOK := true
	for i := len(h.order) - 1; i >= 0; i-- {
		if !h.destroyStackForCleanup(t, h.order[i]) {
			allOK = false
		}
	}
	if allOK {
		h.saveManifest(true)
	}
	for _, verify := range h.verifiers {
		verify(t)
	}
}

func (h *LiveStackHarness) logRetainedSummary(t *testing.T) {
	t.Helper()
	t.Logf("=== RETAINED LIVE E2E ENVIRONMENT (%s) ===", h.TestName)
	t.Logf("Workspace : %s", h.Dir)
	t.Logf("State     : %s", h.BackendURL)
	t.Logf("Stacks    : %s", strings.Join(h.order, ", "))
	for _, stack := range h.order {
		if u, ok := h.liveURLs[stack]; ok {
			t.Logf("URL [%s] : %s", stack, u)
		}
	}
	t.Logf("Cleanup   : mise run e2e:cleanup")
}

func (h *LiveStackHarness) effectiveDestroyTimeout() time.Duration {
	if h.DestroyTimeout > 0 {
		return h.DestroyTimeout
	}
	return DefaultDestroyTimeout
}

func (h *LiveStackHarness) destroyStackForCleanup(t *testing.T, stack string) bool {
	t.Helper()
	for _, fn := range h.beforeDestroy[stack] {
		fn(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.effectiveDestroyTimeout())
	defer cancel()
	workDir := h.dirForStack(stack)
	baseEnv := append(os.Environ(), h.env(nil)...)
	unprotect := exec.CommandContext(ctx, "pulumi", "state", "unprotect", "--all", "--yes", "--stack", stack)
	unprotect.Dir = workDir
	unprotect.Env = baseEnv
	_ = unprotect.Run()

	if !h.runDestroyWithRetry(t, ctx, stack, workDir, baseEnv) {
		return false
	}
	rm := exec.CommandContext(ctx, "pulumi", "stack", "rm", stack, "--yes", "--non-interactive")
	rm.Dir = workDir
	rm.Env = baseEnv
	_ = rm.Run()
	return true
}

func (h *LiveStackHarness) runDestroyWithRetry(t *testing.T, ctx context.Context, stack, workDir string, _ []string) bool {
	t.Helper()
	out, err := goutils.DestroyPulumiStackWithRetry(ctx, workDir, CommandEnvOverrides(RepoRoot(t), workDir, h.env(nil)), stack, 3)
	if err != nil {
		t.Errorf("cleanup destroy stack %s: %v\n%s", stack, err, h.redact(out))
		return false
	}
	return true
}
