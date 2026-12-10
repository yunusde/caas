import type {
  AuthSafety,
  CacheBenefits,
  CircuitBreakerEvent,
  CreateRuleRequest,
  CreateServiceRequest,
  EndpointDetailResponse,
  EndpointProfile,
  ErrorResponse,
  HealthResponse,
  ListBreakerEventsResponse,
  ListEndpointsResponse,
  ListProxiesResponse,
  ListRulesResponse,
  ListRulesetHistoryResponse,
  ListServicesResponse,
  ListSuggestionsResponse,
  OverviewStats,
  PauseAllRulesRequest,
  PauseAllRulesResponse,
  ProxyActionResponse,
  ProxyInfo,
  PurgeRuleResponse,
  RollbackRuleRequest,
  RulePhase,
  RuleRuntimeStats,
  RuleWithStats,
  ServiceRoute,
  ShadowSuggestionRequest,
  Suggestion,
  SuggestionStatus,
  UpdateEndpointRequest,
  UpdateProxyRequest,
  UpdateRuleRequest,
} from './types';

export const DEFAULT_CACHE_BENEFITS: CacheBenefits = {
  upstream_requests_avoided: 0,
  total_requests_observed: 0,
  traffic_reduction_pct: 0,
  total_time_saved_ms: 0,
  avg_baseline_latency_ms: 0,
  avg_served_latency_ms: 0,
  latency_reduction_pct: 0,
  avg_proxy_overhead_ms: 0,
  p95_proxy_overhead_ms: 0,
  bandwidth_saved_bytes: 0,
  potential_saved_req_per_min: 0,
  potential_time_saved_ms_per_min: 0,
  potential_suggestions_count: 0,
};

function normalizeRuleStats(stats: RuleRuntimeStats): RuleRuntimeStats {
  return {
    ...stats,
    avg_hit_latency_ms: stats.avg_hit_latency_ms ?? 0,
    avg_miss_latency_ms: stats.avg_miss_latency_ms ?? 0,
    baseline_upstream_ms: stats.baseline_upstream_ms ?? 0,
    requests_saved: stats.requests_saved ?? 0,
    total_time_saved_ms: stats.total_time_saved_ms ?? 0,
    bytes_saved: stats.bytes_saved ?? 0,
  };
}

function normalizeRuleWithStats(item: RuleWithStats): RuleWithStats {
  return {
    ...item,
    stats: normalizeRuleStats(item.stats),
  };
}

// When served from caas-cp or behind Vite/Nginx proxy, leave VITE_API_BASE empty to use same-origin /api/v1.
// When VITE_API_BASE is explicitly provided (e.g. http://localhost:8085), send requests directly there.
const API_BASE = (import.meta.env.VITE_API_BASE ?? '').trim().replace(/\/$/, '');

export class ApiError extends Error {
  status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

function buildUrl(path: string, params?: Record<string, string | undefined>): string {
  const qs = new URLSearchParams();
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== '') {
        qs.set(k, v);
      }
    }
  }
  const query = qs.toString();
  return `${API_BASE}${path}${query ? `?${query}` : ''}`;
}

async function request<T>(path: string, init?: RequestInit, params?: Record<string, string | undefined>): Promise<T> {
  const url = buildUrl(path, params);
  const headers: Record<string, string> = {
    ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
    ...(init?.headers as Record<string, string> | undefined),
  };

  let res: Response;
  try {
    res = await fetch(url, { ...init, headers });
  } catch (err) {
    throw new ApiError(0, err instanceof Error ? `Control Plane unreachable: ${err.message}` : 'Control Plane unreachable');
  }

  if (res.status === 204) {
    return undefined as T;
  }

  const contentType = res.headers.get('content-type') ?? '';
  let payload: unknown = null;
  if (contentType.includes('application/json')) {
    payload = await res.json().catch(() => null);
  } else {
    const text = await res.text().catch(() => '');
    payload = text ? { error: text } : null;
  }

  if (!res.ok) {
    const errMsg =
      payload && typeof payload === 'object' && 'error' in payload && typeof (payload as ErrorResponse).error === 'string'
        ? (payload as ErrorResponse).error
        : `HTTP ${res.status} ${res.statusText}`;
    throw new ApiError(res.status, errMsg);
  }

  return payload as T;
}

export const api = {
  getHealth(): Promise<HealthResponse> {
    return request<HealthResponse>('/api/v1/health');
  },

  async getOverview(): Promise<OverviewStats> {
    const data = await request<OverviewStats>('/api/v1/overview');
    return {
      ...data,
      benefits: {
        ...DEFAULT_CACHE_BENEFITS,
        ...(data.benefits ?? {}),
      },
      recent_breaker_events: data.recent_breaker_events ?? [],
    };
  },

  async getProxies(): Promise<ListProxiesResponse> {
    const data = await request<ListProxiesResponse>('/api/v1/proxies');
    return {
      latest_ruleset_version: data.latest_ruleset_version ?? 0,
      proxies: (data.proxies ?? []).map((p) => ({
        ...p,
        service_ids: p.service_ids ?? [],
        routes: p.routes ?? [],
        ignored_response_headers: p.ignored_response_headers ?? [],
        observed_response_headers: p.observed_response_headers ?? [],
      })),
    };
  },

  updateProxy(id: string, body: UpdateProxyRequest): Promise<ProxyInfo> {
    return request<ProxyInfo>(`/api/v1/proxies/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    });
  },

  flushProxyCache(id: string): Promise<ProxyActionResponse> {
    return request<ProxyActionResponse>(`/api/v1/proxies/${encodeURIComponent(id)}/flush`, {
      method: 'POST',
    });
  },

  resyncProxy(id: string): Promise<ProxyActionResponse> {
    return request<ProxyActionResponse>(`/api/v1/proxies/${encodeURIComponent(id)}/resync`, {
      method: 'POST',
    });
  },

  removeProxy(id: string): Promise<void> {
    return request<void>(`/api/v1/proxies/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  async getServices(): Promise<ServiceRoute[]> {
    const data = await request<ListServicesResponse>('/api/v1/services');
    return data.services ?? [];
  },

  createService(body: CreateServiceRequest): Promise<ServiceRoute> {
    return request<ServiceRoute>('/api/v1/services', {
      method: 'POST',
      body: JSON.stringify(body),
    });
  },

  deleteService(serviceId: string): Promise<void> {
    return request<void>(`/api/v1/services/${encodeURIComponent(serviceId)}`, {
      method: 'DELETE',
    });
  },

  async getEndpoints(filters?: { service_id?: string; auth_safety?: AuthSafety | '' }): Promise<EndpointProfile[]> {
    const data = await request<ListEndpointsResponse>('/api/v1/endpoints', undefined, {
      service_id: filters?.service_id,
      auth_safety: filters?.auth_safety || undefined,
    });
    return (data.endpoints ?? []).map((ep) => ({
      ...ep,
      sample_paths: ep.sample_paths ?? [],
    }));
  },

  async getEndpointDetail(id: string): Promise<EndpointDetailResponse> {
    const data = await request<EndpointDetailResponse>(`/api/v1/endpoints/${encodeURIComponent(id)}`);
    return {
      ...data,
      endpoint: {
        ...data.endpoint,
        sample_paths: data.endpoint.sample_paths ?? [],
        ignored_response_headers: data.endpoint.ignored_response_headers ?? [],
        suggested_ignored_response_headers: data.endpoint.suggested_ignored_response_headers ?? [],
      },
      rule: data.rule ? normalizeRuleWithStats(data.rule) : data.rule,
      stability_samples: data.stability_samples ?? [],
      status_code_counts: data.status_code_counts ?? {},
      ttl_simulations: data.ttl_simulations ?? [],
      concrete_keys: data.concrete_keys ?? [],
      recent_events: data.recent_events ?? [],
      breaker_events: data.breaker_events ?? [],
      observed_response_headers: data.observed_response_headers ?? [],
    };
  },

  updateEndpoint(id: string, body: UpdateEndpointRequest): Promise<EndpointProfile> {
    return request<EndpointProfile>(`/api/v1/endpoints/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    });
  },

  async getSuggestions(filters?: { status?: SuggestionStatus | ''; service_id?: string }): Promise<Suggestion[]> {
    const data = await request<ListSuggestionsResponse>('/api/v1/suggestions', undefined, {
      status: filters?.status || undefined,
      service_id: filters?.service_id,
    });
    return data.suggestions ?? [];
  },

  shadowSuggestion(id: string, body?: ShadowSuggestionRequest): Promise<RuleWithStats> {
    return request<RuleWithStats>(`/api/v1/suggestions/${encodeURIComponent(id)}/shadow`, {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    });
  },

  dismissSuggestion(id: string): Promise<Suggestion> {
    return request<Suggestion>(`/api/v1/suggestions/${encodeURIComponent(id)}/dismiss`, {
      method: 'POST',
    });
  },

  adviseSuggestion(id: string): Promise<Suggestion> {
    return request<Suggestion>(`/api/v1/suggestions/${encodeURIComponent(id)}/advise`, {
      method: 'POST',
    });
  },

  async getRules(filters?: { phase?: RulePhase | ''; service_id?: string }): Promise<ListRulesResponse> {
    const data = await request<ListRulesResponse>('/api/v1/rules', undefined, {
      phase: filters?.phase || undefined,
      service_id: filters?.service_id,
    });
    return {
      ruleset_version: data.ruleset_version ?? 0,
      rules: (data.rules ?? []).map(normalizeRuleWithStats),
    };
  },

  createRule(body: CreateRuleRequest): Promise<RuleWithStats> {
    return request<RuleWithStats>('/api/v1/rules', {
      method: 'POST',
      body: JSON.stringify(body),
    });
  },

  updateRule(id: string, body: UpdateRuleRequest): Promise<RuleWithStats> {
    return request<RuleWithStats>(`/api/v1/rules/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    });
  },

  deleteRule(id: string): Promise<void> {
    return request<void>(`/api/v1/rules/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  promoteRule(id: string): Promise<RuleWithStats> {
    return request<RuleWithStats>(`/api/v1/rules/${encodeURIComponent(id)}/promote`, {
      method: 'POST',
    });
  },

  rollbackRule(id: string, body?: RollbackRuleRequest): Promise<RuleWithStats> {
    return request<RuleWithStats>(`/api/v1/rules/${encodeURIComponent(id)}/rollback`, {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    });
  },

  purgeRule(id: string): Promise<PurgeRuleResponse> {
    return request<PurgeRuleResponse>(`/api/v1/rules/${encodeURIComponent(id)}/purge`, {
      method: 'POST',
    });
  },

  pauseAllRules(payload: PauseAllRulesRequest = {}): Promise<PauseAllRulesResponse> {
    return request<PauseAllRulesResponse>('/api/v1/rules/pause-all', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async getBreakerEvents(): Promise<CircuitBreakerEvent[]> {
    const data = await request<ListBreakerEventsResponse>('/api/v1/circuit-breaker/events');
    return data.events ?? [];
  },

  dismissBreakerEvent(id: string): Promise<void> {
    return request<void>(`/api/v1/circuit-breaker/events/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  dismissAllBreakerEvents(): Promise<void> {
    return request<void>('/api/v1/circuit-breaker/events', {
      method: 'DELETE',
    });
  },

  async getRulesetHistory(filters?: {
    limit?: number;
    service_id?: string;
    rule_id?: string;
  }): Promise<ListRulesetHistoryResponse> {
    const data = await request<ListRulesetHistoryResponse>(
      buildUrl('/api/v1/ruleset/history', {
        limit: filters?.limit ? String(filters.limit) : undefined,
        service_id: filters?.service_id,
        rule_id: filters?.rule_id,
      }),
    );
    return {
      current_ruleset_version: data.current_ruleset_version ?? 0,
      entries: data.entries ?? [],
    };
  },
};
