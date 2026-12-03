package vercel

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

// CDNConfig configures Vercel Edge Network caching and /_vercel/image optimization for a WebApp deployment.
type CDNConfig struct {
	// EnableImageOptimization merges Vercel images configuration (sizes, formats, remotePatterns) into the deployed vercel.json.
	EnableImageOptimization bool
	// ImageSizes overrides allowed /_vercel/image widths (defaults to [640, 828, 1200, 1920, 3840]).
	ImageSizes []int
	// ImageFormats overrides output image MIME types (defaults to ["image/avif", "image/webp"]).
	ImageFormats []string
	// MinimumCacheTTL sets the minimum edge cache TTL in seconds for optimized images (defaults to 3600).
	MinimumCacheTTL int
	// RemoteImageHosts lists additional remote hostnames allowed by /_vercel/image (linked BlobStore hostnames are added automatically).
	RemoteImageHosts []string
	// CacheControl optionally adds a CDN-Cache-Control header rule to vercel.json for static/media assets on the Vercel Edge Network.
	CacheControl string
	// CacheSource optionally overrides the vercel.json header source pattern (defaults to static/media asset extensions so dynamic API/HTML routes are never cached).
	CacheSource string
}

// Private helpers ------------------------------------------------------------

var (
	defaultCDNImageSizes   = []int{640, 828, 1200, 1920, 3840}
	defaultCDNImageFormats = []string{"image/avif", "image/webp"}
)

const (
	defaultCDNMinCacheTTL = 3600
	vercelBlobHostPattern = "*.public.blob.vercel-storage.com"
	defaultCDNCacheSource = "/(.*\\.(?:png|jpg|jpeg|webp|avif|gif|svg|ico|css|js|woff2))"
)

func hasLinkedBlobStore(links []core.Resource) bool {
	for _, link := range links {
		if link != nil && link.Link().Kind == "vercel-blob" {
			return true
		}
	}
	return false
}

func stageWebAppSourceDir(sourceDir string, cdn *CDNConfig, links []core.Resource) (string, error) {
	if cdn == nil || (!cdn.EnableImageOptimization && strings.TrimSpace(cdn.CacheControl) == "") {
		return sourceDir, nil
	}
	stagedDir, err := os.MkdirTemp("", "openbase-vercel-stage-*")
	if err != nil {
		return "", fmt.Errorf("vercel: create CDN staging dir: %w", err)
	}
	if err := copyDirContents(sourceDir, stagedDir); err != nil {
		_ = os.RemoveAll(stagedDir)
		return "", err
	}
	if err := mergeStagedVercelJSON(stagedDir, cdn, hasLinkedBlobStore(links)); err != nil {
		_ = os.RemoveAll(stagedDir)
		return "", err
	}
	return stagedDir, nil
}

func copyDirContents(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		return copySingleFile(path, dst)
	})
}

func copySingleFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func mergeStagedVercelJSON(stagedDir string, cdn *CDNConfig, includeBlobHost bool) error {
	cfgPath := filepath.Join(stagedDir, "vercel.json")
	doc := map[string]any{}
	if raw, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("vercel: parse %s: %w", cfgPath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	if cdn.EnableImageOptimization {
		doc["images"] = buildMergedImagesConfig(doc["images"], cdn, includeBlobHost)
	}
	if cc := strings.TrimSpace(cdn.CacheControl); cc != "" {
		doc["headers"] = appendCDNHeaderRule(doc["headers"], defaultVercelStr(cdn.CacheSource, defaultCDNCacheSource), cc)
	}

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("vercel: encode staged vercel.json: %w", err)
	}
	if err := os.WriteFile(cfgPath, append(encoded, '\n'), 0o600); err != nil {
		return err
	}
	core.LogEvent("DEBUG", "openbase.vercel.cdn", "vercel.cdn.staged", map[string]any{
		"image_optimization": cdn.EnableImageOptimization,
		"include_blob_host":  includeBlobHost,
		"cache_source":       defaultVercelStr(cdn.CacheSource, defaultCDNCacheSource),
	})
	return nil
}

func buildMergedImagesConfig(existing any, cdn *CDNConfig, includeBlobHost bool) map[string]any {
	images := map[string]any{}
	if m, ok := existing.(map[string]any); ok {
		for k, v := range m {
			images[k] = v
		}
	}
	sizes := cdn.ImageSizes
	if len(sizes) == 0 {
		sizes = defaultCDNImageSizes
	}
	formats := cdn.ImageFormats
	if len(formats) == 0 {
		formats = defaultCDNImageFormats
	}
	ttl := cdn.MinimumCacheTTL
	if ttl <= 0 {
		ttl = defaultCDNMinCacheTTL
	}
	if _, ok := images["sizes"]; !ok {
		images["sizes"] = sizes
	}
	if _, ok := images["formats"]; !ok {
		images["formats"] = formats
	}
	if _, ok := images["minimumCacheTTL"]; !ok {
		images["minimumCacheTTL"] = ttl
	}
	images["remotePatterns"] = mergeRemotePatterns(images["remotePatterns"], cdn.RemoteImageHosts, includeBlobHost)
	return images
}

func mergeRemotePatterns(existing any, hosts []string, includeBlobHost bool) []any {
	var patterns []any
	seen := map[string]bool{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			patterns = append(patterns, item)
			if m, ok := item.(map[string]any); ok {
				if h, ok := m["hostname"].(string); ok {
					seen[strings.ToLower(strings.TrimSpace(h))] = true
				}
			}
		}
	}
	allHosts := make([]string, 0, len(hosts)+1)
	if includeBlobHost {
		allHosts = append(allHosts, vercelBlobHostPattern)
	}
	allHosts = append(allHosts, hosts...)
	for _, h := range allHosts {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		patterns = append(patterns, map[string]string{
			"protocol": "https",
			"hostname": clean,
		})
	}
	return patterns
}

func appendCDNHeaderRule(existing any, source, cacheControl string) []any {
	var headers []any
	if list, ok := existing.([]any); ok {
		headers = slices.Clone(list)
	}
	headers = append(headers, map[string]any{
		"source": source,
		"headers": []map[string]string{
			{"key": "CDN-Cache-Control", "value": cacheControl},
		},
	})
	return headers
}
