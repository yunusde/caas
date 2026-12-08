import type { EndpointLookup } from '../App';
import { DEFAULT_CACHE_BENEFITS } from '../api/client';
import type {
  CircuitBreakerEvent,
  EndpointProfile,
  OverviewStats,
  ProxyInfo,
  RuleWithStats,
  ServiceRoute,
} from '../api/types';
import { LiveTrafficFlowCard } from '../components/LiveTrafficFlowCard';
import { LoadingPanel, SectionHeader } from '../components/States';
import type { NavTab } from './OverviewPage';

interface TrafficFlowPageProps {
  overview: OverviewStats | null;
  proxies: ProxyInfo[];
  services: ServiceRoute[];
  endpoints: EndpointProfile[];
  rules: RuleWithStats[];
  rulesetVersion: number;
  breakerEvents: CircuitBreakerEvent[];
  loading: boolean;
  onNavigate: (tab: NavTab) => void;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function TrafficFlowPage({
  overview,
  proxies,
  services,
  endpoints,
  rules,
  rulesetVersion,
  breakerEvents,
  loading,
  onNavigate,
  onInspectEndpoint,
}: TrafficFlowPageProps) {
  if (loading && !overview) {
    return <LoadingPanel label="Loading live traffic flow telemetry…" />;
  }

  const stats: OverviewStats = overview ?? {
    connected_proxies: 0,
    services_count: services.length,
    discovered_endpoints: endpoints.length,
    pending_suggestions: 0,
    shadow_rules_count: 0,
    live_rules_count: 0,
    overall_hit_rate: 0,
    total_cache_hits: 0,
    total_cache_misses: 0,
    avg_shadow_accuracy: 0,
    estimated_saved_req_per_min: 0,
    benefits: DEFAULT_CACHE_BENEFITS,
    recent_breaker_events: [],
  };

  return (
    <div className="space-y-5">
      <SectionHeader
        title="Live Traffic & Control Flow"
        subtitle="Inspect real-time request routing from clients through caas-proxy, L1/L2 cache, upstream APIs, and the Control Plane analyzer — cluster-wide or per endpoint."
      />

      <LiveTrafficFlowCard
        overview={stats}
        proxies={proxies}
        services={services}
        endpoints={endpoints}
        rules={rules}
        rulesetVersion={rulesetVersion}
        breakerEvents={breakerEvents}
        onNavigate={onNavigate}
        onInspectEndpoint={onInspectEndpoint}
      />
    </div>
  );
}
