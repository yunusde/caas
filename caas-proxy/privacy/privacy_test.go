package privacy

import (
	"net/http"
	"strings"
	"testing"
)

func TestAuthFingerprintAndSanitize(t *testing.T) {
	h1 := http.Header{}
	h1.Set("Authorization", "Bearer token-alice")
	h1.Set("X-Tenant-ID", "acme")
	h1.Set("Cookie", "session=secret-cookie")
	h1.Set("X-Api-Key", "api-key-123")
	h1.Set("Proxy-Authorization", "Basic abc")
	h1.Set("Set-Cookie", "sid=xyz")

	h2 := http.Header{}
	h2.Set("Authorization", "Bearer token-bob")

	hCookieOnly := http.Header{}
	hCookieOnly.Add("Cookie", "a=1")
	hCookieOnly.Add("Cookie", "b=2")

	hAPIKeyOnly := http.Header{}
	hAPIKeyOnly.Set("X-Api-Key", "key-secret")

	fp1, ok1 := AuthFingerprint("test-salt", h1)
	fp1Again, _ := AuthFingerprint("test-salt", h1)
	fp1DiffSalt, _ := AuthFingerprint("other-salt", h1)
	fp2, ok2 := AuthFingerprint("test-salt", h2)
	fpCookie, okCookie := AuthFingerprint("test-salt", hCookieOnly)
	fpAPIKey, okAPIKey := AuthFingerprint("test-salt", hAPIKeyOnly)
	fpNone, okNone := AuthFingerprint("test-salt", http.Header{})

	if !ok1 || !ok2 || !okCookie || !okAPIKey || okNone || fpNone != "" {
		t.Fatalf("unexpected auth detection flags")
	}
	if fp1 != fp1Again {
		t.Fatalf("expected deterministic auth fingerprint")
	}
	if fp1 == fp1DiffSalt {
		t.Fatalf("expected different salt to produce different fingerprint")
	}
	if fp1 == fp2 || fpCookie == "" || fpAPIKey == "" {
		t.Fatalf("expected distinct non-empty fingerprints")
	}
	if len(fp1) != 16 || strings.Contains(fp1, "alice") || strings.Contains(fpAPIKey, "secret") {
		t.Fatalf("fingerprint must be 16-char HMAC and never leak raw credentials")
	}

	san := SanitizeHeaders(h1)
	for _, forbidden := range []string{"Authorization", "Cookie", "X-Api-Key", "Proxy-Authorization", "Set-Cookie"} {
		if _, exists := san[forbidden]; exists {
			t.Fatalf("%s header must be stripped", forbidden)
		}
	}
	if san["X-Tenant-Id"] != "acme" {
		t.Fatalf("expected non-sensitive header to remain, got %+v", san)
	}
}

func TestMaskSensitiveJSON(t *testing.T) {
	raw := []byte(`{"username":"alice","password":"super-secret","card":{"cvv":"999"}}`)
	masked := string(MaskSensitiveJSON(raw, []string{"$.password", "$.card.cvv", "$.nonexistent", ""}))
	if strings.Contains(masked, "super-secret") || strings.Contains(masked, "999") {
		t.Fatalf("sensitive values leaked in %s", masked)
	}
	if !strings.Contains(masked, `"username":"alice"`) {
		t.Fatalf("non-sensitive field altered in %s", masked)
	}
	if !strings.Contains(masked, `"sha256:`) {
		t.Fatalf("expected sha256 digest placeholder in %s", masked)
	}

	// Non-JSON body when sensitive paths are configured returns nil (fail closed).
	if got := MaskSensitiveJSON([]byte("password=secret"), []string{"$.password"}); got != nil {
		t.Fatalf("expected nil for non-JSON body with masking paths, got %q", string(got))
	}

	// Empty body or empty paths returns input as-is.
	if got := MaskSensitiveJSON(raw, nil); string(got) != string(raw) {
		t.Fatalf("expected unmodified body when paths empty")
	}
	if got := MaskSensitiveJSON(nil, []string{"$.password"}); len(got) != 0 {
		t.Fatalf("expected empty output for empty body")
	}
}
