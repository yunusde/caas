package rules

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"

	"caas-shared/schemas"
)

type patternKind int

const (
	patternExact patternKind = iota
	patternWildcard
	patternRegex
)

type compiledPattern struct {
	serviceID string
	method    string
	raw       string
	kind      patternKind
	prefix    string
	re        *regexp.Regexp
}

type compiledRule struct {
	pat  compiledPattern
	rule schemas.CacheRule
}

type compiledEndpointPolicy struct {
	pat    compiledPattern
	policy schemas.EndpointHeaderPolicy
}

// RuleSnapshot is an immutable, precompiled set of exclusions, cache rules, and endpoint header policies.
type RuleSnapshot struct {
	exclusions       []compiledPattern
	staticRules      []compiledRule
	dynamicRules     []compiledRule
	endpointPolicies []compiledEndpointPolicy
}

// MatchResult describes the outcome of matching an incoming request.
type MatchResult struct {
	Excluded bool
	Matched  bool
	Rule     schemas.CacheRule
}

// Matcher performs lock-free concurrent matching via atomic snapshot swaps.
type Matcher struct {
	exclusions       []schemas.ExclusionRule
	staticRules      []schemas.CacheRule
	dynamicRules     []schemas.CacheRule
	endpointPolicies []schemas.EndpointHeaderPolicy
	snapshot         atomic.Pointer[RuleSnapshot]
}

// NewMatcher initializes a Matcher with exclusions and optional static rules.
func NewMatcher(exclusions []schemas.ExclusionRule, staticRules []schemas.CacheRule) (*Matcher, error) {
	m := &Matcher{
		exclusions:  append([]schemas.ExclusionRule(nil), exclusions...),
		staticRules: append([]schemas.CacheRule(nil), staticRules...),
	}
	if err := m.rebuild(); err != nil {
		return nil, err
	}
	return m, nil
}

// ValidatePattern checks whether a path_pattern compiles cleanly (including ~ regexes).
func ValidatePattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("path_pattern cannot be empty")
	}
	if strings.HasPrefix(pattern, "~") {
		if _, err := regexp.Compile(pattern[1:]); err != nil {
			return fmt.Errorf("invalid regex pattern %q: %w", pattern, err)
		}
	}
	return nil
}

// UpdateDynamicRules atomically swaps the dynamic ruleset while preserving exclusions and static rules.
func (m *Matcher) UpdateDynamicRules(dynamic []schemas.CacheRule) error {
	m.dynamicRules = append([]schemas.CacheRule(nil), dynamic...)
	return m.rebuild()
}

// UpdateEndpointPolicies atomically swaps per-endpoint header policies while preserving rules.
func (m *Matcher) UpdateEndpointPolicies(policies []schemas.EndpointHeaderPolicy) error {
	m.endpointPolicies = append([]schemas.EndpointHeaderPolicy(nil), policies...)
	return m.rebuild()
}

// MatchEndpointIgnoredHeaders returns the configured ignored response headers for the best-matching endpoint policy.
func (m *Matcher) MatchEndpointIgnoredHeaders(serviceID, method, path string) []string {
	snap := m.snapshot.Load()
	if snap == nil || len(snap.endpointPolicies) == 0 {
		return nil
	}
	upperMethod := strings.ToUpper(method)
	for _, item := range snap.endpointPolicies {
		if item.pat.matches(serviceID, upperMethod, path) {
			return append([]string(nil), item.policy.IgnoredResponseHeaders...)
		}
	}
	return nil
}

// Rules returns a copy of all active (static + dynamic) rules in the current snapshot.
func (m *Matcher) Rules() []schemas.CacheRule {
	snap := m.snapshot.Load()
	if snap == nil {
		return nil
	}
	out := make([]schemas.CacheRule, 0, len(snap.staticRules)+len(snap.dynamicRules))
	for _, r := range snap.staticRules {
		out = append(out, r.rule)
	}
	for _, r := range snap.dynamicRules {
		out = append(out, r.rule)
	}
	return out
}

// Match evaluates exclusions first, then static rules, then dynamic rules.
// Within each rule layer: exact > longest wildcard prefix > regex.
func (m *Matcher) Match(serviceID, method, path string) MatchResult {
	snap := m.snapshot.Load()
	if snap == nil {
		return MatchResult{}
	}
	upperMethod := strings.ToUpper(method)

	for _, ex := range snap.exclusions {
		if ex.matches(serviceID, upperMethod, path) {
			return MatchResult{Excluded: true}
		}
	}

	if rule, ok := matchRuleList(snap.staticRules, serviceID, upperMethod, path); ok {
		return MatchResult{Matched: true, Rule: rule}
	}

	if rule, ok := matchRuleList(snap.dynamicRules, serviceID, upperMethod, path); ok {
		return MatchResult{Matched: true, Rule: rule}
	}

	return MatchResult{}
}

func (m *Matcher) rebuild() error {
	snap := &RuleSnapshot{
		exclusions:       make([]compiledPattern, 0, len(m.exclusions)),
		staticRules:      make([]compiledRule, 0, len(m.staticRules)),
		dynamicRules:     make([]compiledRule, 0, len(m.dynamicRules)),
		endpointPolicies: make([]compiledEndpointPolicy, 0, len(m.endpointPolicies)),
	}

	for _, ex := range m.exclusions {
		cp, err := compilePattern(ex.ServiceID, ex.Method, ex.PathPattern)
		if err != nil {
			return fmt.Errorf("compile exclusion %q: %w", ex.PathPattern, err)
		}
		snap.exclusions = append(snap.exclusions, cp)
	}

	for _, r := range m.staticRules {
		if r.Phase == schemas.PhasePaused {
			continue
		}
		cp, err := compilePattern(r.ServiceID, r.Method, r.PathPattern)
		if err != nil {
			return fmt.Errorf("compile static rule %q: %w", r.PathPattern, err)
		}
		snap.staticRules = append(snap.staticRules, compiledRule{pat: cp, rule: r})
	}

	for _, r := range m.dynamicRules {
		if r.Phase == schemas.PhasePaused {
			continue
		}
		cp, err := compilePattern(r.ServiceID, r.Method, r.PathPattern)
		if err != nil {
			return fmt.Errorf("compile dynamic rule %q: %w", r.PathPattern, err)
		}
		snap.dynamicRules = append(snap.dynamicRules, compiledRule{pat: cp, rule: r})
	}

	for _, p := range m.endpointPolicies {
		if len(p.IgnoredResponseHeaders) == 0 {
			continue
		}
		cp, err := compilePattern(p.ServiceID, p.Method, p.PathPattern)
		if err != nil {
			continue
		}
		snap.endpointPolicies = append(snap.endpointPolicies, compiledEndpointPolicy{pat: cp, policy: p})
	}

	sortCompiledRules(snap.staticRules)
	sortCompiledRules(snap.dynamicRules)
	sortCompiledEndpointPolicies(snap.endpointPolicies)
	m.snapshot.Store(snap)
	return nil
}

func compilePattern(serviceID, method, pattern string) (compiledPattern, error) {
	if err := ValidatePattern(pattern); err != nil {
		return compiledPattern{}, err
	}
	cp := compiledPattern{
		serviceID: serviceID,
		method:    strings.ToUpper(strings.TrimSpace(method)),
		raw:       pattern,
	}
	if cp.method == "" {
		cp.method = "*"
	}

	switch {
	case strings.HasPrefix(pattern, "~"):
		re, err := regexp.Compile(pattern[1:])
		if err != nil {
			return compiledPattern{}, err
		}
		cp.kind = patternRegex
		cp.re = re
	case strings.HasSuffix(pattern, "*"):
		cp.kind = patternWildcard
		cp.prefix = strings.TrimSuffix(pattern, "*")
	default:
		cp.kind = patternExact
	}
	return cp, nil
}

func (p compiledPattern) matches(serviceID, upperMethod, path string) bool {
	if p.serviceID != "" && p.serviceID != "*" && p.serviceID != serviceID {
		return false
	}
	if p.method != "*" && p.method != upperMethod {
		return false
	}
	switch p.kind {
	case patternExact:
		return path == p.raw
	case patternWildcard:
		return strings.HasPrefix(path, p.prefix)
	case patternRegex:
		return p.re.MatchString(path)
	default:
		return false
	}
}

func sortCompiledRules(list []compiledRule) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].pat.kind != list[j].pat.kind {
			return list[i].pat.kind < list[j].pat.kind
		}
		if list[i].pat.kind == patternWildcard {
			return len(list[i].pat.prefix) > len(list[j].pat.prefix)
		}
		return false
	})
}

func sortCompiledEndpointPolicies(list []compiledEndpointPolicy) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].pat.kind != list[j].pat.kind {
			return list[i].pat.kind < list[j].pat.kind
		}
		if list[i].pat.kind == patternWildcard {
			return len(list[i].pat.prefix) > len(list[j].pat.prefix)
		}
		return false
	})
}

func matchRuleList(list []compiledRule, serviceID, upperMethod, path string) (schemas.CacheRule, bool) {
	for _, item := range list {
		if item.pat.matches(serviceID, upperMethod, path) {
			return item.rule, true
		}
	}
	return schemas.CacheRule{}, false
}
