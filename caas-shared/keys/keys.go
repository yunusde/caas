package keys

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// GenerateCacheKey creates a deterministic cache key scoped by service, rule version,
// purge epoch, HTTP method, path, sorted query params, and declared variance headers.
// Header matching is case-insensitive.
func GenerateCacheKey(
	serviceID string,
	ruleVersion int64,
	purgeEpoch int64,
	method string,
	path string,
	queryParams url.Values,
	headers map[string]string,
	cacheKeyHeaders []string,
) string {
	var sb strings.Builder

	sb.WriteString(strings.ToUpper(method))
	sb.WriteByte(':')
	sb.WriteString(path)
	sb.WriteByte('?')
	if queryParams != nil {
		// url.Values.Encode() sorts keys lexicographically.
		sb.WriteString(queryParams.Encode())
	}
	sb.WriteByte('#')

	if len(cacheKeyHeaders) > 0 && len(headers) > 0 {
		// Build lowercase lookup map for case-insensitive matching.
		lowerHeaders := make(map[string]string, len(headers))
		for k, v := range headers {
			lowerHeaders[strings.ToLower(k)] = v
		}

		normalizedKeys := make([]string, len(cacheKeyHeaders))
		for i, h := range cacheKeyHeaders {
			normalizedKeys[i] = strings.ToLower(strings.TrimSpace(h))
		}
		sort.Strings(normalizedKeys)

		var parts []string
		for _, h := range normalizedKeys {
			if h == "" {
				continue
			}
			if val, ok := lowerHeaders[h]; ok {
				parts = append(parts, h+"="+val)
			}
		}
		sb.WriteString(strings.Join(parts, "&"))
	}

	digest := sha256.Sum256([]byte(sb.String()))
	return fmt.Sprintf("caas:%s:v%d:e%d:%s", serviceID, ruleVersion, purgeEpoch, hex.EncodeToString(digest[:]))
}

// GenerateConcreteKey produces a canonical key for stability tracking of a specific URL + sorted query.
func GenerateConcreteKey(method, path, rawQuery string) string {
	var sb strings.Builder
	sb.WriteString(strings.ToUpper(method))
	sb.WriteByte(':')
	sb.WriteString(path)
	if rawQuery != "" {
		if parsed, err := url.ParseQuery(rawQuery); err == nil {
			encoded := parsed.Encode()
			if encoded != "" {
				sb.WriteByte('?')
				sb.WriteString(encoded)
			}
		} else {
			sb.WriteByte('?')
			sb.WriteString(rawQuery)
		}
	}
	return sb.String()
}
