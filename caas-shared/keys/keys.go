package keys

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// forbiddenCacheKeyHeaders lists sensitive authentication/session headers that are
// strictly prohibited from being used in shared cache keys.
var forbiddenCacheKeyHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"proxy-authorization": true,
	"x-api-key":           true,
	"set-cookie":          true,
}

// IsForbiddenCacheKeyHeader reports whether a header name is a sensitive auth/session
// header that must never be included in cache_key_headers.
func IsForbiddenCacheKeyHeader(name string) bool {
	return forbiddenCacheKeyHeaders[strings.ToLower(strings.TrimSpace(name))]
}

// ValidateCacheKeyHeaders returns an error if any requested cache_key_header is forbidden.
func ValidateCacheKeyHeaders(headers []string) error {
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if trimmed == "" {
			continue
		}
		if IsForbiddenCacheKeyHeader(trimmed) {
			return fmt.Errorf("header %q is a sensitive auth/session header and cannot be used in cache_key_headers", trimmed)
		}
	}
	return nil
}

// NormalizeHeaderList trims, deduplicates (case-insensitively), and sorts a list of header names.
func NormalizeHeaderList(headers []string) []string {
	if len(headers) == 0 {
		return nil
	}
	seen := make(map[string]string, len(headers))
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, exists := seen[lower]; !exists {
			seen[lower] = trimmed
		}
	}
	if len(seen) == 0 {
		return nil
	}
	lowerKeys := make([]string, 0, len(seen))
	for k := range seen {
		lowerKeys = append(lowerKeys, k)
	}
	sort.Strings(lowerKeys)
	out := make([]string, 0, len(lowerKeys))
	for _, k := range lowerKeys {
		out = append(out, seen[k])
	}
	return out
}

// MergeHeaderLists combines multiple header lists, trimming, deduplicating (case-insensitively), and sorting.
func MergeHeaderLists(lists ...[]string) []string {
	total := 0
	for _, l := range lists {
		total += len(l)
	}
	if total == 0 {
		return nil
	}
	merged := make([]string, 0, total)
	for _, l := range lists {
		merged = append(merged, l...)
	}
	return NormalizeHeaderList(merged)
}

var responseHashSkipHeaders = map[string]bool{
	"connection":          true,
	"keep-alive":          true,
	"proxy-authenticate":  true,
	"proxy-authorization": true,
	"te":                  true,
	"trailers":            true,
	"transfer-encoding":   true,
	"upgrade":             true,
	"content-length":      true,
}

// HashResponseBody computes a deterministic SHA-256 hex digest of the raw response body bytes.
func HashResponseBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// HashResponse computes a deterministic SHA-256 hex digest of a response body and its
// non-ignored, non-hop-by-hop response headers. Ignored header names are matched case-insensitively
// and excluded from the hash while remaining intact in cached responses.
func HashResponse(body []byte, headers map[string]string, ignoredHeaders []string) string {
	if len(headers) == 0 {
		return HashResponseBody(body)
	}

	ignored := make(map[string]struct{}, len(ignoredHeaders))
	for _, h := range ignoredHeaders {
		lower := strings.ToLower(strings.TrimSpace(h))
		if lower != "" {
			ignored[lower] = struct{}{}
		}
	}

	lowerHeaders := make(map[string]string, len(headers))
	includedKeys := make([]string, 0, len(headers))
	for k, v := range headers {
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "" || responseHashSkipHeaders[lower] {
			continue
		}
		if _, skip := ignored[lower]; skip {
			continue
		}
		if _, exists := lowerHeaders[lower]; !exists {
			includedKeys = append(includedKeys, lower)
		}
		lowerHeaders[lower] = v
	}

	if len(includedKeys) == 0 {
		return HashResponseBody(body)
	}

	sort.Strings(includedKeys)

	h := sha256.New()
	h.Write(body)
	h.Write([]byte{0})
	for _, k := range includedKeys {
		h.Write([]byte(k))
		h.Write([]byte{':'})
		h.Write([]byte(lowerHeaders[k]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NormalizeBodyFields trims, deduplicates, and sorts JSONPath body field selectors.
func NormalizeBodyFields(fields []string) []string {
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		clean := normalizeJSONPath(f)
		if clean == "" {
			continue
		}
		seen[clean] = struct{}{}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HashRequestBody computes a deterministic SHA-256 hex digest of a request body.
//   - Empty bodies return "".
//   - Valid JSON bodies are canonicalized (lexicographically sorted object keys, no extra whitespace).
//   - If bodyFields is non-empty and the body is valid JSON, only the selected JSONPath fields
//     (e.g. "$.query", "$.filters.category") are extracted and canonically hashed.
//   - Non-JSON bodies fall back to hashing the raw bytes directly.
func HashRequestBody(body []byte, bodyFields []string) string {
	if len(body) == 0 {
		return ""
	}

	if parsed, ok := decodeStrictJSON(body); ok {
		normalizedFields := NormalizeBodyFields(bodyFields)
		if len(normalizedFields) > 0 {
			selected := make(map[string]any, len(normalizedFields))
			for _, field := range normalizedFields {
				if val, found := lookupJSONPath(parsed, field); found {
					selected[field] = val
				}
			}
			if canonical, err := json.Marshal(selected); err == nil {
				sum := sha256.Sum256(canonical)
				return hex.EncodeToString(sum[:])
			}
		} else {
			if canonical, err := json.Marshal(parsed); err == nil {
				sum := sha256.Sum256(canonical)
				return hex.EncodeToString(sum[:])
			}
		}
	}

	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func decodeStrictJSON(data []byte) (any, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	// Ensure there are no trailing non-whitespace tokens.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return v, true
}

func normalizeJSONPath(path string) string {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")
	return strings.TrimSpace(p)
}

// lookupJSONPath navigates a decoded JSON structure using dot/bracket segments
// such as "query", "filters.category", or "items[0].id" / "items.0.id".
func lookupJSONPath(root any, path string) (any, bool) {
	segments := splitJSONPath(path)
	if len(segments) == 0 {
		return nil, false
	}
	cur := root
	for _, seg := range segments {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func splitJSONPath(path string) []string {
	clean := normalizeJSONPath(path)
	if clean == "" {
		return nil
	}
	// Convert bracket notation like items[0].id into items.0.id.
	clean = strings.ReplaceAll(clean, "[", ".")
	clean = strings.ReplaceAll(clean, "]", "")
	rawParts := strings.Split(clean, ".")
	parts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		part = strings.TrimSpace(part)
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// GenerateCacheKey creates a deterministic cache key scoped by service, rule version,
// purge epoch, HTTP method, path, sorted query params, and declared variance headers.
// Header matching is case-insensitive and sensitive auth headers are always excluded.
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
	return GenerateCacheKeyWithBody(
		serviceID,
		ruleVersion,
		purgeEpoch,
		method,
		path,
		queryParams,
		headers,
		cacheKeyHeaders,
		nil,
		false,
		nil,
	)
}

// GenerateCacheKeyWithBody creates a deterministic cache key scoped by service, rule version,
// purge epoch, HTTP method, path, sorted query params, declared non-sensitive variance headers,
// and (when includeBody is true and reqBody is non-empty) a canonical hash of the request body
// or selected JSONPath body fields.
func GenerateCacheKeyWithBody(
	serviceID string,
	ruleVersion int64,
	purgeEpoch int64,
	method string,
	path string,
	queryParams url.Values,
	headers map[string]string,
	cacheKeyHeaders []string,
	reqBody []byte,
	includeBody bool,
	bodyFields []string,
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

		normalizedKeys := make([]string, 0, len(cacheKeyHeaders))
		seen := make(map[string]struct{}, len(cacheKeyHeaders))
		for _, h := range cacheKeyHeaders {
			lower := strings.ToLower(strings.TrimSpace(h))
			if lower == "" || IsForbiddenCacheKeyHeader(lower) {
				continue
			}
			if _, ok := seen[lower]; ok {
				continue
			}
			seen[lower] = struct{}{}
			normalizedKeys = append(normalizedKeys, lower)
		}
		sort.Strings(normalizedKeys)

		var parts []string
		for _, h := range normalizedKeys {
			if val, ok := lowerHeaders[h]; ok {
				parts = append(parts, h+"="+val)
			}
		}
		sb.WriteString(strings.Join(parts, "&"))
	}

	if includeBody && len(reqBody) > 0 {
		if bodyHash := HashRequestBody(reqBody, bodyFields); bodyHash != "" {
			sb.WriteString("|body:")
			sb.WriteString(bodyHash)
		}
	}

	digest := sha256.Sum256([]byte(sb.String()))
	return fmt.Sprintf("caas:%s:v%d:e%d:%s", serviceID, ruleVersion, purgeEpoch, hex.EncodeToString(digest[:]))
}

// GenerateConcreteKey produces a canonical key for stability tracking of a specific URL + sorted query.
func GenerateConcreteKey(method, path, rawQuery string) string {
	return GenerateConcreteKeyWithContext(method, path, rawQuery, "", nil, nil)
}

// GenerateConcreteKeyWithContext produces a canonical concrete key incorporating optional
// variance headers and canonical request body hash for stability tracking.
func GenerateConcreteKeyWithContext(
	method string,
	path string,
	rawQuery string,
	bodyHash string,
	headers map[string]string,
	varyHeaders []string,
) string {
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

	if len(varyHeaders) > 0 && len(headers) > 0 {
		lowerHeaders := make(map[string]string, len(headers))
		for k, v := range headers {
			lowerHeaders[strings.ToLower(k)] = v
		}
		normalized := make([]string, 0, len(varyHeaders))
		seen := make(map[string]struct{}, len(varyHeaders))
		for _, h := range varyHeaders {
			lower := strings.ToLower(strings.TrimSpace(h))
			if lower == "" || IsForbiddenCacheKeyHeader(lower) {
				continue
			}
			if _, ok := seen[lower]; ok {
				continue
			}
			seen[lower] = struct{}{}
			normalized = append(normalized, lower)
		}
		sort.Strings(normalized)

		var parts []string
		for _, h := range normalized {
			if val, ok := lowerHeaders[h]; ok {
				parts = append(parts, h+"="+val)
			}
		}
		if len(parts) > 0 {
			sb.WriteByte('#')
			sb.WriteString(strings.Join(parts, "&"))
		}
	}

	if bodyHash != "" {
		short := bodyHash
		if len(short) > 16 {
			short = short[:16]
		}
		sb.WriteString("|body:")
		sb.WriteString(short)
	}

	return sb.String()
}
