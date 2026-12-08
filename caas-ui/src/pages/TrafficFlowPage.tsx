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
import { useI18n } from '../context/I18nContext';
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
  const { t } = useI18n();

  if (loading && !overview) {
    return <LoadingPanel label={t('flow.loading')} />;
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
        title={t('flow.pageTitle')}
        subtitle={t('flow.pageSubtitle')}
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
