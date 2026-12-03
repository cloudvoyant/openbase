package vercel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Private helpers ------------------------------------------------------------

const (
	defaultBlobAPIBaseURL     = "https://blob.vercel-storage.com"
	defaultBlobSeedMaxObjects = 500
	defaultBlobSeedMaxBytes   = int64(100 << 20)
	blobSeedWorkerCount       = 8
)

type blobSeedLimits struct {
	maxObjects int
	maxBytes   int64
}

func (l blobSeedLimits) normalized() blobSeedLimits {
	out := l
	if out.maxObjects <= 0 {
		out.maxObjects = defaultBlobSeedMaxObjects
	}
	if out.maxBytes <= 0 {
		out.maxBytes = defaultBlobSeedMaxBytes
	}
	return out
}

type blobSeedResult struct {
	copiedObjects int
	copiedBytes   int64
}

type vercelBlobItem struct {
	URL         string `json:"url"`
	Pathname    string `json:"pathname"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"`
}

func fetchVercelBlobToken(ctx context.Context, apiBaseURL, apiToken, teamID, projectID, envKey string) (string, error) {
	if strings.TrimSpace(apiToken) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(envKey) == "" {
		return "", errors.New("vercel: API token, project ID, and env key are required to resolve BLOB_READ_WRITE_TOKEN")
	}
	base := strings.TrimRight(defaultVercelStr(apiBaseURL, defaultVercelAPIBaseURL), "/")
	client := &http.Client{Timeout: 30 * time.Second}
	q := url.Values{"decrypt": {"true"}}
	if tid := strings.TrimSpace(teamID); tid != "" {
		q.Set("teamId", tid)
	}
	listURL := fmt.Sprintf("%s/v10/projects/%s/env?%s", base, url.PathEscape(projectID), q.Encode())
	raw, err := vercelAPIGET(ctx, client, apiToken, listURL)
	if err != nil {
		return "", fmt.Errorf("vercel: list project env vars: %w", err)
	}
	tok, err := extractProjectBlobToken(ctx, client, base, apiToken, teamID, projectID, envKey, raw)
	if err == nil {
		core.LogEvent("DEBUG", "openbase.vercel.blob", "vercel.blob.token.resolved", map[string]any{
			"project_id": projectID,
			"env_key":    envKey,
		})
	}
	return tok, err
}

func extractProjectBlobToken(ctx context.Context, client *http.Client, base, apiToken, teamID, projectID, envKey string, raw []byte) (string, error) {
	var payload struct {
		Envs []struct {
			ID    string `json:"id"`
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"envs"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("vercel: parse project env vars: %w", err)
	}
	for _, ev := range payload.Envs {
		if ev.Key != envKey {
			continue
		}
		if strings.HasPrefix(ev.Value, "vercel_blob_rw_") {
			return ev.Value, nil
		}
		if ev.ID != "" {
			return fetchDecryptedProjectEnv(ctx, client, base, apiToken, teamID, projectID, ev.ID)
		}
	}
	return "", fmt.Errorf("vercel: env var %s not found on project %s", envKey, projectID)
}

func fetchDecryptedProjectEnv(ctx context.Context, client *http.Client, base, apiToken, teamID, projectID, envID string) (string, error) {
	q := url.Values{}
	if strings.TrimSpace(teamID) != "" {
		q.Set("teamId", strings.TrimSpace(teamID))
	}
	target := fmt.Sprintf("%s/v9/projects/%s/env/%s", base, url.PathEscape(projectID), url.PathEscape(envID))
	if encoded := q.Encode(); encoded != "" {
		target += "?" + encoded
	}
	raw, err := vercelAPIGET(ctx, client, apiToken, target)
	if err != nil {
		return "", err
	}
	var detail struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return "", err
	}
	if detail.Value == "" {
		return "", fmt.Errorf("vercel: decrypted env %s returned empty value", envID)
	}
	return detail.Value, nil
}

func vercelAPIGET(ctx context.Context, client *http.Client, apiToken, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiToken))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: status %d: %s", target, resp.StatusCode, string(raw))
	}
	return raw, nil
}

func seedVercelBlobStore(ctx context.Context, blobBaseURL, srcToken, dstToken string, limits blobSeedLimits) (blobSeedResult, error) {
	srcTok := strings.TrimSpace(srcToken)
	dstTok := strings.TrimSpace(dstToken)
	if srcTok == "" || dstTok == "" || srcTok == dstTok {
		return blobSeedResult{}, nil
	}
	base := strings.TrimRight(defaultVercelStr(blobBaseURL, defaultBlobAPIBaseURL), "/")
	lim := limits.normalized()
	core.LogEvent("DEBUG", "openbase.vercel.blob", "vercel.blob.seed.started", map[string]any{
		"max_objects": lim.maxObjects,
		"max_bytes":   lim.maxBytes,
	})
	client := &http.Client{Timeout: 45 * time.Second}

	items, err := listVercelBlobs(ctx, client, base, srcTok)
	if err != nil {
		return blobSeedResult{}, err
	}
	var totalBytes int64
	for _, it := range items {
		totalBytes += it.Size
	}
	if len(items) > lim.maxObjects {
		return blobSeedResult{}, fmt.Errorf("vercel: seed source store has %d blobs, exceeding SeedMaxObjects (%d)", len(items), lim.maxObjects)
	}
	if totalBytes > lim.maxBytes {
		return blobSeedResult{}, fmt.Errorf("vercel: seed source store has %d bytes, exceeding SeedMaxBytes (%d)", totalBytes, lim.maxBytes)
	}
	if len(items) == 0 {
		core.LogEvent("INFO", "openbase.vercel.blob", "vercel.blob.seed.completed", map[string]any{
			"copied_objects": 0,
			"copied_bytes":   0,
		})
		return blobSeedResult{}, nil
	}
	if err := runVercelBlobCopyPool(ctx, client, base, srcTok, dstTok, items); err != nil {
		return blobSeedResult{}, err
	}
	core.LogEvent("INFO", "openbase.vercel.blob", "vercel.blob.seed.completed", map[string]any{
		"copied_objects": len(items),
		"copied_bytes":   totalBytes,
	})
	return blobSeedResult{copiedObjects: len(items), copiedBytes: totalBytes}, nil
}

func listVercelBlobs(ctx context.Context, client *http.Client, base, rwToken string) ([]vercelBlobItem, error) {
	var all []vercelBlobItem
	cursor := ""
	for {
		q := url.Values{"limit": {"1000"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+rwToken)
		req.Header.Set("x-api-version", "7")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("vercel: list blobs: status %d: %s", resp.StatusCode, string(raw))
		}
		var page struct {
			Blobs   []vercelBlobItem `json:"blobs"`
			HasMore bool             `json:"hasMore"`
			Cursor  string           `json:"cursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("vercel: parse blob list: %w", err)
		}
		all = append(all, page.Blobs...)
		if !page.HasMore || page.Cursor == "" {
			return all, nil
		}
		cursor = page.Cursor
	}
}

func runVercelBlobCopyPool(
	ctx context.Context,
	client *http.Client,
	base, srcToken, dstToken string,
	items []vercelBlobItem,
) error {
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan vercelBlobItem, len(items))
	for _, it := range items {
		jobs <- it
	}
	close(jobs)

	workers := blobSeedWorkerCount
	if len(items) < workers {
		workers = len(items)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if workCtx.Err() != nil {
					return
				}
				if err := copySingleVercelBlob(workCtx, client, base, srcToken, dstToken, item); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func copySingleVercelBlob(
	ctx context.Context,
	client *http.Client,
	base, srcToken, dstToken string,
	item vercelBlobItem,
) error {
	data, ct, err := downloadVercelBlob(ctx, client, srcToken, item)
	if err != nil {
		return err
	}
	return uploadVercelBlob(ctx, client, base, dstToken, item.Pathname, ct, data)
}

func downloadVercelBlob(ctx context.Context, client *http.Client, srcToken string, item vercelBlobItem) ([]byte, string, error) {
	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, item.URL, nil)
	if err != nil {
		return nil, "", err
	}
	if srcToken != "" {
		getReq.Header.Set("Authorization", "Bearer "+srcToken)
	}
	getResp, err := client.Do(getReq)
	if err != nil {
		return nil, "", fmt.Errorf("vercel: download seed blob %s: %w", item.Pathname, err)
	}
	data, readErr := io.ReadAll(getResp.Body)
	ct := defaultVercelStr(item.ContentType, getResp.Header.Get("Content-Type"))
	_ = getResp.Body.Close()
	if readErr != nil {
		return nil, "", readErr
	}
	if getResp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("vercel: download seed blob %s: status %d", item.Pathname, getResp.StatusCode)
	}
	return data, ct, nil
}

func uploadVercelBlob(ctx context.Context, client *http.Client, base, dstToken, rawPath, contentType string, data []byte) error {
	pathname := strings.TrimLeft(rawPath, "/")
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/"+pathname, bytes.NewReader(data))
	if err != nil {
		return err
	}
	putReq.Header.Set("Authorization", "Bearer "+dstToken)
	putReq.Header.Set("x-api-version", "7")
	putReq.Header.Set("x-add-random-suffix", "0")
	putReq.Header.Set("x-allow-overwrite", "1")
	if contentType != "" {
		putReq.Header.Set("x-content-type", contentType)
	}
	putResp, err := client.Do(putReq)
	if err != nil {
		return fmt.Errorf("vercel: upload seed blob %s: %w", pathname, err)
	}
	putRaw, _ := io.ReadAll(putResp.Body)
	_ = putResp.Body.Close()
	if putResp.StatusCode >= 300 {
		return fmt.Errorf("vercel: upload seed blob %s: status %d: %s", pathname, putResp.StatusCode, string(putRaw))
	}
	return nil
}

func purgeVercelBlobStore(ctx context.Context, blobBaseURL, rwToken string) (int, error) {
	tok := strings.TrimSpace(rwToken)
	if tok == "" {
		return 0, nil
	}
	base := strings.TrimRight(defaultVercelStr(blobBaseURL, defaultBlobAPIBaseURL), "/")
	client := &http.Client{Timeout: 30 * time.Second}

	items, err := listVercelBlobs(ctx, client, base, tok)
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}
	urls := make([]string, 0, len(items))
	for _, it := range items {
		urls = append(urls, it.URL)
	}
	payload, _ := json.Marshal(map[string][]string{"urls": urls})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/delete", bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("x-api-version", "7")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("vercel: purge blobs: status %d: %s", resp.StatusCode, string(raw))
	}
	core.LogEvent("INFO", "openbase.vercel.blob", "vercel.blob.purge.completed", map[string]any{
		"deleted_count": len(urls),
	})
	return len(urls), nil
}
