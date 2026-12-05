package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"proxy-authorization": true,
	"x-api-key":           true,
	"set-cookie":          true,
}

// AuthFingerprint computes a salted HMAC-SHA256 fingerprint of Authorization/Cookie/X-Api-Key headers
// without ever exposing raw credentials to the Control Plane.
func AuthFingerprint(salt string, h http.Header) (fingerprint string, hasAuth bool) {
	auth := strings.TrimSpace(h.Get("Authorization"))
	cookie := strings.TrimSpace(strings.Join(h.Values("Cookie"), "; "))
	apiKey := strings.TrimSpace(h.Get("X-Api-Key"))
	if auth == "" && cookie == "" && apiKey == "" {
		return "", false
	}

	mac := hmac.New(sha256.New, []byte(salt))
	mac.Write([]byte(auth))
	mac.Write([]byte("|"))
	mac.Write([]byte(cookie))
	if apiKey != "" {
		mac.Write([]byte("|"))
		mac.Write([]byte(apiKey))
	}
	sum := hex.EncodeToString(mac.Sum(nil))
	return sum[:16], true
}

// SanitizeHeaders returns a flattened header map with sensitive auth/cookie headers removed.
func SanitizeHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		if len(v) == 0 {
			continue
		}
		if sensitiveHeaders[strings.ToLower(k)] {
			continue
		}
		out[k] = strings.Join(v, ", ")
	}
	return out
}

// MaskSensitiveJSON replaces configured JSON paths (e.g. "$.password", "$.card.cvv")
// with their SHA-256 hex digest. Returns nil if the body is non-JSON or masking fails.
func MaskSensitiveJSON(body []byte, paths []string) []byte {
	if len(body) == 0 || len(paths) == 0 {
		return body
	}
	if !gjson.ValidBytes(body) {
		return nil
	}

	masked := make([]byte, len(body))
	copy(masked, body)
	for _, path := range paths {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(path), "$."))
		if clean == "" {
			continue
		}
		res := gjson.GetBytes(masked, clean)
		if res.Exists() {
			sum := sha256.Sum256([]byte(res.String()))
			hashStr := hex.EncodeToString(sum[:8])
			updated, err := sjson.SetBytes(masked, clean, "sha256:"+hashStr)
			if err != nil {
				return nil
			}
			masked = updated
		}
	}
	return masked
}
