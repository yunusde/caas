package router

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"

	"caas-shared/schemas"
)

type compiledRoute struct {
	serviceID   string
	target      *url.URL
	host        string
	pathPrefix  string
	stripPrefix bool
}

type routeSnapshot struct {
	routes          []compiledRoute
	defaultService  string
	defaultUpstream *url.URL
}

// ResolvedTarget is the matched upstream target for a request.
type ResolvedTarget struct {
	ServiceID   string
	Target      *url.URL
	ForwardPath string
}

// Router resolves incoming HTTP requests to upstream services in either
// sidecar mode (default upstream) or gateway mode (host / path-prefix routes).
type Router struct {
	defaultService  string
	defaultUpstream *url.URL
	staticRoutes    []schemas.ServiceRoute
	snapshot        atomic.Pointer[routeSnapshot]
}

func NewRouter(defaultService, defaultUpstream string, staticRoutes []schemas.ServiceRoute) (*Router, error) {
	r := &Router{
		defaultService: defaultService,
		staticRoutes:   append([]schemas.ServiceRoute(nil), staticRoutes...),
	}
	if defaultUpstream != "" {
		u, err := parseUpstreamURL(defaultUpstream)
		if err != nil {
			return nil, fmt.Errorf("parse default_upstream %q: %w", defaultUpstream, err)
		}
		r.defaultUpstream = u
	}
	if err := r.UpdateDynamicRoutes(nil); err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateDynamicRoutes merges CP-managed routes with static routes (dynamic routes override static routes with the same service_id).
func (r *Router) UpdateDynamicRoutes(dynamic []schemas.ServiceRoute) error {
	merged := make([]schemas.ServiceRoute, 0, len(r.staticRoutes)+len(dynamic))
	seen := make(map[string]bool)
	for _, s := range dynamic {
		if s.Upstream == "" || s.ServiceID == "" {
			continue
		}
		merged = append(merged, s)
		seen[s.ServiceID] = true
	}
	for _, s := range r.staticRoutes {
		if !seen[s.ServiceID] {
			merged = append(merged, s)
		}
	}

	compiled := make([]compiledRoute, 0, len(merged))
	for _, s := range merged {
		u, err := parseUpstreamURL(s.Upstream)
		if err != nil {
			return fmt.Errorf("parse upstream for service %q: %w", s.ServiceID, err)
		}
		compiled = append(compiled, compiledRoute{
			serviceID:   s.ServiceID,
			target:      u,
			host:        strings.ToLower(strings.TrimSpace(s.Host)),
			pathPrefix:  s.PathPrefix,
			stripPrefix: s.StripPrefix,
		})
	}

	// Sort: host+prefix first, then longest path prefix.
	sort.SliceStable(compiled, func(i, j int) bool {
		hi := compiled[i].host != ""
		hj := compiled[j].host != ""
		if hi != hj {
			return hi
		}
		return len(compiled[i].pathPrefix) > len(compiled[j].pathPrefix)
	})

	r.snapshot.Store(&routeSnapshot{
		routes:          compiled,
		defaultService:  r.defaultService,
		defaultUpstream: r.defaultUpstream,
	})
	return nil
}

// ServiceIDs returns all service IDs currently routed by this proxy.
func (r *Router) ServiceIDs() []string {
	snap := r.snapshot.Load()
	if snap == nil {
		return nil
	}
	seen := make(map[string]bool)
	var ids []string
	for _, rt := range snap.routes {
		if !seen[rt.serviceID] {
			seen[rt.serviceID] = true
			ids = append(ids, rt.serviceID)
		}
	}
	if snap.defaultService != "" && !seen[snap.defaultService] {
		ids = append(ids, snap.defaultService)
	}
	return ids
}

// Routes returns the active upstream service routes currently loaded in this proxy.
func (r *Router) Routes() []schemas.ServiceRoute {
	snap := r.snapshot.Load()
	if snap == nil {
		return nil
	}
	out := make([]schemas.ServiceRoute, 0, len(snap.routes))
	for _, rt := range snap.routes {
		upstream := ""
		if rt.target != nil {
			upstream = rt.target.String()
		}
		out = append(out, schemas.ServiceRoute{
			ServiceID:   rt.serviceID,
			Upstream:    upstream,
			Host:        rt.host,
			PathPrefix:  rt.pathPrefix,
			StripPrefix: rt.stripPrefix,
		})
	}
	return out
}

// DefaultRoute returns the fallback default service ID and upstream URL, if configured.
func (r *Router) DefaultRoute() (string, string) {
	snap := r.snapshot.Load()
	if snap == nil || snap.defaultUpstream == nil {
		return "", ""
	}
	return snap.defaultService, snap.defaultUpstream.String()
}

// Resolve selects the target service and forward path for req.
func (r *Router) Resolve(req *http.Request) (ResolvedTarget, bool) {
	snap := r.snapshot.Load()
	if snap == nil {
		return ResolvedTarget{}, false
	}

	reqHost := strings.ToLower(stripPort(req.Host))
	reqPath := req.URL.Path

	for _, rt := range snap.routes {
		if rt.host != "" && strings.ToLower(stripPort(rt.host)) != reqHost {
			continue
		}
		if rt.pathPrefix != "" && !matchPathPrefix(reqPath, rt.pathPrefix) {
			continue
		}
		forwardPath := reqPath
		if rt.stripPrefix && rt.pathPrefix != "" && rt.pathPrefix != "/" {
			forwardPath = strings.TrimPrefix(reqPath, strings.TrimSuffix(rt.pathPrefix, "/"))
			if forwardPath == "" {
				forwardPath = "/"
			} else if !strings.HasPrefix(forwardPath, "/") {
				forwardPath = "/" + forwardPath
			}
		}
		return ResolvedTarget{
			ServiceID:   rt.serviceID,
			Target:      rt.target,
			ForwardPath: forwardPath,
		}, true
	}

	if snap.defaultUpstream != nil {
		return ResolvedTarget{
			ServiceID:   snap.defaultService,
			Target:      snap.defaultUpstream,
			ForwardPath: reqPath,
		}, true
	}

	return ResolvedTarget{}, false
}

func stripPort(hostport string) string {
	if idx := strings.LastIndex(hostport, ":"); idx != -1 && !strings.Contains(hostport[idx:], "]") {
		return hostport[:idx]
	}
	return hostport
}

func matchPathPrefix(reqPath, prefix string) bool {
	if prefix == "" || prefix == "/" {
		return true
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(reqPath, prefix)
	}
	return reqPath == prefix || strings.HasPrefix(reqPath, prefix+"/")
}

func parseUpstreamURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("upstream address cannot be empty")
	}
	if !strings.Contains(trimmed, "://") && strings.Contains(trimmed, ":") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("upstream must be a valid host:port or http(s):// URL")
	}
	return u, nil
}
