package normalize

import (
	"regexp"
	"strings"
	"sync"
)

var (
	reNumeric = regexp.MustCompile(`^\d+$`)
	reUUID    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	reHexID   = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	reISODate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reParam   = regexp.MustCompile(`^\{[^/]+\}$`)
)

// Normalizer turns concrete HTTP paths (e.g. /products/4821) into route templates
// (e.g. /products/{id}) using explicit overrides, deterministic token classifiers,
// and adaptive cardinality collapsing.
type Normalizer struct {
	mu                   sync.RWMutex
	cardinalityThreshold int
	overrides            map[string][]overrideTemplate // serviceID -> compiled templates
	observedSegments     map[string]map[string]struct{} // "service|parentPrefix" -> distinct literals
	collapsedPrefixes    map[string]bool                // "service|parentPrefix" -> collapsed to {param}
}

type overrideTemplate struct {
	raw      string
	segments []string
}

// NewNormalizer creates a Normalizer with an optional cardinality threshold (default 25).
func NewNormalizer(cardinalityThreshold int) *Normalizer {
	if cardinalityThreshold <= 0 {
		cardinalityThreshold = 25
	}
	return &Normalizer{
		cardinalityThreshold: cardinalityThreshold,
		overrides:            make(map[string][]overrideTemplate),
		observedSegments:     make(map[string]map[string]struct{}),
		collapsedPrefixes:    make(map[string]bool),
	}
}

// RegisterOverride registers an explicit route template (e.g. /api/v1/users/{user_id}/orders)
// for a service. Explicit overrides take precedence over heuristics.
func (n *Normalizer) RegisterOverride(serviceID, template string) {
	cleaned := cleanPath(template)
	segs := splitSegments(cleaned)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.overrides[serviceID] = append(n.overrides[serviceID], overrideTemplate{
		raw:      cleaned,
		segments: segs,
	})
}

// Normalize maps a concrete path to its normalized route template.
func (n *Normalizer) Normalize(serviceID, rawPath string) string {
	path := cleanPath(rawPath)
	if path == "/" {
		return "/"
	}
	segs := splitSegments(path)

	// 1. Check explicit overrides.
	n.mu.RLock()
	for _, ov := range n.overrides[serviceID] {
		if matchOverride(ov.segments, segs) {
			n.mu.RUnlock()
			return ov.raw
		}
	}
	n.mu.RUnlock()

	// 2. Deterministic classification + adaptive cardinality collapsing.
	out := make([]string, len(segs))
	var parentBuilder strings.Builder
	for i, seg := range segs {
		if placeholder, ok := classifySegment(seg); ok {
			out[i] = placeholder
		} else {
			prefixKey := serviceID + "|" + parentBuilder.String()
			out[i] = n.classifyOrCollapse(prefixKey, seg)
		}
		parentBuilder.WriteByte('/')
		parentBuilder.WriteString(out[i])
	}

	return "/" + strings.Join(out, "/")
}

func (n *Normalizer) classifyOrCollapse(prefixKey, seg string) string {
	n.mu.RLock()
	if n.collapsedPrefixes[prefixKey] {
		n.mu.RUnlock()
		return "{param}"
	}
	n.mu.RUnlock()

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.collapsedPrefixes[prefixKey] {
		return "{param}"
	}

	seen, ok := n.observedSegments[prefixKey]
	if !ok {
		seen = make(map[string]struct{})
		n.observedSegments[prefixKey] = seen
	}
	seen[seg] = struct{}{}
	if len(seen) > n.cardinalityThreshold {
		n.collapsedPrefixes[prefixKey] = true
		delete(n.observedSegments, prefixKey)
		return "{param}"
	}
	return seg
}

func classifySegment(seg string) (string, bool) {
	switch {
	case reNumeric.MatchString(seg):
		return "{id}", true
	case reUUID.MatchString(seg):
		return "{uuid}", true
	case reISODate.MatchString(seg):
		return "{date}", true
	case reHexID.MatchString(seg):
		return "{hex}", true
	default:
		return "", false
	}
}

// TemplateToPathPattern converts a normalized route template like "/catalog/products/{id}"
// into a cache rule path_pattern. Static templates stay exact; parameterized templates become ~regex.
func TemplateToPathPattern(template string) string {
	cleaned := cleanPath(template)
	if !strings.Contains(cleaned, "{") {
		return cleaned
	}
	segs := splitSegments(cleaned)
	var sb strings.Builder
	sb.WriteString("~^")
	for _, seg := range segs {
		sb.WriteByte('/')
		if reParam.MatchString(seg) {
			sb.WriteString("[^/]+")
		} else {
			sb.WriteString(regexp.QuoteMeta(seg))
		}
	}
	sb.WriteByte('$')
	return sb.String()
}

func matchOverride(tplSegs, pathSegs []string) bool {
	if len(tplSegs) != len(pathSegs) {
		return false
	}
	for i := range tplSegs {
		if reParam.MatchString(tplSegs[i]) {
			continue
		}
		if tplSegs[i] != pathSegs[i] {
			return false
		}
	}
	return true
}

func cleanPath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

func splitSegments(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}
