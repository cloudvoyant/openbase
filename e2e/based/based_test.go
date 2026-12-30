package based_e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

func TestBasedCLILifecycle(t *testing.T) {
	t.Run("given compiled based and ob binaries against a real shared Pulumi backend and HTTP Gateway", func(t *testing.T) {
		// Arrange.
		repoRoot := testutils.RepoRoot(t)
		outDir := filepath.Join(repoRoot, "e2e", "outputs", "based", "TestBasedCLILifecycle")
		require.NoError(t, os.RemoveAll(outDir))
		require.NoError(t, os.MkdirAll(outDir, 0o755))

		logFile := filepath.Join(outDir, "commands.log")
		prettyLogFile := filepath.Join(outDir, "commands.pretty.log")
		binDir := filepath.Join(outDir, "bin")
		require.NoError(t, os.MkdirAll(binDir, 0o755))
		basedBin := filepath.Join(binDir, "based")
		obBin := filepath.Join(binDir, "ob")

		// Build the real compiled `based` binary and `ob` symlink alias.
		_, buildErr := osx.Run(context.Background(), osx.ExecSpec{
			Name: "go",
			Args: []string{"build", "-o", basedBin, "./apps/based"},
			Dir:  repoRoot,
		})
		require.NoError(t, buildErr)
		require.NoError(t, os.Symlink(basedBin, obBin))

		// Provision real Pulumi stacks in a clean file:// state backend under e2e/outputs/based/.
		stateDir := filepath.Join(outDir, "state")
		homeDir := filepath.Join(outDir, "pulumi-home")
		workDir := filepath.Join(outDir, "workspace")
		require.NoError(t, os.MkdirAll(stateDir, 0o755))
		require.NoError(t, os.MkdirAll(homeDir, 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(workDir, ".git"), 0o755))

		backendURL := "file://" + filepath.ToSlash(stateDir)
		baseEnv := []string{
			"PULUMI_HOME=" + homeDir,
			"PULUMI_BACKEND_URL=" + backendURL,
			"PULUMI_CONFIG_PASSPHRASE=",
			"PULUMI_SKIP_UPDATE_CHECK=true",
			"OPENBASE_JWT_TOKEN=",
			"OPENBASE_PROTECTION_BYPASS=",
			"OPENBASE_GATEWAY_ADDR=",
			"OPENBASE_ENV=",
		}

		deployStack(t, outDir, baseEnv, backendURL, "platform", "platform", `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      gcp:
        kind: gcp-account
        attributes:
          gcpProject: cloudvoyant-openbase
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          baseDomain: based.cloudvoyant.io
          protectionBypassHeader: x-openbase-protection-bypass
          protectionBypassSecret: e2e-bypass-secret
          kubeconfig: "apiVersion: v1\nkind: Config\nclusters:\n- name: e2e-platform\n"
`)
		deployStack(t, outDir, baseEnv, backendURL, "difflab-shared", "shared", `name: difflab-io-shared
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      db:
        kind: neon-project
        attributes:
          projectId: neon-e2e-123
`)
		deployStack(t, outDir, baseEnv, backendURL, "difflab-dev", "dev", `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      db:
        kind: neon-database
        attributes:
          databaseName: difflab_dev
          connectionString: postgres://e2e:supersecret@neon.tech/difflab_dev
`)
		deployStack(t, outDir, baseEnv, backendURL, "difflab-pr", "preview-pr-42", `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      api:
        kind: gcp-cloud-run
        attributes:
          url: https://api-pr-42.gcp.based.cloudvoyant.io
          visibility: authenticated
      frontend:
        kind: vercel-webapp
        attributes:
          url: https://difflab-pr-42.vercel.app
          visibility: public
      ops:
        kind: k8s-service
        attributes:
          url: https://ops-pr-42.based.cloudvoyant.io
          externalUrl: https://ops-pr-42.based.cloudvoyant.io
          internalUrl: http://ops.difflab-io-preview-pr-42.svc.cluster.local
          visibility: internal
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
      worker:
        kind: k8s-service
        attributes:
          url: http://worker.difflab-io-preview-pr-42.svc.cluster.local
          internalUrl: http://worker.difflab-io-preview-pr-42.svc.cluster.local
          visibility: private
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
`)

		// Start a live HTTP Gateway server enforcing protectionBypassSecret and Bearer JWT.
		var observedHost string
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observedHost = r.Host
			if r.Header.Get(openbase.DefaultBypassHeader) == "e2e-bypass-secret" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"bypass","path":%q}`, r.URL.Path)
				return
			}
			if r.Header.Get("Authorization") == "Bearer e2e-jwt-token" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"jwt","path":%q}`, r.URL.Path)
				return
			}
			w.Header().Set("Location", "https://staff-oidc.cloudvoyant.io/oauth2/auth")
			w.WriteHeader(http.StatusFound)
		}))
		defer gateway.Close()
		gatewayAddr := strings.TrimPrefix(gateway.URL, "http://")

		t.Run("when running based --verbose projects ls and --json", func(t *testing.T) {
			// Act.
			stdout, stderr, code := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "--verbose", "projects", "ls")
			jsonOut, _, jsonCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "projects", "ls", "--json")
			writeArtifact(t, filepath.Join(outDir, "projects.json"), jsonOut)

			// Assert.
			t.Run("then projects are grouped in canonical tier order and verbose slog events are emitted", func(t *testing.T) {
				require.Equal(t, 0, code)
				require.Contains(t, stdout, "platform")
				require.Contains(t, stdout, "difflab-io")
				require.Contains(t, stdout, "shared, dev, preview-pr-42")
				require.Contains(t, stderr, "msg=osx.exec.start")
				require.Contains(t, stderr, "msg=osx.exec.done")

				require.Equal(t, 0, jsonCode)
				var groups []openbase.ProjectGroup
				require.NoError(t, json.Unmarshal([]byte(jsonOut), &groups))
				require.Len(t, groups, 2)
				require.Equal(t, "platform", groups[0].Project)
				require.Equal(t, []string{"shared", "dev", "preview-pr-42"}, groups[1].Stacks)
			})
		})

		t.Run("when running ob lookup across platform, dev, and invalid environments", func(t *testing.T) {
			// Act.
			platJSON, _, platCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, obBin, "lookup", "--project", "platform", "--json")
			writeArtifact(t, filepath.Join(outDir, "platform-lookup.json"), platJSON)
			devJSON, _, devCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, obBin, "lookup", "--project", "difflab-io", "--env", "dev", "--json")
			rawSecret, _, attrCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, obBin, "lookup", "k8s", "--project", "platform", "--attr", "protectionBypassSecret")
			_, badEnvStderr, badEnvCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, obBin, "lookup", "--project", "difflab-io", "--env", "staging")

			// Assert.
			t.Run("then secret attributes are redacted by default and explicit --attr reveals the value", func(t *testing.T) {
				require.Equal(t, 0, platCode)
				require.Contains(t, platJSON, `"kubeconfig": "<redacted>"`)
				require.Contains(t, platJSON, `"protectionBypassSecret": "<redacted>"`)
				require.Equal(t, 0, devCode)
				require.Contains(t, devJSON, `"connectionString": "<redacted>"`)
				require.Equal(t, 0, attrCode)
				require.Equal(t, "e2e-bypass-secret\n", rawSecret)
			})

			t.Run("then unsupported environments fail fast with ErrInvalidEnvironment", func(t *testing.T) {
				require.NotEqual(t, 0, badEnvCode)
				require.Contains(t, badEnvStderr, "invalid environment")
			})
		})

		t.Run("when inspecting, curling, and proxying services through ob svc and based service", func(t *testing.T) {
			// Act.
			svcJSON, _, listCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, obBin, "svc", "ls", "--project", "difflab-io", "--env", "preview-pr-42", "--json")
			writeArtifact(t, filepath.Join(outDir, "services.json"), svcJSON)
			unauthOut, _, unauthCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--unauth", "--gateway-addr", gatewayAddr)
			bypassOut, _, bypassCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--gateway-addr", gatewayAddr)
			jwtOut, _, jwtCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--jwt", "e2e-jwt-token", "--gateway-addr", gatewayAddr)
			_, privStderr, privCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "service", "curl", "worker", "/healthz", "--project", "difflab-io", "--env", "preview-pr-42")

			// Assert.
			t.Run("then multi-provider services across k8s, gcp, and vercel list with 4-tier Gateway auth", func(t *testing.T) {
				require.Equal(t, 0, listCode)
				var svcs []openbase.Service
				require.NoError(t, json.Unmarshal([]byte(svcJSON), &svcs))
				require.Len(t, svcs, 4)
				require.Equal(t, "gcp", svcs[0].Provider)
				require.Equal(t, "gateway-auth", svcs[0].GatewayAuth)
				require.Equal(t, "vercel", svcs[1].Provider)
				require.Equal(t, "preview-protected", svcs[1].GatewayAuth)
				require.Equal(t, "k8s", svcs[2].Provider)
				require.Equal(t, "internal-protected", svcs[2].GatewayAuth)
				require.Equal(t, "k8s", svcs[3].Provider)
				require.Equal(t, "cluster-only", svcs[3].GatewayAuth)
			})

			t.Run("then curl enforces --unauth blocking, auto-injects bypass/JWT, and rejects private services", func(t *testing.T) {
				require.Equal(t, 0, unauthCode)
				require.Equal(t, "ops-pr-42.based.cloudvoyant.io", observedHost)
				require.Contains(t, unauthOut, "302 Found")
				require.Contains(t, unauthOut, "location: https://staff-oidc.cloudvoyant.io/oauth2/auth")

				require.Equal(t, 0, bypassCode)
				require.Contains(t, bypassOut, "200 OK")
				require.Contains(t, bypassOut, `"auth":"bypass"`)

				require.Equal(t, 0, jwtCode)
				require.Contains(t, jwtOut, "200 OK")
				require.Contains(t, jwtOut, `"auth":"jwt"`)

				require.NotEqual(t, 0, privCode)
				require.Contains(t, privStderr, "based service proxy worker")
			})

			t.Run("then based service proxy forwards localhost requests with injected Gateway bypass auth", func(t *testing.T) {
				// Arrange / Act.
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, basedBin, "service", "proxy", "ops", "--project", "difflab-io", "--env", "preview-pr-42", "--port", "0", "--gateway-addr", gatewayAddr)
				cmd.Dir = workDir
				cmd.Env = append(os.Environ(), baseEnv...)
				stdoutPipe, err := cmd.StdoutPipe()
				require.NoError(t, err)
				var stderrBuf bytes.Buffer
				cmd.Stderr = &stderrBuf
				require.NoError(t, cmd.Start())

				reader := bufio.NewReader(stdoutPipe)
				banner, readErr := reader.ReadString('\n')
				require.NoError(t, readErr, "stderr: %s", stderrBuf.String())
				require.Contains(t, banner, "Proxying ops (internal) -> http://127.0.0.1:")

				startIdx := strings.Index(banner, "http://127.0.0.1:")
				endIdx := strings.Index(banner[startIdx:], " ")
				localBase := banner[startIdx : startIdx+endIdx]

				resp, httpErr := (&http.Client{Timeout: 5 * time.Second}).Get(localBase + "/e2e-proxy")
				require.NoError(t, httpErr)
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()

				_ = cmd.Process.Signal(syscall.SIGINT)
				waitErr := cmd.Wait()

				// Assert.
				require.NoError(t, waitErr)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, string(body), `"auth":"bypass"`)
				require.Contains(t, string(body), `"/e2e-proxy"`)
			})
		})

		t.Run("when running based k8s kubeconfig, then raw YAML prints to stdout and --write creates a 0600 file", func(t *testing.T) {
			// Act.
			kcOut, _, kcCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "k8s", "kubeconfig")
			kcFile := filepath.Join(outDir, "platform-kubeconfig.yaml")
			writeOut, _, writeCode := execCLI(t, logFile, prettyLogFile, workDir, baseEnv, basedBin, "k8s", "kubeconfig", "--write", kcFile)

			// Assert.
			require.Equal(t, 0, kcCode)
			require.Contains(t, kcOut, "name: e2e-platform")
			require.Equal(t, 0, writeCode)
			require.Contains(t, writeOut, "Wrote kubeconfig to "+kcFile)
			info, statErr := os.Stat(kcFile)
			require.NoError(t, statErr)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})

		t.Run("when inspecting E2E log artifacts, then paired commands.log and emoji commands.pretty.log exist", func(t *testing.T) {
			// Act.
			rawLog, err1 := os.ReadFile(logFile)
			prettyLog, err2 := os.ReadFile(prettyLogFile)

			// Assert.
			require.NoError(t, err1)
			require.NoError(t, err2)
			require.Contains(t, string(rawLog), "msg=osx.exec.done")
			require.Contains(t, string(prettyLog), "🟢 exit_code: 0")
			require.Contains(t, string(prettyLog), "🔴 exit_code: 1")
		})
	})
}

// Private helpers ------------------------------------------------------------

func deployStack(t *testing.T, outDir string, baseEnv []string, backendURL, dirName, stackName, yamlDoc string) {
	t.Helper()
	dir := filepath.Join(outDir, "stacks", dirName)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(yamlDoc), 0o644))
	_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", backendURL}, Dir: dir, Env: baseEnv})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", stackName, "--non-interactive"}, Dir: dir, Env: baseEnv})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", stackName, "--yes", "--non-interactive", "--skip-preview"}, Dir: dir, Env: baseEnv})
	require.NoError(t, err)
}

func execCLI(t *testing.T, logFile, prettyLogFile, dir string, extraEnv []string, bin string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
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
	appendFile(t, logFile, chunk)
	appendFile(t, prettyLogFile, testutils.FormatPrettyLogChunk(chunk))
	return stdout.String(), stderr.String(), exitCode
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

func writeArtifact(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}
