import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  ArrowRight,
  Clock,
  Cpu,
  FlaskConical,
  Gauge,
  HardDriveDownload,
  Loader2,
  Radio,
  Server,
  ShieldAlert,
  Sparkles,
  Timer,
  TrendingDown,
  X,
  Zap,
} from 'lucide-react';
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Legend,
  Pie,
  PieChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import type { EndpointLookup } from '../App';
import { api, DEFAULT_CACHE_BENEFITS } from '../api/client';
import type { CircuitBreakerEvent, EndpointProfile, OverviewStats, ProxyInfo, RuleWithStats } from '../api/types';
import { AuthSafetyBadge, MethodBadge, ServiceBadge } from '../components/Badges';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import { useTheme } from '../context/ThemeContext';
import { useToast } from '../context/ToastContext';
import {
  describeStatusReason,
  formatBytes,
  formatDuration,
  formatLatency,
  formatNumber,
  formatRatePct,
  formatRelativeTime,
  formatTimeSaved,
} from '../utils/format';
import { buildProxyLookup, groupItemsByProxy, UNASSIGNED_PROXY_ID } from '../utils/proxyGrouping';

export type NavTab = 'overview' | 'flow' | 'suggestions' | 'shadow' | 'live' | 'endpoints' | 'proxies' | 'history';

export interface OverviewTrendPoint {
  time: string;
  hitRatePct: number;
  hits: number;
  misses: number;
  savedReqMin: number;
}

interface OverviewPageProps {
  overview: OverviewStats | null;
  rules: RuleWithStats[];
  endpoints: EndpointProfile[];
  proxies: ProxyInfo[];
  breakerEvents: CircuitBreakerEvent[];
  trendHistory: OverviewTrendPoint[];
  loading: boolean;
  focusAlertsToken?: number;
  onRefresh: () => Promise<void>;
  onNavigate: (tab: NavTab) => void;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function OverviewPage({
  overview,
  rules,
  endpoints,
  proxies,
  breakerEvents,
  trendHistory,
  loading,
  focusAlertsToken = 0,
  onRefresh,
  onNavigate,
  onInspectEndpoint,
}: OverviewPageProps) {
  const { isDark } = useTheme();
  const { t } = useI18n();
  const { notify } = useToast();
  const [chartMode, setChartMode] = useState<'trend' | 'rules'>('trend');
  const [breakerTab, setBreakerTab] = useState<'active' | 'history'>('active');
  const [dismissingId, setDismissingId] = useState<string | null>(null);
  const [dismissingAll, setDismissingAll] = useState(false);
  const [highlightAlerts, setHighlightAlerts] = useState(false);
  const alertsSectionRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!focusAlertsToken) return;
    setBreakerTab('active');
    setHighlightAlerts(true);
    const raf = window.requestAnimationFrame(() => {
      alertsSectionRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    });
    const timer = window.setTimeout(() => setHighlightAlerts(false), 1800);
    return () => {
      window.cancelAnimationFrame(raf);
      window.clearTimeout(timer);
    };
  }, [focusAlertsToken]);

  const handleDismissAlert = async (ev: CircuitBreakerEvent) => {
    setDismissingId(ev.id);
    try {
      await api.dismissBreakerEvent(ev.id);
      notify('info', t('overview.breaker.toastDismissed'), `${ev.service_id} ${ev.route_template}`);
      await onRefresh();
    } catch (err) {
      notify('error', t('overview.breaker.toastDismissFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setDismissingId(null);
    }
  };

  const handleDismissAllAlerts = async () => {
    setDismissingAll(true);
    try {
      await api.dismissAllBreakerEvents();
      notify('info', t('overview.breaker.toastDismissAll'));
      await onRefresh();
    } catch (err) {
      notify('error', t('overview.breaker.toastDismissAllFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setDismissingAll(false);
    }
  };

  const gridColor = isDark ? '#1e293b' : '#e2e8f0';
  const axisStroke = isDark ? '#334155' : '#cbd5e1';
  const tickColor = isDark ? '#94a3b8' : '#64748b';
  const tooltipStyle = isDark
    ? {
        backgroundColor: '#0b1120',
        borderColor: '#334155',
        borderRadius: '0.5rem',
        fontSize: '11px',
        color: '#f1f5f9',
      }
    : {
        backgroundColor: '#ffffff',
        borderColor: '#cbd5e1',
        borderRadius: '0.5rem',
        fontSize: '11px',
        color: '#0f172a',
        boxShadow: '0 10px 15px -3px rgb(15 23 42 / 0.1)',
      };

  const ruleById = useMemo(() => {
    const map = new Map<string, RuleWithStats>();
    for (const r of rules) map.set(r.rule.rule_id, r);
    return map;
  }, [rules]);

  const mergedBreakerEvents = useMemo(() => {
    const map = new Map<string, CircuitBreakerEvent>();
    for (const ev of breakerEvents) map.set(ev.id, ev);
    for (const ev of overview?.recent_breaker_events ?? []) map.set(ev.id, ev);
    return Array.from(map.values()).sort(
      (a, b) => new Date(b.timestamp).getTime() - new Date(a.timestamp).getTime(),
    );
  }, [breakerEvents, overview]);

  // Active alerts: latest circuit-breaker event for rules still sitting demoted in shadow/paused.
  const activeBreakerEvents = useMemo(() => {
    const seenRules = new Set<string>();
    const active: CircuitBreakerEvent[] = [];
    for (const ev of mergedBreakerEvents) {
      if (seenRules.has(ev.rule_id)) continue;
      const current = ruleById.get(ev.rule_id);
      if (current && current.rule.phase !== 'live' && Boolean(current.rule.status_reason)) {
        seenRules.add(ev.rule_id);
        active.push(ev);
      }
    }
    return active;
  }, [mergedBreakerEvents, ruleById]);

  const activeEventIds = useMemo(() => new Set(activeBreakerEvents.map((e) => e.id)), [activeBreakerEvents]);
  const displayedBreakerEvents = breakerTab === 'active' ? activeBreakerEvents : mergedBreakerEvents;

  const ruleHitsData = useMemo(() => {
    return rules
      .map((r) => ({
        name:
          (r.rule.route_template || r.rule.path_pattern).length > 24
            ? `${(r.rule.route_template || r.rule.path_pattern).slice(0, 24)}…`
            : r.rule.route_template || r.rule.path_pattern,
        fullRoute: `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`,
        hitL1: r.stats.hit_l1,
        hitL2: r.stats.hit_l2,
        miss: r.stats.miss,
        stale: r.stats.stale,
      }))
      .sort((a, b) => b.hitL1 + b.hitL2 + b.miss - (a.hitL1 + a.hitL2 + a.miss))
      .slice(0, 8);
  }, [rules]);

  const phaseBreakdown = useMemo(() => {
    const live = overview?.live_rules_count ?? rules.filter((r) => r.rule.phase === 'live').length;
    const shadow = overview?.shadow_rules_count ?? rules.filter((r) => r.rule.phase === 'shadow').length;
    const paused = rules.filter((r) => r.rule.phase === 'paused').length;
    const pending = overview?.pending_suggestions ?? 0;
    const blocked = endpoints.filter(
      (e) =>
        !e.hidden &&
        (Boolean(e.block_reason) ||
          e.auth_safety === 'personalized_private' ||
          e.auth_safety === 'explicit_no_cache'),
    ).length;

    return [
      { name: t('overview.lifecycle.liveRules'), value: live, color: '#10b981' },
      { name: t('overview.lifecycle.shadowRules'), value: shadow, color: '#6366f1' },
      { name: t('overview.lifecycle.pendingSuggestions'), value: pending, color: '#0ea5e9' },
      { name: t('overview.lifecycle.proxyRules'), value: paused, color: '#64748b' },
      { name: t('overview.lifecycle.blockedEndpoints'), value: blocked, color: '#f43f5e' },
    ].filter((d) => d.value > 0);
  }, [overview, rules, endpoints, t]);

  if (loading && !overview) {
    return <LoadingPanel label={t('overview.loading')} />;
  }

  const stats = overview ?? {
    connected_proxies: 0,
    services_count: 0,
    discovered_endpoints: 0,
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

  const benefits = stats.benefits ?? DEFAULT_CACHE_BENEFITS;
  const hasBaselineLatency = benefits.avg_baseline_latency_ms > 0;
  const latencySavedPerReq = Math.max(0, benefits.avg_baseline_latency_ms - benefits.avg_served_latency_ms);
  const totalRequests = stats.total_cache_hits + stats.total_cache_misses;

  return (
    <div className="space-y-6">
      <SectionHeader
        title={t('overview.title')}
        subtitle={t('overview.subtitle')}
      />

      {/* Cache Impact & Benefits */}
      <section className="rounded-2xl border border-emerald-200/80 bg-gradient-to-br from-emerald-50/75 via-white to-sky-50/65 p-5 shadow-sm shadow-emerald-900/5 dark:border-emerald-500/25 dark:from-emerald-950/25 dark:via-surface-900/95 dark:to-sky-950/25 dark:shadow-lg dark:shadow-black/20">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-emerald-200 bg-emerald-100/80 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
              <TrendingDown className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                {t('overview.impact.title')}
              </h2>
              <p className="text-[11px] text-slate-600 dark:text-slate-400">
                {t('overview.impact.subtitle')}
              </p>
            </div>
          </div>
          <span
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 font-mono text-[11px] font-semibold ${
              benefits.upstream_requests_avoided > 0
                ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                : 'border-slate-200 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-300'
            }`}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                benefits.upstream_requests_avoided > 0 ? 'bg-emerald-500 dark:bg-emerald-400' : 'bg-slate-400 dark:bg-slate-500'
              }`}
            />
            {benefits.upstream_requests_avoided > 0 ? t('overview.impact.activeOffload') : t('overview.impact.awaitingHits')}
          </span>
        </div>

        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">
          {/* 1. Upstream Traffic Reduced */}
          <div className="flex flex-col justify-between rounded-xl border border-slate-200/90 bg-white/95 p-4 shadow-sm shadow-slate-900/5 dark:border-slate-800/90 dark:bg-surface-900/90 dark:shadow-none">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
                {t('overview.impact.trafficReduced')}
              </span>
              <span
                className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold ${
                  benefits.traffic_reduction_pct > 0
                    ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                    : 'border-slate-200 bg-slate-100 text-slate-500 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                }`}
              >
                -{benefits.traffic_reduction_pct.toFixed(1)}%
              </span>
            </div>
            <div className="mt-3 flex items-baseline gap-1.5">
              <span className="font-mono text-2xl font-bold tracking-tight text-emerald-700 dark:text-emerald-300">
                {formatNumber(benefits.upstream_requests_avoided)}
              </span>
              <span className="text-xs font-medium text-slate-500 dark:text-slate-400">
                {t('overview.impact.callsAvoided')}
              </span>
            </div>
            <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
              {t('overview.impact.ofTotalObserved', { count: formatNumber(benefits.total_requests_observed) })}
            </p>
          </div>

          {/* 2. Total Time Saved */}
          <div className="flex flex-col justify-between rounded-xl border border-slate-200/90 bg-white/95 p-4 shadow-sm shadow-slate-900/5 dark:border-slate-800/90 dark:bg-surface-900/90 dark:shadow-none">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
                {t('overview.impact.totalTimeSaved')}
              </span>
              <div className="flex h-7 w-7 items-center justify-center rounded-lg border border-sky-200 bg-sky-50 text-sky-600 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-400">
                <Clock className="h-3.5 w-3.5" />
              </div>
            </div>
            <div className="mt-3 flex items-baseline gap-1.5">
              <span className="font-mono text-2xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
                {formatTimeSaved(benefits.total_time_saved_ms)}
              </span>
            </div>
            <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
              {t('overview.impact.waitTimeEliminated', { pct: `-${benefits.latency_reduction_pct.toFixed(1)}%` })}
            </p>
          </div>

          {/* 3. Avg Latency (Before -> After) */}
          <div className="flex flex-col justify-between rounded-xl border border-slate-200/90 bg-white/95 p-4 shadow-sm shadow-slate-900/5 dark:border-slate-800/90 dark:bg-surface-900/90 dark:shadow-none">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
                {t('overview.impact.avgLatency')}
              </span>
              {hasBaselineLatency && benefits.latency_reduction_pct > 0 ? (
                <span className="rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 font-mono text-[10px] font-semibold text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
                  -{benefits.latency_reduction_pct.toFixed(1)}%
                </span>
              ) : (
                <div className="flex h-7 w-7 items-center justify-center rounded-lg border border-indigo-200 bg-indigo-50 text-indigo-600 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-indigo-400">
                  <Timer className="h-3.5 w-3.5" />
                </div>
              )}
            </div>
            <div className="mt-3 flex flex-wrap items-center gap-1.5 font-mono text-lg font-bold tracking-tight">
              {hasBaselineLatency ? (
                <>
                  <span className="text-slate-500 dark:text-slate-400">
                    {formatLatency(benefits.avg_baseline_latency_ms)}
                  </span>
                  <ArrowRight className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                  <span className="text-emerald-600 dark:text-emerald-300">
                    {formatLatency(benefits.avg_served_latency_ms)}
                  </span>
                </>
              ) : (
                <span className="text-slate-400 dark:text-slate-500">— → —</span>
              )}
            </div>
            <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
              {hasBaselineLatency
                ? t('overview.impact.baselineVsServedFaster', { latency: formatLatency(latencySavedPerReq) })
                : t('overview.impact.baselineVsServedDefault')}
            </p>
          </div>

          {/* 4. Upstream Bandwidth Saved */}
          <div className="flex flex-col justify-between rounded-xl border border-slate-200/90 bg-white/95 p-4 shadow-sm shadow-slate-900/5 dark:border-slate-800/90 dark:bg-surface-900/90 dark:shadow-none">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
                {t('overview.impact.bandwidthSaved')}
              </span>
              <div className="flex h-7 w-7 items-center justify-center rounded-lg border border-cyan-200 bg-cyan-50 text-cyan-600 dark:border-cyan-500/30 dark:bg-cyan-500/10 dark:text-cyan-400">
                <HardDriveDownload className="h-3.5 w-3.5" />
              </div>
            </div>
            <div className="mt-3 flex items-baseline gap-1.5">
              <span className="font-mono text-2xl font-bold tracking-tight text-cyan-700 dark:text-cyan-300">
                {formatBytes(benefits.bandwidth_saved_bytes)}
              </span>
            </div>
            <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
              {t('overview.impact.bandwidthDesc')}
            </p>
          </div>

          {/* 5. Proxy Layer Cost (Overhead) */}
          <div className="flex flex-col justify-between rounded-xl border border-slate-200/90 bg-white/95 p-4 shadow-sm shadow-slate-900/5 dark:border-slate-800/90 dark:bg-surface-900/90 dark:shadow-none">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
                {t('overview.impact.proxyOverhead')}
              </span>
              <div className="flex h-7 w-7 items-center justify-center rounded-lg border border-amber-200 bg-amber-50 text-amber-600 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-400">
                <Gauge className="h-3.5 w-3.5" />
              </div>
            </div>
            <div className="mt-3 flex items-baseline gap-1.5">
              <span className="font-mono text-2xl font-bold tracking-tight text-amber-700 dark:text-amber-300">
                {benefits.avg_proxy_overhead_ms > 0 ? formatLatency(benefits.avg_proxy_overhead_ms) : '—'}
              </span>
              {benefits.avg_proxy_overhead_ms > 0 && (
                <span className="text-xs font-medium text-slate-500 dark:text-slate-400">p50</span>
              )}
            </div>
            <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
              {benefits.avg_proxy_overhead_ms > 0 ? (
                <>
                  p95{' '}
                  <span className="font-mono font-semibold text-slate-700 dark:text-slate-300">
                    {formatLatency(benefits.p95_proxy_overhead_ms)}
                  </span>
                  {hasBaselineLatency && benefits.avg_baseline_latency_ms > 0
                    ? t('overview.impact.ofUpstream', {
                        pct: ((benefits.avg_proxy_overhead_ms / benefits.avg_baseline_latency_ms) * 100).toFixed(2),
                      })
                    : t('overview.impact.addedInFront')}
                </>
              ) : (
                t('overview.impact.addedLatencyDefault')
              )}
            </p>
          </div>
        </div>

        {/* Untapped Cache Potential Callout */}
        {benefits.potential_suggestions_count > 0 && (stats.pending_suggestions > 0 || stats.shadow_rules_count > 0) && (
          <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-sky-200/90 bg-sky-50/90 px-4 py-3 dark:border-sky-500/30 dark:bg-sky-950/35">
            <div className="flex min-w-0 items-start gap-2.5 sm:items-center">
              <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-sky-200 bg-white text-sky-600 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
                <Sparkles className="h-3.5 w-3.5" />
              </div>
              <div className="text-xs text-slate-700 dark:text-slate-200">
                <span className="mr-2 inline-flex rounded border border-sky-200 bg-white px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase tracking-wide text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
                  {t('overview.potential.badge')}
                </span>
                <span>
                  {t('overview.potential.sentence', {
                    count: benefits.potential_suggestions_count,
                    kind:
                      stats.pending_suggestions > 0 && stats.shadow_rules_count > 0
                        ? t(
                            benefits.potential_suggestions_count === 1
                              ? 'overview.potential.pendingAndShadowSingle'
                              : 'overview.potential.pendingAndShadowPlural',
                          )
                        : stats.pending_suggestions > 0
                          ? t(
                              benefits.potential_suggestions_count === 1
                                ? 'overview.potential.pendingSingle'
                                : 'overview.potential.pendingPlural',
                            )
                          : t(
                              benefits.potential_suggestions_count === 1
                                ? 'overview.potential.shadowSingle'
                                : 'overview.potential.shadowPlural',
                            ),
                    rpm: benefits.potential_saved_req_per_min.toFixed(1),
                    time: formatTimeSaved(benefits.potential_time_saved_ms_per_min),
                  })}
                </span>
              </div>
            </div>
            {stats.pending_suggestions > 0 ? (
              <button
                type="button"
                onClick={() => onNavigate('suggestions')}
                className="btn-primary shrink-0 !py-1.5 text-[11px]"
              >
                {t('overview.potential.reviewSuggestions')}
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            ) : (
              <button
                type="button"
                onClick={() => onNavigate('shadow')}
                className="btn-primary shrink-0 !py-1.5 text-[11px]"
              >
                {t('overview.potential.reviewShadow')}
                <ArrowRight className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        )}
      </section>

      {/* Primary KPI Grid */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <KpiCard
          label={t('overview.kpi.hitRate')}
          value={formatRatePct(stats.overall_hit_rate)}
          subtext={t('overview.kpi.hitsMisses', {
            hits: formatNumber(stats.total_cache_hits),
            misses: formatNumber(stats.total_cache_misses),
          })}
          icon={Zap}
          accent="emerald"
          onClick={() => onNavigate('live')}
        />
        <KpiCard
          label={t('overview.kpi.shadowAccuracy')}
          value={formatRatePct(stats.avg_shadow_accuracy)}
          subtext={t(
            stats.shadow_rules_count === 1 ? 'overview.kpi.activeShadowSingle' : 'overview.kpi.activeShadowPlural',
            { count: stats.shadow_rules_count },
          )}
          icon={FlaskConical}
          accent="indigo"
          onClick={() => onNavigate('shadow')}
        />
        <KpiCard
          label={t('overview.kpi.savedUpstream')}
          value={`${stats.estimated_saved_req_per_min.toFixed(1)}`}
          unit={t('overview.kpi.reqPerMin')}
          subtext={
            totalRequests > 0
              ? t('overview.kpi.evaluatedRequests', { count: formatNumber(totalRequests) })
              : t('overview.kpi.awaitingLiveHits')
          }
          icon={Gauge}
          accent="sky"
          onClick={() => onNavigate('live')}
        />
        <KpiCard
          label={t('overview.kpi.connectedProxies')}
          value={String(stats.connected_proxies)}
          subtext={t('overview.kpi.servicesEndpoints', {
            services: stats.services_count,
            endpoints: stats.discovered_endpoints,
          })}
          icon={Server}
          accent="cyan"
          onClick={() => onNavigate('proxies')}
        />
      </div>

      {/* Pipeline Status Bar */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <PipelinePill
          label={t('overview.pipeline.liveRules')}
          count={stats.live_rules_count}
          color="emerald"
          icon={Radio}
          onClick={() => onNavigate('live')}
        />
        <PipelinePill
          label={t('overview.pipeline.shadowValidation')}
          count={stats.shadow_rules_count}
          color="indigo"
          icon={FlaskConical}
          onClick={() => onNavigate('shadow')}
        />
        <PipelinePill
          label={t('overview.pipeline.pendingSuggestions')}
          count={stats.pending_suggestions}
          color="sky"
          icon={Sparkles}
          onClick={() => onNavigate('suggestions')}
        />
        <PipelinePill
          label={t('overview.pipeline.activeBreakers')}
          count={activeBreakerEvents.length}
          color={activeBreakerEvents.length > 0 ? 'rose' : 'slate'}
          icon={ShieldAlert}
          onClick={() => onNavigate('shadow')}
        />
      </div>

      {/* Charts Row */}
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
        {/* Hit vs Miss Chart */}
        <div className="card p-5 xl:col-span-2">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                {chartMode === 'trend' ? t('overview.chart.liveHitsVsMisses') : t('overview.chart.perRuleDistribution')}
              </h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                {chartMode === 'trend' ? t('overview.chart.trendSubtitle') : t('overview.chart.rulesSubtitle')}
              </p>
            </div>
            <div className="inline-flex rounded-lg border border-slate-200 bg-surface-850 p-0.5 text-[11px] dark:border-slate-800 dark:bg-surface-950">
              <button
                type="button"
                onClick={() => setChartMode('trend')}
                className={`rounded-md px-2.5 py-1 font-medium transition ${
                  chartMode === 'trend'
                    ? 'bg-white text-sky-700 shadow-sm dark:bg-slate-800 dark:text-sky-300 dark:shadow-none'
                    : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                }`}
              >
                {t('overview.chart.liveTrend')}
              </button>
              <button
                type="button"
                onClick={() => setChartMode('rules')}
                className={`rounded-md px-2.5 py-1 font-medium transition ${
                  chartMode === 'rules'
                    ? 'bg-white text-sky-700 shadow-sm dark:bg-slate-800 dark:text-sky-300 dark:shadow-none'
                    : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                }`}
              >
                {t('overview.chart.byRule')}
              </button>
            </div>
          </div>

          <div className="h-64 w-full">
            {chartMode === 'trend' ? (
              trendHistory.length < 2 ? (
                <div className="flex h-full flex-col items-center justify-center gap-2 text-center text-xs text-slate-500">
                  <Activity className="h-5 w-5 text-slate-400 dark:text-slate-600" />
                  <p>{t('overview.chart.collecting')}</p>
                </div>
              ) : (
                <ResponsiveContainer width="100%" height="100%">
                  <AreaChart data={trendHistory} margin={{ top: 8, right: 12, left: -10, bottom: 0 }}>
                    <defs>
                      <linearGradient id="hitsGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#10b981" stopOpacity={0.35} />
                        <stop offset="95%" stopColor="#10b981" stopOpacity={0.02} />
                      </linearGradient>
                      <linearGradient id="missGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#f59e0b" stopOpacity={0.3} />
                        <stop offset="95%" stopColor="#f59e0b" stopOpacity={0.02} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                    <XAxis dataKey="time" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                    <YAxis tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                    <Tooltip contentStyle={tooltipStyle} />
                    <Legend wrapperStyle={{ fontSize: '11px' }} />
                    <Area
                      type="monotone"
                      dataKey="hits"
                      name={t('overview.chart.cacheHits')}
                      stroke="#10b981"
                      strokeWidth={2}
                      fill="url(#hitsGrad)"
                    />
                    <Area
                      type="monotone"
                      dataKey="misses"
                      name={t('overview.chart.cacheMisses')}
                      stroke="#f59e0b"
                      strokeWidth={2}
                      fill="url(#missGrad)"
                    />
                  </AreaChart>
                </ResponsiveContainer>
              )
            ) : ruleHitsData.length === 0 ? (
              <div className="flex h-full flex-col items-center justify-center gap-2 text-center text-xs text-slate-500">
                <Cpu className="h-5 w-5 text-slate-400 dark:text-slate-600" />
                <p>{t('overview.chart.noActiveRules')}</p>
              </div>
            ) : (
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={ruleHitsData} margin={{ top: 8, right: 12, left: -10, bottom: 0 }}>
                  <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                  <XAxis dataKey="name" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                  <YAxis tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                  <Tooltip contentStyle={tooltipStyle} />
                  <Legend wrapperStyle={{ fontSize: '11px' }} />
                  <Bar dataKey="hitL1" name={t('overview.chart.l1Hits')} stackId="a" fill="#10b981" radius={[0, 0, 0, 0]} />
                  <Bar dataKey="hitL2" name={t('overview.chart.l2Hits')} stackId="a" fill="#06b6d4" />
                  <Bar dataKey="miss" name={t('overview.chart.misses')} stackId="a" fill="#f59e0b" />
                  <Bar dataKey="stale" name={t('overview.chart.staleIfError')} stackId="a" fill="#a855f7" radius={[4, 4, 0, 0]} />
                </BarChart>
              </ResponsiveContainer>
            )}
          </div>
        </div>

        {/* Rule Lifecycle Breakdown */}
        <div className="card p-5">
          <div className="mb-3">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('overview.lifecycle.title')}</h2>
            <p className="text-[11px] text-slate-500 dark:text-slate-400">{t('overview.lifecycle.subtitle')}</p>
          </div>

          {phaseBreakdown.length === 0 ? (
            <div className="flex h-64 flex-col items-center justify-center gap-2 text-center text-xs text-slate-500">
              <Sparkles className="h-5 w-5 text-slate-400 dark:text-slate-600" />
              <p>{t('overview.lifecycle.empty')}</p>
            </div>
          ) : (
            <div className="flex h-64 flex-col justify-between">
              <div className="h-44 w-full">
                <ResponsiveContainer width="100%" height="100%">
                  <PieChart>
                    <Pie
                      data={phaseBreakdown}
                      dataKey="value"
                      nameKey="name"
                      cx="50%"
                      cy="50%"
                      innerRadius={44}
                      outerRadius={68}
                      paddingAngle={3}
                    >
                      {phaseBreakdown.map((entry) => (
                        <Cell key={entry.name} fill={entry.color} stroke="transparent" />
                      ))}
                    </Pie>
                    <Tooltip contentStyle={tooltipStyle} />
                  </PieChart>
                </ResponsiveContainer>
              </div>
              <div className="grid grid-cols-2 gap-x-3 gap-y-1.5 text-[11px]">
                {phaseBreakdown.map((item) => (
                  <div key={item.name} className="flex items-center justify-between gap-2">
                    <span className="flex items-center gap-1.5 truncate text-slate-600 dark:text-slate-300">
                      <span
                        className="h-2 w-2 shrink-0 rounded-full"
                        style={{ backgroundColor: item.color }}
                      />
                      <span className="truncate">{item.name}</span>
                    </span>
                    <span className="font-mono font-semibold text-slate-900 dark:text-slate-100">{item.value}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Circuit Breaker Alerts Feed */}
      <div
        id="circuit-breaker-alerts"
        ref={alertsSectionRef}
        className={`card overflow-hidden transition-shadow duration-300 ${
          highlightAlerts ? 'ring-2 ring-rose-500/70 shadow-lg shadow-rose-500/15' : ''
        }`}
      >
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-surface-850/70 px-5 py-3.5 dark:border-slate-800/90 dark:bg-surface-850/60">
          <div className="flex items-center gap-2.5">
            <div
              className={`flex h-7 w-7 items-center justify-center rounded-lg border ${
                activeBreakerEvents.length > 0
                  ? 'border-rose-200 bg-rose-50 text-rose-600 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-400'
                  : 'border-emerald-200 bg-emerald-50 text-emerald-600 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-400'
              }`}
            >
              <AlertOctagon className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('overview.breaker.title')}</h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                {t('overview.breaker.subtitle')}
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            {mergedBreakerEvents.length > 0 && (
              <div className="inline-flex rounded-lg border border-slate-200 bg-surface-850 p-0.5 text-[11px] dark:border-slate-800 dark:bg-surface-950">
                <button
                  type="button"
                  onClick={() => setBreakerTab('active')}
                  className={`rounded-md px-2.5 py-1 font-medium transition ${
                    breakerTab === 'active'
                      ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100 dark:shadow-none'
                      : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                  }`}
                >
                  {t('overview.breaker.tabActive', { count: activeBreakerEvents.length })}
                </button>
                <button
                  type="button"
                  onClick={() => setBreakerTab('history')}
                  className={`rounded-md px-2.5 py-1 font-medium transition ${
                    breakerTab === 'history'
                      ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100 dark:shadow-none'
                      : 'text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                  }`}
                >
                  {t('overview.breaker.tabHistory', { count: mergedBreakerEvents.length })}
                </button>
              </div>
            )}
            {activeBreakerEvents.length > 0 && (
              <span className="rounded-full border border-rose-200 bg-rose-50 px-2.5 py-0.5 font-mono text-[11px] font-semibold text-rose-700 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-300">
                {t('overview.breaker.activeBadge', { count: activeBreakerEvents.length })}
              </span>
            )}
            {mergedBreakerEvents.length > 0 && (
              <button
                type="button"
                disabled={dismissingAll || dismissingId !== null}
                onClick={() => void handleDismissAllAlerts()}
                className="btn-ghost !py-1 text-[11px] text-slate-500 hover:text-rose-600 dark:text-slate-400 dark:hover:text-rose-300"
                title={t('overview.breaker.dismissAllTitle')}
              >
                {dismissingAll ? <Loader2 className="h-3 w-3 animate-spin" /> : <X className="h-3 w-3" />}
                {t('overview.breaker.dismissAll')}
              </button>
            )}
          </div>
        </div>

        {displayedBreakerEvents.length === 0 ? (
          <div className="px-5 py-8 text-center">
            <p className="text-xs font-medium text-emerald-700 dark:text-emerald-300">
              {t('overview.breaker.allGoodTitle')}
            </p>
            <p className="mt-1 text-[11px] text-slate-500">
              {t('overview.breaker.allGoodDesc')}
            </p>
            {mergedBreakerEvents.length > 0 && breakerTab === 'active' && (
              <button
                type="button"
                onClick={() => setBreakerTab('history')}
                className="mt-3 text-[11px] font-medium text-sky-600 underline-offset-2 hover:underline dark:text-sky-400"
              >
                {t(
                  mergedBreakerEvents.length === 1
                    ? 'overview.breaker.viewPastSingle'
                    : 'overview.breaker.viewPastPlural',
                  { count: mergedBreakerEvents.length },
                )}
              </button>
            )}
          </div>
        ) : (
          <div className="divide-y divide-slate-200 dark:divide-slate-800/80">
            {displayedBreakerEvents.slice(0, 10).map((ev) => {
              const isActive = activeEventIds.has(ev.id);
              const currentRule = ruleById.get(ev.rule_id)?.rule;
              const isNowLive = currentRule?.phase === 'live';

              return (
                <div
                  key={ev.id}
                  className={`flex flex-wrap items-center justify-between gap-4 px-5 py-3.5 transition ${
                    isActive
                      ? 'bg-rose-50/50 hover:bg-rose-50 dark:bg-rose-950/10 dark:hover:bg-rose-950/20'
                      : 'hover:bg-slate-50 dark:hover:bg-slate-800/30'
                  }`}
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <ServiceBadge serviceId={ev.service_id} />
                      <button
                        type="button"
                        onClick={() =>
                          onInspectEndpoint({
                            serviceId: ev.service_id,
                            routeTemplate: ev.route_template,
                          })
                        }
                        className="font-mono text-xs font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                        title={t('overview.breaker.inspectDetails')}
                      >
                        {ev.route_template}
                      </button>
                      <span
                        className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase ${
                          isActive
                            ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300'
                            : 'border-slate-200 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                        }`}
                      >
                        {ev.from_phase}
                        <ArrowRight className="h-2.5 w-2.5" />
                        {ev.to_phase}
                      </span>
                      {!isActive && (
                        <span className="inline-flex items-center rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[10px] font-semibold text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
                          {isNowLive ? t('overview.breaker.resolvedNowLive') : t('overview.breaker.resolved')}
                        </span>
                      )}
                    </div>
                    <p className="text-xs text-slate-700 dark:text-slate-300">
                      {describeStatusReason(
                        ev.reason,
                        {
                          driftRate: ev.drift_rate,
                          maxDriftRate: currentRule?.max_drift_rate,
                          sampleCount: ev.sample_count,
                        },
                        t,
                      ).detail}
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] text-slate-500 dark:text-slate-400">
                      {formatRelativeTime(ev.timestamp, t)}
                    </span>
                    <button
                      type="button"
                      onClick={() => onNavigate(isNowLive ? 'live' : 'shadow')}
                      className="btn-secondary !py-1 text-[11px]"
                    >
                      {isNowLive ? t('overview.breaker.viewInLive') : t('overview.breaker.inspectInShadow')}
                    </button>
                    <button
                      type="button"
                      disabled={dismissingId === ev.id || dismissingAll}
                      onClick={() => void handleDismissAlert(ev)}
                      className="btn-ghost !px-2 !py-1 text-[11px] text-slate-500 hover:text-rose-600 dark:text-slate-400 dark:hover:text-rose-300"
                      title={t('overview.breaker.dismissThis')}
                      aria-label={t('overview.breaker.dismissAria', { route: ev.route_template })}
                    >
                      {dismissingId === ev.id ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <X className="h-3.5 w-3.5" />
                      )}
                      {t('common.dismiss')}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Top Observed Endpoints Quick-Inspect (Grouped by Proxy) */}
      {(() => {
        const visibleEndpoints = endpoints
          .filter((ep) => !ep.hidden)
          .sort((a, b) => b.total_requests - a.total_requests);
        if (visibleEndpoints.length === 0) return null;
        const proxyLookup = buildProxyLookup(proxies, visibleEndpoints);
        const endpointGroups = groupItemsByProxy(visibleEndpoints, proxyLookup, (ep) => ({
          serviceId: ep.service_id,
          proxyIds: ep.proxy_ids,
          endpointId: ep.id,
          weight: ep.total_requests,
        }));
        return (
        <div className="card overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-surface-850/70 px-5 py-3.5 dark:border-slate-800/90 dark:bg-surface-850/60">
            <div>
              <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('overview.endpoints.title')}</h2>
              <p className="text-[11px] text-slate-500 dark:text-slate-400">
                {t('overview.endpoints.subtitle')}
              </p>
            </div>
            <button
              type="button"
              onClick={() => onNavigate('endpoints')}
              className="btn-secondary !py-1 text-[11px]"
            >
              {t('overview.endpoints.viewAll', { count: visibleEndpoints.length })}
            </button>
          </div>
          <div className="divide-y divide-slate-200 dark:divide-slate-800/80">
            {endpointGroups.map((group) => {
              const isUnassigned = group.id === UNASSIGNED_PROXY_ID;
              const isOnline = group.proxy?.status === 'online';
              return (
                <div key={group.id}>
                  <div className="flex flex-wrap items-center justify-between gap-2 bg-slate-50/90 px-5 py-2 dark:bg-surface-850/90">
                    <div className="flex flex-wrap items-center gap-2">
                      <Server className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
                      <span className="font-mono text-[11px] font-semibold text-slate-800 dark:text-slate-200">
                        {isUnassigned ? t('endpoints.group.unassigned') : group.id}
                      </span>
                      {!isUnassigned && group.proxy && (
                        <span
                          className={`inline-flex items-center gap-1 rounded-full border px-1.5 py-0.5 text-[10px] font-semibold ${
                            isOnline
                              ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                              : 'border-slate-300 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                          }`}
                        >
                          <span className={`h-1.5 w-1.5 rounded-full ${isOnline ? 'bg-emerald-500' : 'bg-slate-400'}`} />
                          {isOnline ? t('endpoints.group.online') : t('endpoints.group.offline')}
                        </span>
                      )}
                      {group.proxy?.default_upstream && (
                        <span className="hidden font-mono text-[10px] text-slate-500 sm:inline dark:text-slate-400">
                          → {group.proxy.default_upstream}
                        </span>
                      )}
                    </div>
                    <span className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                      {t('endpoints.group.endpointCount', { count: group.items.length })}
                    </span>
                  </div>
                  <div className="divide-y divide-slate-200 dark:divide-slate-800/80">
                    {group.items.slice(0, 5).map((ep) => (
                      <div
                        key={`${group.id}:${ep.id}`}
                        onClick={() => onInspectEndpoint({ endpointId: ep.id })}
                        className="flex cursor-pointer flex-wrap items-center justify-between gap-3 px-5 py-3 transition hover:bg-slate-50 dark:hover:bg-slate-800/40"
                      >
                        <div className="flex min-w-0 flex-wrap items-center gap-2">
                          <MethodBadge method={ep.method} />
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              onInspectEndpoint({ endpointId: ep.id });
                            }}
                            className="truncate font-mono text-xs font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                          >
                            {ep.route_template}
                          </button>
                          <ServiceBadge serviceId={ep.service_id} />
                          <AuthSafetyBadge safety={ep.auth_safety} note={ep.auth_safety_note} compact />
                        </div>
                        <div className="flex items-center gap-4 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                          <span>{t('overview.endpoints.reqs', { count: formatNumber(ep.total_requests) })}</span>
                          <span className="hidden sm:inline">p50 {formatDuration(ep.stability_p50_seconds)}</span>
                          <span className="hidden md:inline">{formatLatency(ep.latency_p95_ms)} p95</span>
                          <span className="font-sans font-medium text-sky-600 dark:text-sky-400">
                            {t('overview.endpoints.details')}
                          </span>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
        );
      })()}

      {/* Quick Empty Onboarding hint */}
      {stats.discovered_endpoints === 0 && (
        <EmptyState
          title={t('overview.empty.title')}
          description={t('overview.empty.desc')}
          icon={Activity}
        />
      )}
    </div>
  );
}

function KpiCard({
  label,
  value,
  unit,
  subtext,
  icon: Icon,
  accent,
  onClick,
}: {
  label: string;
  value: string;
  unit?: string;
  subtext: string;
  icon: typeof Zap;
  accent: 'emerald' | 'indigo' | 'sky' | 'cyan';
  onClick?: () => void;
}) {
  const accentMap = {
    emerald: 'border-emerald-200 bg-emerald-50 text-emerald-600 dark:border-emerald-500/25 dark:bg-emerald-500/10 dark:text-emerald-400',
    indigo: 'border-indigo-200 bg-indigo-50 text-indigo-600 dark:border-indigo-500/25 dark:bg-indigo-500/10 dark:text-indigo-400',
    sky: 'border-sky-200 bg-sky-50 text-sky-600 dark:border-sky-500/25 dark:bg-sky-500/10 dark:text-sky-400',
    cyan: 'border-cyan-200 bg-cyan-50 text-cyan-600 dark:border-cyan-500/25 dark:bg-cyan-500/10 dark:text-cyan-400',
  };

  return (
    <button
      type="button"
      onClick={onClick}
      className="card group flex flex-col justify-between p-4 text-left transition hover:border-slate-300 hover:bg-surface-850/60 dark:hover:border-slate-700 dark:hover:bg-surface-850/90"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-slate-500 dark:text-slate-400">{label}</span>
        <div className={`flex h-8 w-8 items-center justify-center rounded-lg border ${accentMap[accent]}`}>
          <Icon className="h-4 w-4" />
        </div>
      </div>
      <div className="mt-3 flex items-baseline gap-1.5">
        <span className="font-mono text-2xl font-bold tracking-tight text-slate-900 dark:text-slate-100">{value}</span>
        {unit && <span className="text-xs font-medium text-slate-500 dark:text-slate-400">{unit}</span>}
      </div>
      <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">{subtext}</p>
    </button>
  );
}

function PipelinePill({
  label,
  count,
  color,
  icon: Icon,
  onClick,
}: {
  label: string;
  count: number;
  color: 'emerald' | 'indigo' | 'sky' | 'rose' | 'slate';
  icon: typeof Radio;
  onClick: () => void;
}) {
  const dot = {
    emerald: 'text-emerald-600 dark:text-emerald-400',
    indigo: 'text-indigo-600 dark:text-indigo-400',
    sky: 'text-sky-600 dark:text-sky-400',
    rose: 'text-rose-600 dark:text-rose-400',
    slate: 'text-slate-500 dark:text-slate-400',
  }[color];

  return (
    <button
      type="button"
      onClick={onClick}
      className="card-muted flex items-center justify-between px-4 py-3 text-left transition hover:border-slate-300 hover:bg-surface-800/60 dark:hover:border-slate-700 dark:hover:bg-surface-800/70"
    >
      <div className="flex items-center gap-2.5">
        <Icon className={`h-4 w-4 ${dot}`} />
        <span className="text-xs font-medium text-slate-700 dark:text-slate-300">{label}</span>
      </div>
      <span className="font-mono text-sm font-bold text-slate-900 dark:text-slate-100">{count}</span>
    </button>
  );
}
