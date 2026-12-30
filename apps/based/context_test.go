package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Fixtures -------------------------------------------------------------------

func setupRealBackendContext(t *testing.T, stacks map[[2]string]string) *BasedContext {
	t.Helper()
	root := t.TempDir()
	backendDir := filepath.Join(root, "backend")
	homeDir := filepath.Join(root, "pulumi-home")
	require.NoError(t, os.MkdirAll(backendDir, 0o755))
	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	t.Setenv("PULUMI_HOME", homeDir)
	t.Setenv("PULUMI_CONFIG_PASSPHRASE", "")

	backendURL := "file://" + filepath.ToSlash(backendDir)
	env := []string{"PULUMI_BACKEND_URL=" + backendURL, "PULUMI_SKIP_UPDATE_CHECK=true"}
	idx := 0
	for key, yamlDoc := range stacks {
		idx++
		dir := filepath.Join(root, "stack-"+key[0]+"-"+key[1])
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(yamlDoc), 0o644))
		_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", backendURL}, Dir: dir, Env: env})
		require.NoError(t, err)
		_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", key[1], "--non-interactive"}, Dir: dir, Env: env})
		require.NoError(t, err)
		_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", key[1], "--yes", "--non-interactive", "--skip-preview"}, Dir: dir, Env: env})
		require.NoError(t, err)
	}
	client := openbase.NewClient(openbase.ClientConfig{
		BackendURL: backendURL,
		Org:        "organization",
		WorkDir:    root,
		EnvLookup:  func(string) string { return "" },
	})
	return &BasedContext{Client: client}
}
