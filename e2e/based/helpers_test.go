package based_e2e_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

// TestMain compiles the real `based` binary and `ob` symlink once for all suites in e2e/based.
func TestMain(m *testing.M) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "locate repo root: %v\n", err)
		os.Exit(1)
	}
	binDir := filepath.Join(repoRoot, "e2e", "outputs", "based", "_bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", binDir, err)
		os.Exit(1)
	}
	sharedBasedBin = filepath.Join(binDir, "based")
	sharedOBBin = filepath.Join(binDir, "ob")
	if _, err := osx.Run(context.Background(), osx.ExecSpec{
		Name: "go",
		Args: []string{"build", "-o", sharedBasedBin, "./apps/based"},
		Dir:  repoRoot,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "build ./apps/based: %v\n", err)
		os.Exit(1)
	}
	_ = os.Remove(sharedOBBin)
	if err := os.Symlink(sharedBasedBin, sharedOBBin); err != nil {
		fmt.Fprintf(os.Stderr, "symlink ob -> based: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// Private helpers ------------------------------------------------------------

var (
	sharedBasedBin string
	sharedOBBin    string
)

const defaultGCSStateBucket = "gs://cloudvoyant-openbase-pulumi-state"

type basedHarness struct {
	repoRoot      string
	outDir        string
	workDir       string
	backendURL    string
	gcsPrefix     string
	baseEnv       []string
	logFile       string
	prettyLogFile string
	live          bool
	keep          bool
	gcpProject    string
	stacks        []deployedStack
}

type deployedStack struct {
	dir       string
	stackName string
}

func newBasedHarness(t *testing.T, suiteSlug string) *basedHarness {
	t.Helper()
	repoRoot := testutils.RepoRoot(t)
	safeName := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	outDir := filepath.Join(repoRoot, "e2e", "outputs", "based", safeName)
	require.NoError(t, os.RemoveAll(outDir))
	require.NoError(t, os.MkdirAll(outDir, 0o755))

	homeDir := filepath.Join(outDir, "pulumi-home")
	workDir := filepath.Join(outDir, "workspace")
	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(workDir, ".git"), 0o755))

	live := isLiveMode()
	keep := os.Getenv("OPENBASE_E2E_KEEP") == "1"
	gcpProject := testutils.FirstNonEmpty(os.Getenv("OPENBASE_TEST_GCP_PROJECT"), "cloudvoyant-openbase")

	var backendURL, gcsPrefix string
	if live {
		bucket := strings.TrimRight(testutils.FirstNonEmpty(os.Getenv("OPENBASE_TEST_PULUMI_BACKEND_URL"), defaultGCSStateBucket), "/")
		runID := fmt.Sprintf("e2e-based-%s-%d", suiteSlug, time.Now().UnixNano()%1_000_000)
		backendURL = bucket + "/" + runID
		if strings.HasPrefix(backendURL, "gs://") {
			gcsPrefix = backendURL
		}
	} else {
		stateDir := filepath.Join(outDir, "state")
		require.NoError(t, os.MkdirAll(stateDir, 0o755))
		backendURL = "file://" + filepath.ToSlash(stateDir)
	}

	h := &basedHarness{
		repoRoot:      repoRoot,
		outDir:        outDir,
		workDir:       workDir,
		backendURL:    backendURL,
		gcsPrefix:     gcsPrefix,
		logFile:       filepath.Join(outDir, "commands.log"),
		prettyLogFile: filepath.Join(outDir, "commands.pretty.log"),
		live:          live,
		keep:          keep,
		gcpProject:    gcpProject,
		baseEnv: []string{
			"PULUMI_HOME=" + homeDir,
			"PULUMI_BACKEND_URL=" + backendURL,
			"PULUMI_CONFIG_PASSPHRASE=",
			"PULUMI_SKIP_UPDATE_CHECK=true",
			"OPENBASE_JWT_TOKEN=",
			"OPENBASE_PROTECTION_BYPASS=",
			"OPENBASE_GATEWAY_ADDR=",
			"OPENBASE_ENV=",
		},
	}

	t.Cleanup(func() {
		if h.keep {
			return
		}
		h.cleanupStacks()
		if h.gcsPrefix != "" {
			_, _ = osx.Run(context.Background(), osx.ExecSpec{
				Name: "gcloud",
				Args: []string{"storage", "rm", "--recursive", h.gcsPrefix},
			})
		}
	})

	return h
}

func isLiveMode() bool {
	if os.Getenv("OPENBASE_E2E_OFFLINE") == "1" {
		return false
	}
	return testutils.IsLiveEnabled("OPENBASE_TEST_GCP")
}

func (h *basedHarness) deployYAMLStack(t *testing.T, dirName, stackName, yamlDoc string) {
	t.Helper()
	dir := filepath.Join(h.outDir, "stacks", dirName)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(yamlDoc), 0o644))
	_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", h.backendURL}, Dir: dir, Env: h.baseEnv})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", stackName, "--non-interactive"}, Dir: dir, Env: h.baseEnv})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", stackName, "--yes", "--non-interactive", "--skip-preview"}, Dir: dir, Env: h.baseEnv})
	require.NoError(t, err)
	h.stacks = append(h.stacks, deployedStack{dir: dir, stackName: stackName})
}

func (h *basedHarness) deployGoStack(t *testing.T, dirName, pulumiProject, stackName, mainGo string, extraEnv ...string) {
	t.Helper()
	dir := filepath.Join(h.outDir, "stacks", dirName)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	pulumiYAML := fmt.Sprintf("name: %s\nruntime:\n  name: go\n  options:\n    binary: ./program\n", pulumiProject)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(pulumiYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainGo), 0o644))

	// Compile the Go Pulumi program against the repository's root go.mod so no nested go.mod is needed.
	binPath := filepath.Join(dir, "program")
	_, buildErr := osx.Run(context.Background(), osx.ExecSpec{
		Name: "go",
		Args: []string{"build", "-o", binPath, filepath.Join(dir, "main.go")},
		Dir:  h.repoRoot,
		Env:  append(h.baseEnv, extraEnv...),
	})
	require.NoError(t, buildErr)

	env := append(append([]string{}, h.baseEnv...), extraEnv...)
	_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", h.backendURL}, Dir: dir, Env: env})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", stackName, "--non-interactive"}, Dir: dir, Env: env})
	require.NoError(t, err)
	h.stacks = append(h.stacks, deployedStack{dir: dir, stackName: stackName})

	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", stackName, "--yes", "--non-interactive", "--skip-preview"}, Dir: dir, Env: env})
	require.NoError(t, err)
}

func (h *basedHarness) cleanupStacks() {
	for i := len(h.stacks) - 1; i >= 0; i-- {
		s := h.stacks[i]
		_, _ = osx.Run(context.Background(), osx.ExecSpec{
			Name: "pulumi",
			Args: []string{"destroy", "--stack", s.stackName, "--yes", "--non-interactive", "--skip-preview"},
			Dir:  s.dir,
			Env:  h.baseEnv,
		})
		_, _ = osx.Run(context.Background(), osx.ExecSpec{
			Name: "pulumi",
			Args: []string{"stack", "rm", s.stackName, "--yes", "--force"},
			Dir:  s.dir,
			Env:  h.baseEnv,
		})
	}
}

func (h *basedHarness) runBased(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	return h.execCLI(t, h.workDir, sharedBasedBin, args...)
}

func (h *basedHarness) runOB(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	return h.execCLI(t, h.workDir, sharedOBBin, args...)
}

func (h *basedHarness) runBasedInDir(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	return h.execCLI(t, dir, sharedBasedBin, args...)
}

func (h *basedHarness) execCLI(t *testing.T, dir, bin string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), h.baseEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}
	chunk := fmt.Sprintf("$ %s %s\n%s%sexit_code: %d\n\n", filepath.Base(bin), strings.Join(args, " "), stdout.String(), stderr.String(), exitCode)
	appendFile(t, h.logFile, chunk)
	appendFile(t, h.prettyLogFile, testutils.FormatPrettyLogChunk(chunk))
	return stdout.String(), stderr.String(), exitCode
}

func (h *basedHarness) writeArtifact(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(h.outDir, name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	return p
}

func (h *basedHarness) assertLogArtifacts(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(h.logFile)
	require.NoError(t, err)
	require.NotEmpty(t, raw)
	pretty, err := os.ReadFile(h.prettyLogFile)
	require.NoError(t, err)
	require.Contains(t, string(pretty), "🟢 exit_code: 0")
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	_, writeErr := f.WriteString(content)
	closeErr := f.Close()
	require.NoError(t, writeErr)
	require.NoError(t, closeErr)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}
