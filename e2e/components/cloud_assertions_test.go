package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Private helpers ------------------------------------------------------------

type gcsBucketMetadata struct {
	Labels                   map[string]string `json:"labels"`
	VersioningEnabled        bool              `json:"versioning_enabled"`
	PublicAccessPrevention   string            `json:"public_access_prevention"`
	UniformBucketLevelAccess bool              `json:"uniform_bucket_level_access"`
	SoftDeletePolicy         struct {
		RetentionDurationSeconds string `json:"retentionDurationSeconds"`
	} `json:"soft_delete_policy"`
}

type imageCDNProbeReport struct {
	URL            string `json:"url"`
	Status         int    `json:"status"`
	ContentType    string `json:"contentType"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	VercelCache    string `json:"vercelCache"`
	CacheControl   string `json:"cacheControl"`
	OriginalWidth  int    `json:"originalWidth"`
	OriginalHeight int    `json:"originalHeight"`
}

func assertContains(t *testing.T, haystack, needle string) {
	t.Helper()
	require.Contains(t, haystack, needle)
}

func assertEqualStr(t *testing.T, label, got, want string) {
	t.Helper()
	require.Equal(t, want, got, label)
}

func describeGCSBucket(t *testing.T, bucketName string) gcsBucketMetadata {
	t.Helper()
	raw := runCommand(t, repositoryRoot(t), "gcloud", "storage", "buckets", "describe", "gs://"+bucketName, "--format=json")
	var meta gcsBucketMetadata
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatalf("unmarshal bucket metadata: %v\n%s", err, raw)
	}
	return meta
}

func assertProtectedBucketFields(t *testing.T, bucketName string, meta gcsBucketMetadata) {
	t.Helper()
	if !meta.UniformBucketLevelAccess {
		t.Fatalf("expected uniform_bucket_level_access on %s", bucketName)
	}
	assertEqualStr(t, "public_access_prevention", meta.PublicAccessPrevention, "enforced")
	if !meta.VersioningEnabled {
		t.Fatalf("expected versioning_enabled on %s", bucketName)
	}
	assertEqualStr(t, "soft_delete_policy", meta.SoftDeletePolicy.RetentionDurationSeconds, "604800")
}

func assertBucketsAbsent(t *testing.T, names ...string) {
	t.Helper()
	for _, b := range names {
		if b != "" {
			assertBucketAbsent(t, b)
		}
	}
}

func assertBucketAbsent(t *testing.T, bucketName string) {
	t.Helper()
	out := commandFailureEnv(t, repositoryRoot(t), nil, "gcloud", "storage", "buckets", "describe", "gs://"+bucketName)
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "not found") && !strings.Contains(lower, "404") {
		t.Fatalf("expected 404/not found for gs://%s, got:\n%s", bucketName, out)
	}
}

func seedGCSObject(t *testing.T, bucketName, key, content string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := storage.NewClient(ctx)
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}
	defer func() { _ = client.Close() }()
	wc := client.Bucket(bucketName).Object(key).NewWriter(ctx)
	wc.ContentType = "text/plain"
	if _, err := wc.Write([]byte(content)); err != nil {
		_ = wc.Close()
		t.Fatalf("seed bucket %s/%s: %v", bucketName, key, err)
	}
	if err := wc.Close(); err != nil {
		t.Fatalf("close seed bucket %s/%s: %v", bucketName, key, err)
	}
}

func readGCSObject(t *testing.T, bucketName, key string) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := storage.NewClient(ctx)
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}
	defer func() { _ = client.Close() }()
	rc, err := client.Bucket(bucketName).Object(key).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read bucket %s/%s: %v", bucketName, key, err)
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read body %s/%s: %v", bucketName, key, err)
	}
	return string(raw), true
}

func generateTestPNG(width, height int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func decodeImageDims(data []byte) (int, int, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", err
	}
	return cfg.Width, cfg.Height, format, nil
}

func assertCloudRunServicesAbsent(t *testing.T, gcpProject string, names ...string) {
	t.Helper()
	for _, svc := range names {
		if svc != "" {
			assertCloudRunAbsent(t, gcpProject, svc)
		}
	}
}

func assertCloudRunAbsent(t *testing.T, gcpProject, serviceName string) {
	t.Helper()
	out := commandFailureEnv(
		t,
		repositoryRoot(t),
		nil,
		"gcloud", "run", "services", "describe", serviceName,
		"--region=us-central1",
		"--project="+gcpProject,
	)
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "cannot find") && !strings.Contains(lower, "not found") && !strings.Contains(lower, "404") {
		t.Fatalf("expected Cloud Run service %s absent, got:\n%s", serviceName, out)
	}
}

func assertSecretAbsent(t *testing.T, gcpProject, secretID string) {
	t.Helper()
	out := commandFailureEnv(
		t,
		repositoryRoot(t),
		nil,
		"gcloud", "secrets", "describe", secretID,
		"--project="+gcpProject,
	)
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "not found") && !strings.Contains(lower, "404") {
		t.Fatalf("expected Secret Manager secret %s absent, got:\n%s", secretID, out)
	}
}

func assertServiceAccountAbsent(t *testing.T, gcpProject, email string) {
	t.Helper()
	var listed string
	for range 8 {
		listed = strings.TrimSpace(runCommand(
			t,
			repositoryRoot(t),
			"gcloud", "iam", "service-accounts", "list",
			"--project="+gcpProject,
			"--filter=email="+email,
			"--format=value(email)",
		))
		if listed == "" {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if listed != "" {
		t.Fatalf("expected SA %s deleted, still listed: %s", email, listed)
	}
}

func detectNeonOrgID(t *testing.T) string {
	t.Helper()
	if orgID := os.Getenv("NEON_ORG_ID"); orgID != "" {
		return orgID
	}
	orgID, err := goutils.DetectNeonOrgID(context.Background(), os.Getenv("NEON_API_KEY"))
	require.NoError(t, err)
	return orgID
}

func querySingleText(t *testing.T, connURL, sqlQuery string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, connURL)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var out string
	if err := conn.QueryRow(ctx, sqlQuery).Scan(&out); err != nil {
		t.Fatalf("queryRow: %v", err)
	}
	return out
}

func assertNeonStatus(t *testing.T, targetURL string, want int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("NEON_API_KEY"))
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("Neon API GET %s: %v", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("Neon API GET %s status = %d, want %d (%s)", targetURL, resp.StatusCode, want, string(raw))
	}
}

func prepareKindeSandboxApp(t *testing.T, tenant, vProj, appProject, teamSlug string) (string, string) {
	t.Helper()
	redirects, logouts := expectedInitialKindeURLs(tenant, vProj, teamSlug)
	return prepareKindeSandboxByPrefix(t, tenant, "openbase-e2e-ob", "openbase-e2e-"+appProject, redirects, logouts)
}

func prepareKindeSandboxByPrefix(t *testing.T, envName, prefix, fallbackName string, redirects, logouts []string) (string, string) {
	t.Helper()
	issuer, clientID, clientSecret := kindeMgmtEnv(envName)
	tok, err := goutils.KindeMgmtToken(context.Background(), issuer, clientID, clientSecret)
	require.NoError(t, err)
	apps, err := goutils.ListKindeApps(context.Background(), issuer, tok)
	require.NoError(t, err)
	var kept *goutils.KindeApp
	for _, app := range apps {
		if !strings.HasPrefix(app.Name, prefix) {
			continue
		}
		if kept == nil {
			cp := app
			kept = &cp
			continue
		}
		_ = goutils.DeleteKindeApp(context.Background(), issuer, tok, app.ID)
	}
	if kept == nil {
		return "", fallbackName
	}
	require.NoError(t, goutils.SetKindeAppURLs(context.Background(), issuer, tok, kept.ID, redirects, logouts))
	return kept.ID, kept.Name
}

func expectedInitialKindeURLs(tenant, vProj, teamSlug string) ([]string, []string) {
	if tenant != "prod" {
		redirects := []string{
			"http://localhost:3000/api/auth/kinde_callback",
			"http://localhost:5173/api/auth/kinde_callback",
			fmt.Sprintf("https://%s.vercel.app/api/auth/kinde_callback", vProj),
			fmt.Sprintf("https://%s-%s.vercel.app/api/auth/kinde_callback", vProj, teamSlug),
			fmt.Sprintf("https://%s-*-%s.vercel.app/api/auth/kinde_callback", vProj, teamSlug),
		}
		logouts := []string{
			"http://localhost:3000/",
			"http://localhost:5173/",
			fmt.Sprintf("https://%s.vercel.app/", vProj),
			fmt.Sprintf("https://%s-%s.vercel.app/", vProj, teamSlug),
			fmt.Sprintf("https://%s-*-%s.vercel.app/", vProj, teamSlug),
		}
		slices.Sort(redirects)
		slices.Sort(logouts)
		return redirects, logouts
	}
	redirects := []string{
		fmt.Sprintf("https://%s.vercel.app/api/auth/kinde_callback", vProj),
		fmt.Sprintf("https://%s-%s.vercel.app/api/auth/kinde_callback", vProj, teamSlug),
		fmt.Sprintf("https://%s-stage-%s.vercel.app/api/auth/kinde_callback", vProj, teamSlug),
	}
	logouts := []string{
		fmt.Sprintf("https://%s.vercel.app/", vProj),
		fmt.Sprintf("https://%s-%s.vercel.app/", vProj, teamSlug),
		fmt.Sprintf("https://%s-stage-%s.vercel.app/", vProj, teamSlug),
	}
	slices.Sort(redirects)
	slices.Sort(logouts)
	return redirects, logouts
}

func countOpenBaseKindeApps(t *testing.T, tenant string) int {
	t.Helper()
	return countKindeAppsByPrefix(t, tenant, "openbase-e2e-ob")
}

func countKindeAppsByPrefix(t *testing.T, envName, prefix string) int {
	t.Helper()
	issuer, clientID, clientSecret := kindeMgmtEnv(envName)
	tok, err := goutils.KindeMgmtToken(context.Background(), issuer, clientID, clientSecret)
	require.NoError(t, err)
	apps, err := goutils.ListKindeApps(context.Background(), issuer, tok)
	require.NoError(t, err)
	count := 0
	for _, app := range apps {
		if strings.HasPrefix(app.Name, prefix) {
			count++
		}
	}
	return count
}

func kindeMgmtEnv(envName string) (string, string, string) {
	if envName == "prod" {
		return kinde.NormalizeIssuerURL(os.Getenv("KINDE_PROD_TENANT_DOMAIN")),
			os.Getenv("KINDE_PROD_M2M_CLIENT_ID"),
			os.Getenv("KINDE_PROD_M2M_CLIENT_SECRET")
	}
	dom := testutils.FirstNonEmpty(os.Getenv("KINDE_NONPROD_TENANT_DOMAIN"), os.Getenv("KINDE_DEV_TENANT_DOMAIN"))
	cid := testutils.FirstNonEmpty(os.Getenv("KINDE_NONPROD_M2M_CLIENT_ID"), os.Getenv("KINDE_DEV_M2M_CLIENT_ID"))
	sec := testutils.FirstNonEmpty(os.Getenv("KINDE_NONPROD_M2M_CLIENT_SECRET"), os.Getenv("KINDE_DEV_M2M_CLIENT_SECRET"))
	return kinde.NormalizeIssuerURL(dom), cid, sec
}

func assertLoginRedirect(t *testing.T, redirectURI string, status int, loc string) {
	t.Helper()
	if (status != http.StatusFound && status != http.StatusSeeOther) || strings.Contains(strings.ToLower(loc), "error=") {
		t.Fatalf("expected 302 login redirect for %s, got status=%d loc=%q", redirectURI, status, loc)
	}
}

func assertRedirectRejected(t *testing.T, redirectURI string, status int, loc, body string) {
	t.Helper()
	if status == http.StatusFound || status == http.StatusSeeOther {
		if !strings.Contains(strings.ToLower(loc), "error") {
			t.Fatalf("expected unallowed redirect %s to be rejected, got 302 to %q", redirectURI, loc)
		}
		return
	}
	if status < 400 && !strings.Contains(strings.ToLower(body), "redirect") && !strings.Contains(strings.ToLower(body), "error") {
		t.Fatalf("expected rejection for %s, got status=%d", redirectURI, status)
	}
}

func callKindeAuthorize(t *testing.T, issuer, clientID, redirectURI string) (int, string, string) {
	t.Helper()
	q := url.Values{
		"client_id":     {clientID},
		"response_type": {"code"},
		"scope":         {"openid email"},
		"redirect_uri":  {redirectURI},
		"state":         {"openbase_e2e_state_12345"},
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(issuer + "/oauth2/auth?" + q.Encode())
	if err != nil {
		t.Fatalf("GET /oauth2/auth: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(raw)
}

func assertVercelBlobCleanup(t *testing.T, teamID, projectID, storeID string) {
	t.Helper()
	if projectID != "" {
		assertVercelStatus(t, fmt.Sprintf("https://api.vercel.com/v9/projects/%s?teamId=%s", projectID, teamID), http.StatusNotFound)
	}
	if storeID != "" {
		assertVercelStatus(t, fmt.Sprintf("https://api.vercel.com/v1/storage/stores/%s?teamId=%s", storeID, teamID), http.StatusNotFound)
	}
}

func detectVercelTeam(t *testing.T) (string, string) {
	t.Helper()
	if id, slug := os.Getenv("VERCEL_TEAM_ID"), os.Getenv("VERCEL_TEAM_SLUG"); id != "" && slug != "" {
		return id, slug
	}
	id, slug, err := goutils.DetectVercelTeam(context.Background(), os.Getenv("VERCEL_TOKEN"))
	require.NoError(t, err)
	return id, slug
}

func inspectStageBlobEnvVars(t *testing.T, teamID, projectID, stageEnvID string) (bool, bool) {
	t.Helper()
	raw := vercelGET(t, fmt.Sprintf("https://api.vercel.com/v10/projects/%s/env?teamId=%s", projectID, teamID), http.StatusOK)
	var list struct {
		Envs []struct {
			Key                  string   `json:"key"`
			CustomEnvironmentIDs []string `json:"customEnvironmentIds"`
		} `json:"envs"`
	}
	_ = json.Unmarshal(raw, &list)
	var hasToken, hasBase bool
	for _, ev := range list.Envs {
		if !slices.Contains(ev.CustomEnvironmentIDs, stageEnvID) {
			continue
		}
		hasToken = hasToken || ev.Key == "BLOB_READ_WRITE_TOKEN"
		hasBase = hasBase || ev.Key == "BLOB_BASE_URL"
	}
	return hasToken, hasBase
}

func putVercelBlobRaw(t *testing.T, rwToken, key string, data []byte, contentType string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, "https://blob.vercel-storage.com/"+strings.TrimLeft(key, "/"), bytes.NewReader(data))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+rwToken)
	req.Header.Set("x-api-version", "7")
	req.Header.Set("x-add-random-suffix", "0")
	req.Header.Set("x-allow-overwrite", "1")
	if contentType != "" {
		req.Header.Set("x-content-type", contentType)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	require.Less(t, resp.StatusCode, 300, "vercel blob put %s failed: %s", key, string(raw))
	var parsed struct {
		URL string `json:"url"`
	}
	require.NoError(t, json.Unmarshal(raw, &parsed))
	return parsed.URL
}

func getVercelBlobRaw(t *testing.T, baseURL, rwToken, key string) ([]byte, int) {
	t.Helper()
	target := fmt.Sprintf("%s/%s?cb=%d", strings.TrimRight(baseURL, "/"), strings.TrimLeft(key, "/"), time.Now().UnixNano())
	req, err := http.NewRequest(http.MethodGet, target, nil)
	require.NoError(t, err)
	req.Header.Set("Cache-Control", "no-cache")
	if rwToken != "" {
		req.Header.Set("Authorization", "Bearer "+rwToken)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return raw, resp.StatusCode
}

func waitForVercelBlobContent(t *testing.T, baseURL, rwToken, key, want string, timeout time.Duration) ([]byte, int) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastBody []byte
	var lastStatus int
	for {
		lastBody, lastStatus = getVercelBlobRaw(t, baseURL, rwToken, key)
		if lastStatus == http.StatusOK && string(lastBody) == want {
			return lastBody, lastStatus
		}
		if time.Now().After(deadline) {
			return lastBody, lastStatus
		}
		time.Sleep(3 * time.Second)
	}
}

func purgeVercelStoreBlobs(rwToken string) {
	if strings.TrimSpace(rwToken) == "" {
		return
	}
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest(http.MethodGet, "https://blob.vercel-storage.com?limit=1000", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+rwToken)
	req.Header.Set("x-api-version", "7")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var list struct {
		Blobs []struct {
			URL string `json:"url"`
		} `json:"blobs"`
	}
	if json.Unmarshal(raw, &list) != nil || len(list.Blobs) == 0 {
		return
	}
	urls := make([]string, 0, len(list.Blobs))
	for _, b := range list.Blobs {
		urls = append(urls, b.URL)
	}
	payload, _ := json.Marshal(map[string][]string{"urls": urls})
	delReq, err := http.NewRequest(http.MethodPost, "https://blob.vercel-storage.com/delete", bytes.NewReader(payload))
	if err != nil {
		return
	}
	delReq.Header.Set("Authorization", "Bearer "+rwToken)
	delReq.Header.Set("x-api-version", "7")
	delReq.Header.Set("Content-Type", "application/json")
	delResp, err := client.Do(delReq)
	if err == nil {
		_ = delResp.Body.Close()
	}
}

func probeUnauthenticatedPreview(t *testing.T, targetURL string) (int, string) {
	t.Helper()
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(targetURL)
	if err != nil {
		t.Fatalf("GET %s: %v", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.Header.Get("Location")
}

func assertPreviewStatusBlocked(t *testing.T, targetURL string, status int, loc string) {
	t.Helper()
	blocked := status == http.StatusUnauthorized ||
		status == http.StatusForbidden ||
		((status == http.StatusFound || status == http.StatusTemporaryRedirect) && strings.Contains(loc, "vercel.com"))
	if !blocked {
		t.Fatalf("expected unauthenticated preview %s blocked (401/403 or 302 to vercel.com SSO), got status=%d loc=%q", targetURL, status, loc)
	}
}

func vercelGET(t *testing.T, targetURL string, wantStatus int) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("VERCEL_TOKEN"))
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("Vercel GET %s: %v", targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("Vercel GET %s status = %d, want %d: %s", targetURL, resp.StatusCode, wantStatus, string(raw))
	}
	return raw
}

func assertVercelStatus(t *testing.T, targetURL string, want int) {
	t.Helper()
	_ = vercelGET(t, targetURL, want)
}

func waitGCPForwardingRulesAndDisksCleared(t *testing.T, gcpProject, runID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		fwds := strings.TrimSpace(runCommand(
			t, repositoryRoot(t),
			"gcloud", "compute", "forwarding-rules", "list",
			"--project="+gcpProject,
			"--filter=description~"+runID+" OR labels.openbase-e2e-run="+runID,
			"--format=value(name)",
		))
		disks := strings.TrimSpace(runCommand(
			t, repositoryRoot(t),
			"gcloud", "compute", "disks", "list",
			"--project="+gcpProject,
			"--filter=name~pvc- AND labels.openbase-e2e-run="+runID,
			"--format=value(name)",
		))
		if fwds == "" && disks == "" {
			return
		}
		time.Sleep(10 * time.Second)
	}
	t.Errorf("timed out waiting for GCP forwarding rules and disks for run %s to deprovision before GKE cluster destroy", runID)
}

func assertGKEOrphansAbsent(t *testing.T, gcpProject, runID, networkName string) string {
	t.Helper()
	type check struct {
		label string
		args  []string
	}
	checks := []check{
		{
			label: "clusters",
			args:  []string{"container", "clusters", "list", "--project=" + gcpProject, "--filter=resourceLabels.openbase-e2e-run=" + runID, "--format=json"},
		},
		{
			label: "forwarding_rules",
			args:  []string{"compute", "forwarding-rules", "list", "--project=" + gcpProject, "--filter=description~" + runID + " OR labels.openbase-e2e-run=" + runID, "--format=json"},
		},
		{
			label: "addresses",
			args:  []string{"compute", "addresses", "list", "--project=" + gcpProject, "--filter=description~" + runID + " OR labels.openbase-e2e-run=" + runID, "--format=json"},
		},
		{
			label: "disks",
			args:  []string{"compute", "disks", "list", "--project=" + gcpProject, "--filter=labels.openbase-e2e-run=" + runID, "--format=json"},
		},
		{
			label: "networks",
			args:  []string{"compute", "networks", "list", "--project=" + gcpProject, "--filter=name=" + networkName, "--format=json"},
		},
		{
			label: "dns_zones",
			args:  []string{"dns", "managed-zones", "list", "--project=" + gcpProject, "--filter=labels.openbase-e2e-run=" + runID, "--format=json"},
		},
	}
	var transcript strings.Builder
	for _, c := range checks {
		raw := strings.TrimSpace(runCommand(t, repositoryRoot(t), "gcloud", c.args...))
		fmt.Fprintf(&transcript, "$ gcloud %s\n%s\n", strings.Join(c.args, " "), raw)
		require.Equal(t, "[]", raw, "expected zero orphan %s for run %s in %s, got:\n%s", c.label, runID, gcpProject, raw)
	}
	return transcript.String()
}
