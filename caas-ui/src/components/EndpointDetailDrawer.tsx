import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  AlertTriangle,
  ArrowRight,
  Bot,
  Clock,
  Eraser,
  Eye,
  EyeOff,
  FlaskConical,
  Hash,
  KeyRound,
  Layers,
  ListTree,
  Loader2,
  PauseCircle,
  RefreshCw,
  Rocket,
  Route,
  Save,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Terminal,
  TrendingDown,
  X,
} from 'lucide-react';
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  ComposedChart,
  Legend,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { api } from '../api/client';
import type { EndpointDetailResponse } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { useTheme } from '../context/ThemeContext';
import { useToast } from '../context/ToastContext';
import {
  describeStatusReason,
  formatBytes,
  formatClockTime,
  formatDuration,
  formatLatency,
  formatNumber,
  formatPctValue,
  formatRatePct,
  formatRelativeTime,
  formatTimeSaved,
} from '../utils/format';
import { evaluateShadowReadiness, useShadowReadinessConfig } from '../utils/shadowReadiness';
import {
  AuthSafetyBadge,
  BlockReasonBadge,
  ConfidenceBadge,
  MethodBadge,
  PhaseBadge,
  ServiceBadge,
  SuggestionStatusBadge,
} from './Badges';
import {
  ObservedResponseHeadersPicker,
  mergeHeadersIntoRaw,
  parseHeaderList,
  toggleHeaderInRaw,
} from './ObservedResponseHeadersPicker';

type DrawerTab = 'overview' | 'keys' | 'events';

interface EndpointDetailDrawerProps {
  endpointId: string | null;
  onClose: () => void;
  onActionComplete?: () => void;
}

export function EndpointDetailDrawer({
  endpointId,
  onClose,
  onActionComplete,
}: EndpointDetailDrawerProps) {
  const { isDark } = useTheme();
  const { t } = useI18n();
  const { notify } = useToast();
  const [detail, setDetail] = useState<EndpointDetailResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [tab, setTab] = useState<DrawerTab>('overview');
  const [ignoredHeadersInput, setIgnoredHeadersInput] = useState('');
  const { config: readinessConfig } = useShadowReadinessConfig();

  const loadDetail = useCallback(async (id: string, silent = false) => {
    if (silent) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError(null);
    try {
      const data = await api.getEndpointDetail(id);
      setDetail(data);
      setIgnoredHeadersInput((data.endpoint.ignored_response_headers ?? []).join(', '));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('drawer.errLoad'));
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [t]);

  useEffect(() => {
    if (!endpointId) {
      setDetail(null);
      setTab('overview');
      return;
    }
    setTab('overview');
    void loadDetail(endpointId, false);
  }, [endpointId, loadDetail]);

  // Close drawer on Escape
  useEffect(() => {
    if (!endpointId) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [endpointId, onClose]);

  const ep = detail?.endpoint;
  const suggestion = detail?.suggestion;
  const ruleWithStats = detail?.rule;
  const samples = detail?.stability_samples ?? [];
  const statusCounts = detail?.status_code_counts ?? {};
  const authDiag = detail?.auth_diagnostics ?? null;
  const ttlSims = detail?.ttl_simulations ?? [];
  const concreteKeys = detail?.concrete_keys ?? [];
  const recentEvents = detail?.recent_events ?? [];
  const breakerEvents = detail?.breaker_events ?? [];
  const observedResponseHeaders = detail?.observed_response_headers ?? [];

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

  const chartData = useMemo(
    () =>
      samples.slice(-24).map((s, idx) => ({
        idx: `#${idx + 1}`,
        time: formatClockTime(s.observed_at),
        stableSeconds: Number(s.stable_seconds.toFixed(1)),
        hitCount: s.hit_count,
        hashChanged: s.hash_changed,
        concreteKey: s.concrete_key,
      })),
    [samples],
  );

  const ttlChartData = useMemo(
    () =>
      ttlSims.map((pt) => ({
        ttlLabel: formatDuration(pt.ttl_seconds),
        ttlSeconds: pt.ttl_seconds,
        hitRatePct: Number((pt.hit_rate * 100).toFixed(1)),
        stalenessPct: Number((pt.staleness_rate * 100).toFixed(1)),
        latencySavedMS: pt.latency_saved_ms,
      })),
    [ttlSims],
  );

  const latencyTrendData = useMemo(
    () =>
      [...recentEvents]
        .reverse()
        .map((ev, idx) => ({
          idx: idx + 1,
          time: formatClockTime(ev.timestamp),
          latencyMS: ev.latency_ms,
          status: ev.status_code,
          key: ev.concrete_key,
        })),
    [recentEvents],
  );

  const sortedStatuses = useMemo(
    () => Object.entries(statusCounts).sort(([a], [b]) => a.localeCompare(b)),
    [statusCounts],
  );

  if (!endpointId) return null;

  const handleTestShadow = async () => {
    if (!suggestion) return;
    setBusyAction('shadow');
    try {
      await api.shadowSuggestion(suggestion.id, {
        ttl_seconds: suggestion.suggested_ttl_seconds,
        enable_background_refresh: suggestion.enable_background_refresh,
        refresh_interval_seconds: suggestion.refresh_interval_seconds,
      });
      notify('success', t('drawer.toast.shadowEntered'), `${suggestion.method} ${suggestion.route_template}`);
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('drawer.toast.shadowFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleAdvise = async () => {
    if (!suggestion) return;
    setBusyAction('advise');
    try {
      await api.adviseSuggestion(suggestion.id);
      notify('info', t('drawer.toast.aiCompleted'), t('drawer.toast.aiCompletedDesc'));
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('drawer.toast.aiFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handlePromoteRule = async () => {
    if (!ruleWithStats) return;
    setBusyAction('promote');
    try {
      await api.promoteRule(ruleWithStats.rule.rule_id);
      notify('success', t('drawer.toast.promoted'), `${ruleWithStats.rule.method} ${ruleWithStats.rule.route_template}`);
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('live.toastPromoteFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleDemoteToShadow = async () => {
    if (!ruleWithStats) return;
    setBusyAction('demote');
    try {
      const wasLive = ruleWithStats.rule.phase === 'live';
      await api.rollbackRule(ruleWithStats.rule.rule_id, {
        target_phase: 'shadow',
        reason: wasLive ? 'manual_demote_to_shadow' : 'resume_shadow_validation',
      });
      notify(
        'info',
        wasLive ? t('drawer.toast.demotedToShadow') : t('drawer.toast.movedToShadow'),
        `${ruleWithStats.rule.method} ${ruleWithStats.rule.route_template}`,
      );
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('live.toastMoveShadowFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleDemoteToProxy = async () => {
    if (!ruleWithStats) return;
    setBusyAction('pause');
    try {
      await api.rollbackRule(ruleWithStats.rule.rule_id, {
        target_phase: 'paused',
        reason: 'manual_demote_to_proxy',
      });
      notify(
        'info',
        t('shadow.toastDemotedTitle'),
        `${ruleWithStats.rule.method} ${ruleWithStats.rule.route_template}`,
      );
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('shadow.toastDemoteFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handlePurgeRule = async () => {
    if (!ruleWithStats) return;
    setBusyAction('purge');
    try {
      const res = await api.purgeRule(ruleWithStats.rule.rule_id);
      notify('success', t('drawer.toast.purged'), `purge_epoch=${res.purge_epoch} (ruleset v${res.ruleset_version})`);
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('live.toastPurgeFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleToggleHidden = async (nextHidden: boolean) => {
    if (!ep) return;
    setBusyAction('hide');
    try {
      await api.updateEndpoint(ep.id, { hidden: nextHidden });
      notify(
        'info',
        nextHidden ? t('endpoints.toastHiddenTitle') : t('endpoints.toastUnhiddenTitle'),
        t(nextHidden ? 'endpoints.toastHiddenDesc' : 'endpoints.toastUnhiddenDesc', {
          method: ep.method,
          route: ep.route_template,
        }),
      );
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('endpoints.toastUpdateFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleSaveIgnoredResponseHeaders = async (overrideList?: string[]) => {
    if (!ep) return;
    const headers = overrideList ?? ignoredHeadersInput
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    setBusyAction('ignored_headers');
    try {
      const updated = await api.updateEndpoint(ep.id, { ignored_response_headers: headers });
      setIgnoredHeadersInput((updated.ignored_response_headers ?? []).join(', '));
      notify('success', t('drawer.toast.ignoredHeadersSaved'), `${ep.method} ${ep.route_template}`);
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('drawer.toast.ignoredHeadersFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleDismissBreaker = async (evId: string) => {
    setBusyAction(`dismiss:${evId}`);
    try {
      await api.dismissBreakerEvent(evId);
      notify('info', t('overview.breaker.toastDismissed'));
      await loadDetail(endpointId, true);
      onActionComplete?.();
    } catch (err) {
      notify('error', t('overview.breaker.toastDismissFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-slate-950/45 backdrop-blur-sm dark:bg-black/60"
      onClick={onClose}
    >
      <div
        className="flex h-full w-full max-w-3xl flex-col border-l border-slate-200 bg-surface-950 shadow-2xl dark:border-slate-800"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="border-b border-slate-200 bg-surface-900 px-6 pt-4 dark:border-slate-800 dark:bg-surface-900/95">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                {ep && <MethodBadge method={ep.method} />}
                {ep && <ServiceBadge serviceId={ep.service_id} />}
                {ep && <AuthSafetyBadge safety={ep.auth_safety} note={ep.auth_safety_note} />}
                {ruleWithStats && <PhaseBadge phase={ruleWithStats.rule.phase} />}
                {ep?.hidden && (
                  <span className="inline-flex items-center gap-1 rounded-full border border-slate-300 bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300">
                    <EyeOff className="h-3 w-3" />
                    {t('endpoints.hiddenBadge')}
                  </span>
                )}
              </div>
              <h2 className="mt-2 truncate font-mono text-base font-semibold text-slate-900 dark:text-slate-100">
                {ep ? ep.route_template : t('drawer.inspecting')}
              </h2>
              {ep && (
                <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                  {t('drawer.metaLine', {
                    first: formatRelativeTime(ep.first_seen, t),
                    last: formatRelativeTime(ep.last_seen, t),
                    total: formatNumber(ep.total_requests),
                    rpm: ep.requests_per_minute.toFixed(1),
                  })}
                </p>
              )}
              {ep && (ep.has_request_body || (ep.detected_vary_headers && ep.detected_vary_headers.length > 0)) && (
                <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[10px] font-mono">
                  {ep.has_request_body && (
                    <span className="rounded border border-sky-200 bg-sky-50 px-1.5 py-0.5 text-sky-700 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-300">
                      {t('drawer.bodyKeyed')}
                    </span>
                  )}
                  {ep.detected_vary_headers?.map((h) => (
                    <span
                      key={h}
                      className="rounded border border-indigo-200 bg-indigo-50 px-1.5 py-0.5 text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-indigo-300"
                    >
                      Vary: {h}
                    </span>
                  ))}
                </div>
              )}
            </div>
            <div className="flex items-center gap-1.5">
              {ep && (
                <button
                  type="button"
                  onClick={() => void handleToggleHidden(!ep.hidden)}
                  disabled={busyAction !== null}
                  className="btn-secondary !px-2.5 !py-1.5 text-[11px]"
                  title={ep.hidden ? t('endpoints.unhideTitle') : t('endpoints.hideTitle')}
                >
                  {busyAction === 'hide' ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : ep.hidden ? (
                    <Eye className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
                  ) : (
                    <EyeOff className="h-3.5 w-3.5" />
                  )}
                  {ep.hidden ? t('drawer.unhideEndpoint') : t('drawer.hideAndProxy')}
                </button>
              )}
              <button
                type="button"
                onClick={() => void loadDetail(endpointId, true)}
                disabled={refreshing}
                className="btn-secondary !px-2.5 !py-1.5 text-[11px]"
                title={t('drawer.refreshTitle')}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin text-sky-600 dark:text-sky-400' : ''}`} />
                {t('common.refresh')}
              </button>
              <button
                type="button"
                onClick={onClose}
                className="rounded-lg p-1.5 text-slate-400 transition hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
                aria-label={t('common.closeDrawer')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Drawer Sub-Tabs */}
          <div className="mt-4 flex items-center gap-1 border-t border-slate-200/70 pt-2 dark:border-slate-800/70">
            {[
              { id: 'overview' as const, label: t('drawer.tab.overview'), icon: SlidersHorizontal },
              { id: 'keys' as const, label: t('drawer.tab.keys'), icon: ListTree, count: concreteKeys.length },
              { id: 'events' as const, label: t('drawer.tab.events'), icon: Terminal, count: recentEvents.length },
            ].map((tabItem) => {
              const Icon = tabItem.icon;
              const active = tab === tabItem.id;
              return (
                <button
                  key={tabItem.id}
                  type="button"
                  onClick={() => setTab(tabItem.id)}
                  className={`inline-flex items-center gap-1.5 border-b-2 px-3 py-2 text-xs font-medium transition ${
                    active
                      ? 'border-sky-600 text-sky-700 dark:border-sky-400 dark:text-sky-300'
                      : 'border-transparent text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" />
                  <span>{tabItem.label}</span>
                  {tabItem.count !== undefined && (
                    <span className="rounded-full bg-slate-200/80 px-1.5 py-0.2 font-mono text-[10px] text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                      {tabItem.count}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5">
          {loading && !detail && (
            <div className="flex flex-col items-center justify-center gap-2 py-20 text-slate-500 dark:text-slate-400">
              <Loader2 className="h-6 w-6 animate-spin text-sky-500 dark:text-sky-400" />
              <span className="text-xs">{t('drawer.loading')}</span>
            </div>
          )}

          {error && (
            <div className="rounded-xl border border-rose-300 bg-rose-50 p-4 text-xs text-rose-800 dark:border-rose-500/40 dark:bg-rose-950/35 dark:text-rose-200">
              {error}
            </div>
          )}

          {ep && tab === 'overview' && (
            <>
              {/* Hidden / Proxy-Only Banner */}
              {ep.hidden && (
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-300 bg-slate-100/80 p-3.5 dark:border-slate-700 dark:bg-slate-800/50">
                  <div className="flex items-start gap-2.5">
                    <EyeOff className="mt-0.5 h-4 w-4 shrink-0 text-slate-600 dark:text-slate-300" />
                    <div className="space-y-0.5 text-xs">
                      <p className="font-semibold text-slate-900 dark:text-slate-100">
                        {t('drawer.hiddenBannerTitle')}
                      </p>
                      <p className="text-slate-600 dark:text-slate-400">{t('drawer.hiddenBannerDesc')}</p>
                    </div>
                  </div>
                  <button
                    type="button"
                    disabled={busyAction !== null}
                    onClick={() => void handleToggleHidden(false)}
                    className="btn-secondary shrink-0 !py-1 text-[11px]"
                  >
                    <Eye className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
                    {t('drawer.unhideEndpoint')}
                  </button>
                </div>
              )}

              {/* Per-Endpoint Ignored Response Headers (Hash) */}
              <div className="rounded-xl border border-slate-200 bg-surface-850/70 p-3.5 dark:border-slate-800 dark:bg-surface-950/60">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div>
                    <h4 className="text-xs font-semibold text-slate-900 dark:text-slate-100">
                      {t('drawer.ignoredRespHeaders.title')}
                    </h4>
                    <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                      {t('drawer.ignoredRespHeaders.desc')}
                    </p>
                  </div>
                </div>
                <div className="mt-2.5 flex flex-wrap items-center gap-2">
                  <input
                    type="text"
                    value={ignoredHeadersInput}
                    onChange={(e) => setIgnoredHeadersInput(e.target.value)}
                    placeholder={t('drawer.ignoredRespHeaders.placeholder')}
                    className="input-field flex-1 font-mono text-xs"
                  />
                  <button
                    type="button"
                    disabled={busyAction !== null}
                    onClick={() => void handleSaveIgnoredResponseHeaders()}
                    className="btn-primary !py-1.5 text-[11px]"
                  >
                    {busyAction === 'ignored_headers' ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    ) : (
                      <Save className="h-3.5 w-3.5" />
                    )}
                    {t('common.saveChanges')}
                  </button>
                </div>
                {ep.suggested_ignored_response_headers && ep.suggested_ignored_response_headers.length > 0 && (
                  <div className="mt-2.5 flex flex-wrap items-center gap-1.5 text-[11px]">
                    <span className="inline-flex items-center gap-1 font-medium text-amber-700 dark:text-amber-300">
                      <Sparkles className="h-3 w-3" />
                      {t('drawer.ignoredRespHeaders.suggestedLabel')}
                    </span>
                    {ep.suggested_ignored_response_headers.map((hdr) => (
                      <span
                        key={hdr}
                        className="rounded border border-amber-200 bg-amber-50 px-1.5 py-0.5 font-mono text-[10px] text-amber-800 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300"
                      >
                        {hdr}
                      </span>
                    ))}
                    <button
                      type="button"
                      disabled={busyAction !== null}
                      onClick={() => {
                        const merged = parseHeaderList(
                          mergeHeadersIntoRaw(ignoredHeadersInput, ep.suggested_ignored_response_headers ?? []),
                        );
                        setIgnoredHeadersInput(merged.join(', '));
                        void handleSaveIgnoredResponseHeaders(merged);
                      }}
                      className="ml-1 rounded-md border border-amber-300 bg-amber-100/80 px-2 py-0.5 text-[10px] font-semibold text-amber-900 transition hover:bg-amber-200/80 dark:border-amber-500/40 dark:bg-amber-500/20 dark:text-amber-200 dark:hover:bg-amber-500/30"
                    >
                      {t('drawer.ignoredRespHeaders.applySuggested')}
                    </button>
                  </div>
                )}
                <ObservedResponseHeadersPicker
                  headers={observedResponseHeaders}
                  selectedHeaders={parseHeaderList(ignoredHeadersInput)}
                  disabled={busyAction !== null}
                  onToggleHeader={(headerName, nextSelected) => {
                    setIgnoredHeadersInput((prev) => toggleHeaderInRaw(prev, headerName, nextSelected));
                  }}
                  onSelectVolatile={(volatileNames) => {
                    setIgnoredHeadersInput((prev) => mergeHeadersIntoRaw(prev, volatileNames));
                  }}
                />
              </div>

              {/* Block / Auth Safety Callouts */}
              {(() => {
                const isSafeAuth =
                  ep.auth_safety === 'public' || ep.auth_safety === 'shared_behind_auth';
                const showSeparateAuthNote = Boolean(ep.auth_safety_note) && (!ep.block_reason || isSafeAuth);
                const showInlineAuthNote = Boolean(ep.auth_safety_note) && Boolean(ep.block_reason) && !isSafeAuth;

                return (
                  <>
                    {ep.block_reason && (
                      <div className="rounded-xl border border-rose-200 bg-rose-50 p-3.5 dark:border-rose-500/35 dark:bg-rose-950/25">
                        <div className="flex items-start gap-2.5">
                          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
                          <div className="space-y-1 text-xs">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-semibold text-rose-900 dark:text-rose-200">
                                {t('drawer.blockedFromShared')}
                              </span>
                              <BlockReasonBadge reason={ep.block_reason} full />
                            </div>
                            {showInlineAuthNote && (
                              <p className="text-slate-700 dark:text-slate-300">{ep.auth_safety_note}</p>
                            )}
                          </div>
                        </div>
                      </div>
                    )}

                    {showSeparateAuthNote && (
                      <div className="rounded-xl border border-cyan-200 bg-cyan-50 p-3.5 dark:border-cyan-500/30 dark:bg-cyan-950/20">
                        <div className="flex items-start gap-2.5">
                          <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-cyan-600 dark:text-cyan-400" />
                          <div className="text-xs text-slate-700 dark:text-slate-300">
                            <span className="mr-1.5 font-semibold text-cyan-900 dark:text-cyan-200">
                              {t('endpoints.col.authSafety')}:
                            </span>
                            {ep.auth_safety_note}
                          </div>
                        </div>
                      </div>
                    )}
                  </>
                );
              })()}

              {/* Primary Metrics Grid */}
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <MetricTile
                  label={t('drawer.metric.totalRequests')}
                  value={formatNumber(ep.total_requests)}
                  sub={`${ep.requests_per_minute.toFixed(1)} ${t('overview.kpi.reqPerMin')}`}
                />
                <MetricTile
                  label={t('drawer.metric.distinctKeys')}
                  value={formatNumber(ep.distinct_keys)}
                  sub={t('drawer.metric.authIds', { count: ep.distinct_auth_identities })}
                />
                <MetricTile
                  label={t('drawer.metric.stability')}
                  value={`${formatDuration(ep.stability_p10_seconds)} / ${formatDuration(ep.stability_p50_seconds)}`}
                  sub={`p90: ${formatDuration(ep.stability_p90_seconds)}`}
                />
                <MetricTile
                  label={t('drawer.metric.upstreamLatency')}
                  value={`${formatLatency(ep.latency_p50_ms)} / ${formatLatency(ep.latency_p95_ms)}`}
                  sub={t('drawer.metric.avgBytes', { bytes: formatBytes(ep.avg_response_bytes) })}
                />
              </div>

              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <MetricTile
                  label={t('drawer.metric.proxyCost')}
                  value={
                    ep.proxy_overhead_p50_ms || ep.proxy_overhead_p95_ms
                      ? `${formatLatency(ep.proxy_overhead_p50_ms)} / ${formatLatency(ep.proxy_overhead_p95_ms)}`
                      : '—'
                  }
                  sub={
                    ep.proxy_overhead_p50_ms && ep.latency_p50_ms > 0
                      ? t('drawer.metric.ofUpstream', {
                          pct: ((ep.proxy_overhead_p50_ms / ep.latency_p50_ms) * 100).toFixed(2),
                        })
                      : t('drawer.metric.proxyOverhead')
                  }
                />
                <MetricTile
                  label={t('drawer.metric.hashChanges')}
                  value={formatNumber(ep.hash_changes_observed)}
                  sub={t('drawer.metric.mutationsObserved')}
                />
                <MetricTile label={t('drawer.metric.cacheable2xx')} value={formatRatePct(ep.cacheable_status_ratio)} />
                <MetricTile label={t('drawer.metric.errorRate')} value={formatRatePct(ep.error_rate)} />
              </div>

              {/* HTTP Status Code Breakdown + Auth Proof */}
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                <div className="card p-4">
                  <div className="mb-2.5 flex items-center gap-2">
                    <Hash className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                    <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                      {t('drawer.statusBreakdown.title')}
                    </h3>
                  </div>
                  {sortedStatuses.length === 0 ? (
                    <p className="text-xs text-slate-500">{t('drawer.statusBreakdown.empty')}</p>
                  ) : (
                    <div className="flex flex-wrap gap-2">
                      {sortedStatuses.map(([code, count]) => {
                        const n = Number(code);
                        const cls =
                          n >= 200 && n < 300
                            ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                            : n >= 400 && n < 500
                              ? 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300'
                              : n >= 500
                                ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300'
                                : 'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300';
                        return (
                          <span
                            key={code}
                            className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 font-mono text-xs font-semibold ${cls}`}
                          >
                            <span>{code}</span>
                            <span className="opacity-70">×{formatNumber(count)}</span>
                          </span>
                        );
                      })}
                    </div>
                  )}
                </div>

                {/* Auth-Variance Proof */}
                <div className="card p-4">
                  <div className="mb-2.5 flex items-center gap-2">
                    <ShieldCheck className="h-4 w-4 text-cyan-600 dark:text-cyan-400" />
                    <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                      {t('drawer.authProof.title')}
                    </h3>
                  </div>
                  {!authDiag || (!authDiag.saw_auth && !authDiag.saw_explicit_no_cache) ? (
                    <p className="text-xs text-slate-500 dark:text-slate-400">
                      {t('drawer.authProof.publicDesc')}
                    </p>
                  ) : (
                    <div className="grid grid-cols-2 gap-2 text-[11px]">
                      <div>
                        <span className="text-slate-500 dark:text-slate-400">{t('drawer.authProof.distinctIds')}</span>{' '}
                        <span className="font-mono font-semibold text-slate-900 dark:text-slate-100">
                          {authDiag.distinct_auth_users}
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-500 dark:text-slate-400">{t('drawer.authProof.maxIdsPerKey')}</span>{' '}
                        <span className="font-mono font-semibold text-slate-900 dark:text-slate-100">
                          {authDiag.max_distinct_auth_on_key}
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-500 dark:text-slate-400">{t('drawer.authProof.crossUserPairs')}</span>{' '}
                        <span className="font-mono font-semibold text-slate-900 dark:text-slate-100">
                          {authDiag.cross_user_pairs}
                        </span>{' '}
                        <span className="text-[10px] text-slate-500">
                          ({authDiag.cross_user_matches}✓ / {authDiag.cross_user_mismatches}✗)
                        </span>
                      </div>
                      <div>
                        <span className="text-slate-500 dark:text-slate-400">{t('drawer.authProof.hashAgreement')}</span>{' '}
                        <span
                          className={`font-mono font-semibold ${
                            authDiag.cross_user_pairs === 0
                              ? 'text-slate-500'
                              : authDiag.agreement_rate >= 0.99
                                ? 'text-emerald-600 dark:text-emerald-300'
                                : 'text-rose-600 dark:text-rose-300'
                          }`}
                        >
                          {authDiag.cross_user_pairs > 0 ? formatRatePct(authDiag.agreement_rate) : '—'}
                        </span>
                      </div>
                    </div>
                  )}
                </div>
              </div>

              {/* TTL Tradeoff Simulation Chart */}
              {ttlChartData.length > 0 && (
                <div className="card p-4">
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <SlidersHorizontal className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                        {t('drawer.ttlChart.title')}
                      </h3>
                    </div>
                    {suggestion && (
                      <span className="rounded-full border border-sky-200 bg-sky-50 px-2 py-0.5 font-mono text-[10px] font-semibold text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
                        {t('drawer.ttlChart.suggested', { ttl: formatDuration(suggestion.suggested_ttl_seconds) })}
                      </span>
                    )}
                  </div>
                  <div className="h-52 w-full">
                    <ResponsiveContainer width="100%" height="100%">
                      <ComposedChart data={ttlChartData} margin={{ top: 6, right: 10, left: -12, bottom: 0 }}>
                        <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                        <XAxis dataKey="ttlLabel" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                        <YAxis tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} unit="%" domain={[0, 100]} />
                        <Tooltip contentStyle={tooltipStyle} />
                        <Legend wrapperStyle={{ fontSize: '11px' }} />
                        <Bar dataKey="hitRatePct" name={t('drawer.ttlChart.hitRateSeries')} fill="#10b981" radius={[4, 4, 0, 0]} />
                        <Line
                          type="monotone"
                          dataKey="stalenessPct"
                          name={t('drawer.ttlChart.stalenessSeries')}
                          stroke="#f43f5e"
                          strokeWidth={2}
                          dot={{ r: 3 }}
                        />
                      </ComposedChart>
                    </ResponsiveContainer>
                  </div>
                </div>
              )}

              {/* Stability Samples Chart */}
              <div className="card p-4">
                <div className="mb-3 flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Clock className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                    <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                      {t('drawer.stability.title')}
                    </h3>
                  </div>
                  <div className="flex items-center gap-3 text-[10px] text-slate-500 dark:text-slate-400">
                    <span className="inline-flex items-center gap-1">
                      <span className="h-2 w-2 rounded-full bg-emerald-500 dark:bg-emerald-400" />{' '}
                      {t('drawer.stability.unchanged')}
                    </span>
                    <span className="inline-flex items-center gap-1">
                      <span className="h-2 w-2 rounded-full bg-amber-500 dark:bg-amber-400" />{' '}
                      {t('drawer.stability.hashChanged')}
                    </span>
                  </div>
                </div>

                {chartData.length === 0 ? (
                  <p className="py-8 text-center text-xs text-slate-500">
                    {t('drawer.stability.empty')}
                  </p>
                ) : (
                  <div className="h-48 w-full">
                    <ResponsiveContainer width="100%" height="100%">
                      <BarChart data={chartData} margin={{ top: 6, right: 8, left: -12, bottom: 0 }}>
                        <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                        <XAxis dataKey="time" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                        <YAxis tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} unit="s" />
                        <Tooltip
                          cursor={{ fill: isDark ? 'rgba(148, 163, 184, 0.08)' : 'rgba(15, 23, 42, 0.05)' }}
                          content={({ active, payload }) => {
                            if (!active || !payload || !payload.length) return null;
                            const d = payload[0].payload as (typeof chartData)[number];
                            return (
                              <div className="rounded-lg border border-slate-200 bg-white/95 px-3 py-2 text-[11px] shadow-xl dark:border-slate-700 dark:bg-surface-900/95">
                                <p className="font-mono font-semibold text-slate-900 dark:text-slate-200">{d.concreteKey}</p>
                                <p className="mt-1 text-slate-600 dark:text-slate-300">
                                  {t('drawer.stability.stableWindow')}{' '}
                                  <span className="font-mono text-sky-600 dark:text-sky-300">{formatDuration(d.stableSeconds)}</span>
                                </p>
                                <p className="text-slate-600 dark:text-slate-300">
                                  {t('drawer.stability.consecutiveHits')}{' '}
                                  <span className="font-mono text-slate-900 dark:text-slate-100">{d.hitCount}</span>
                                </p>
                                <p className={d.hashChanged ? 'text-amber-600 dark:text-amber-300' : 'text-emerald-600 dark:text-emerald-300'}>
                                  {d.hashChanged ? t('drawer.stability.endedByChange') : t('drawer.stability.rightCensored')}
                                </p>
                              </div>
                            );
                          }}
                        />
                        <Bar dataKey="stableSeconds" radius={[4, 4, 0, 0]}>
                          {chartData.map((entry, idx) => (
                            <Cell key={`cell-${idx}`} fill={entry.hashChanged ? '#f59e0b' : '#10b981'} />
                          ))}
                        </Bar>
                      </BarChart>
                    </ResponsiveContainer>
                  </div>
                )}
              </div>

              {/* Recent Upstream Latency Sparkline */}
              {latencyTrendData.length >= 2 && (
                <div className="card p-4">
                  <div className="mb-3 flex items-center justify-between">
                    <div className="flex items-center gap-2">
                      <Activity className="h-4 w-4 text-indigo-600 dark:text-indigo-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                        {t('drawer.latency.title', { count: latencyTrendData.length })}
                      </h3>
                    </div>
                    <span className="font-mono text-[11px] text-slate-500">
                      p50 {formatLatency(ep.latency_p50_ms)} · p95 {formatLatency(ep.latency_p95_ms)}
                    </span>
                  </div>
                  <div className="h-40 w-full">
                    <ResponsiveContainer width="100%" height="100%">
                      <AreaChart data={latencyTrendData} margin={{ top: 6, right: 8, left: -12, bottom: 0 }}>
                        <defs>
                          <linearGradient id="epLatGrad" x1="0" y1="0" x2="0" y2="1">
                            <stop offset="5%" stopColor="#6366f1" stopOpacity={0.35} />
                            <stop offset="95%" stopColor="#6366f1" stopOpacity={0.02} />
                          </linearGradient>
                        </defs>
                        <CartesianGrid strokeDasharray="3 3" stroke={gridColor} vertical={false} />
                        <XAxis dataKey="time" tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} />
                        <YAxis tick={{ fill: tickColor, fontSize: 10 }} stroke={axisStroke} unit="ms" />
                        <Tooltip contentStyle={tooltipStyle} />
                        <Area
                          type="monotone"
                          dataKey="latencyMS"
                          name={t('drawer.latency.series')}
                          stroke="#6366f1"
                          strokeWidth={2}
                          fill="url(#epLatGrad)"
                        />
                      </AreaChart>
                    </ResponsiveContainer>
                  </div>
                </div>
              )}

              {/* Concrete Sample Paths */}
              <div className="card p-4">
                <div className="mb-2.5 flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Route className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                    <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                      {t('drawer.samplePaths.title', { count: ep.sample_paths?.length ?? 0 })}
                    </h3>
                  </div>
                  {concreteKeys.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setTab('keys')}
                      className="text-[11px] font-medium text-sky-600 hover:underline dark:text-sky-400"
                    >
                      {t('drawer.samplePaths.inspectAll', { count: concreteKeys.length })}
                    </button>
                  )}
                </div>
                {ep.sample_paths && ep.sample_paths.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {ep.sample_paths.map((path) => (
                      <span
                        key={path}
                        className="rounded-md border border-slate-200 bg-surface-850 px-2 py-1 font-mono text-[11px] text-slate-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300"
                      >
                        {path}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-xs text-slate-500">{t('drawer.samplePaths.empty')}</p>
                )}
              </div>

              {/* Linked Suggestion */}
              {suggestion && (
                <div className="card p-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Sparkles className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                        {t('drawer.suggestion.title')}
                      </h3>
                      <SuggestionStatusBadge status={suggestion.status} />
                    </div>
                    <ConfidenceBadge score={suggestion.confidence_score} />
                  </div>
                  <p className="mt-2 text-xs leading-relaxed text-slate-700 dark:text-slate-300">{suggestion.rationale}</p>
                  <div className="mt-3 grid grid-cols-4 gap-2 text-center">
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">{t('drawer.suggestion.suggestedTtl')}</p>
                      <p className="font-mono text-xs font-semibold text-sky-600 dark:text-sky-300">
                        {formatDuration(suggestion.suggested_ttl_seconds)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">{t('drawer.suggestion.simHitRate')}</p>
                      <p className="font-mono text-xs font-semibold text-emerald-600 dark:text-emerald-300">
                        {formatRatePct(suggestion.simulated_hit_rate)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">{t('drawer.suggestion.loadSaved')}</p>
                      <p className="font-mono text-xs font-semibold text-cyan-600 dark:text-cyan-300">
                        {formatPctValue(suggestion.estimated_load_reduction_pct)}
                      </p>
                    </div>
                    <div className="card-muted p-2">
                      <p className="text-[10px] text-slate-500 dark:text-slate-400">{t('drawer.suggestion.latencySaved')}</p>
                      <p className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
                        {formatLatency(suggestion.estimated_latency_saved_ms)}
                      </p>
                    </div>
                  </div>
                  {suggestion.advice && (
                    <div className="mt-3 rounded-lg border border-violet-200 bg-violet-50 p-3 text-xs dark:border-violet-500/30 dark:bg-violet-950/20">
                      <div className="flex items-center gap-1.5 font-semibold text-violet-700 dark:text-violet-300">
                        <Bot className="h-3.5 w-3.5" />
                        {t('drawer.suggestion.aiAdvisor', { provider: suggestion.advice.provider })}
                      </div>
                      <p className="mt-1 text-slate-700 dark:text-slate-300">{suggestion.advice.rationale}</p>
                    </div>
                  )}
                  {suggestion.status === 'pending' && (
                    <div className="mt-3 flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        disabled={busyAction !== null}
                        onClick={handleTestShadow}
                        className="btn-primary"
                      >
                        {busyAction === 'shadow' ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <FlaskConical className="h-3.5 w-3.5" />
                        )}
                        {t('suggestions.testInShadow')}
                      </button>
                      <button
                        type="button"
                        disabled={busyAction !== null}
                        onClick={handleAdvise}
                        className="btn-secondary"
                      >
                        {busyAction === 'advise' ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <Bot className="h-3.5 w-3.5" />
                        )}
                        {t('suggestions.askAiAdvisor')}
                      </button>
                    </div>
                  )}
                </div>
              )}

              {/* Linked Active Rule */}
              {ruleWithStats && (() => {
                const isShadow = ruleWithStats.rule.phase === 'shadow';
                const readiness = evaluateShadowReadiness(ruleWithStats.rule, ruleWithStats.stats, {
                  requestsPerMinute: ep?.requests_per_minute,
                  config: readinessConfig,
                  t,
                });
                const isReadyToPromote = !isShadow || readiness.isReady;
                const notReadyReason = readiness.notReadyReason;

                return (
                <div className="card p-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Layers className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                      <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                        {t('drawer.rule.title', {
                          version: ruleWithStats.rule.version,
                          epoch: ruleWithStats.rule.purge_epoch,
                        })}
                      </h3>
                      <PhaseBadge phase={ruleWithStats.rule.phase} />
                      {isShadow && (
                        isReadyToPromote ? (
                          <span className="inline-flex items-center rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[10px] font-semibold text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
                            {t('common.ready')}
                          </span>
                        ) : (
                          <span
                            className="inline-flex items-center rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10px] font-semibold text-amber-700 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300"
                            title={notReadyReason}
                          >
                            {readiness.badgeText}
                          </span>
                        )
                      )}
                    </div>
                    <div className="flex items-center gap-1.5">
                      {isShadow && (
                        <button
                          type="button"
                          disabled={busyAction !== null}
                          onClick={handleDemoteToProxy}
                          className="btn-amber !py-1 text-[11px]"
                          title={t('shadow.demoteToProxyTitle')}
                        >
                          {busyAction === 'pause' ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <PauseCircle className="h-3 w-3" />
                          )}
                          {t('shadow.demoteToProxy')}
                        </button>
                      )}
                      {ruleWithStats.rule.phase === 'paused' && (
                        <button
                          type="button"
                          disabled={busyAction !== null}
                          onClick={handleDemoteToShadow}
                          className="btn !py-1 text-[11px] border border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                        >
                          {busyAction === 'demote' ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <FlaskConical className="h-3 w-3" />
                          )}
                          {t('live.moveToShadow')}
                        </button>
                      )}
                      {ruleWithStats.rule.phase !== 'live' && (
                        <button
                          type="button"
                          disabled={busyAction !== null}
                          onClick={handlePromoteRule}
                          className={
                            isReadyToPromote
                              ? 'btn-emerald !py-1 text-[11px]'
                              : 'btn-secondary !py-1 text-[11px] border-dashed text-slate-600 hover:border-amber-300 hover:text-amber-800 dark:text-slate-400 dark:hover:border-amber-500/45 dark:hover:text-amber-200'
                          }
                          title={
                            isReadyToPromote
                              ? t('shadow.promoteReadyTitle')
                              : t('shadow.promoteForceTitle', { reason: notReadyReason })
                          }
                        >
                          {busyAction === 'promote' ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <Rocket className="h-3 w-3" />
                          )}
                          {isReadyToPromote ? t('shadow.promoteToLive') : t('shadow.forcePromote')}
                        </button>
                      )}
                      {ruleWithStats.rule.phase === 'live' && (
                        <>
                          <button
                            type="button"
                            disabled={busyAction !== null}
                            onClick={handleDemoteToShadow}
                            className="btn !py-1 text-[11px] border border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                          >
                            {busyAction === 'demote' ? (
                              <Loader2 className="h-3 w-3 animate-spin" />
                            ) : (
                              <FlaskConical className="h-3 w-3" />
                            )}
                            {t('live.demoteToShadow')}
                          </button>
                          <button
                            type="button"
                            disabled={busyAction !== null}
                            onClick={handlePurgeRule}
                            className="btn-secondary !py-1 text-[11px]"
                          >
                            {busyAction === 'purge' ? (
                              <Loader2 className="h-3 w-3 animate-spin" />
                            ) : (
                              <Eraser className="h-3 w-3 text-cyan-600 dark:text-cyan-400" />
                            )}
                            {t('live.purgeCache')}
                          </button>
                        </>
                      )}
                    </div>
                  </div>
                  <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
                    <MetricTile
                      label={t('drawer.rule.ttlSwr')}
                      value={formatDuration(ruleWithStats.rule.ttl_seconds)}
                      sub={ruleWithStats.rule.enable_background_refresh ? `SWR ${formatDuration(ruleWithStats.rule.refresh_interval_seconds)}` : t('shadow.swrOff')}
                    />
                    <MetricTile
                      label={t('drawer.rule.shadowAccuracy')}
                      value={formatRatePct(ruleWithStats.stats.shadow_accuracy)}
                      sub={
                        isShadow
                          ? `${ruleWithStats.stats.shadow_match}✓ / ${ruleWithStats.stats.shadow_mismatch}✗ · ${formatNumber(readiness.totalSamples)}/${formatNumber(readiness.minSamples)} (${readiness.remainingSamples > 0 ? t('drawer.rule.needed', { count: formatNumber(readiness.remainingSamples) }) : t('drawer.rule.targetMet')})`
                          : `${ruleWithStats.stats.shadow_match}✓ / ${ruleWithStats.stats.shadow_mismatch}✗`
                      }
                    />
                    <MetricTile
                      label={t('drawer.rule.liveHitRate')}
                      value={formatRatePct(ruleWithStats.stats.hit_rate)}
                      sub={`L1 ${ruleWithStats.stats.hit_l1} · L2 ${ruleWithStats.stats.hit_l2} · M ${ruleWithStats.stats.miss}`}
                    />
                    <MetricTile
                      label={t('drawer.rule.canaryDrift')}
                      value={formatRatePct(ruleWithStats.stats.canary_drift)}
                      sub={`${ruleWithStats.stats.canary_match}✓ / ${ruleWithStats.stats.canary_mismatch}✗ (max ${formatRatePct(ruleWithStats.rule.max_drift_rate)})`}
                    />
                  </div>
                  {(ruleWithStats.stats.requests_saved > 0 || ruleWithStats.rule.phase === 'live') && (
                    <div className="mt-3 rounded-lg border border-emerald-200/80 bg-emerald-50/60 p-3 dark:border-emerald-500/25 dark:bg-emerald-950/20">
                      <div className="mb-2 flex items-center gap-1.5 text-[11px] font-semibold text-emerald-800 dark:text-emerald-300">
                        <TrendingDown className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                        {t('drawer.rule.realizedBenefits')}
                      </div>
                      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                        <div className="rounded-md border border-emerald-200/70 bg-white/85 px-2.5 py-2 dark:border-emerald-500/20 dark:bg-surface-900/80">
                          <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.requestsSaved')}
                          </p>
                          <p className="mt-0.5 font-mono text-xs font-bold text-emerald-700 dark:text-emerald-300">
                            {formatNumber(ruleWithStats.stats.requests_saved)}
                          </p>
                          <p className="mt-0.5 text-[10px] text-slate-500 dark:text-slate-400">
                            {t('live.benefits.callsAvoided')}
                          </p>
                        </div>

                        <div className="rounded-md border border-sky-200/70 bg-white/85 px-2.5 py-2 dark:border-sky-500/20 dark:bg-surface-900/80">
                          <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.totalTimeSaved')}
                          </p>
                          <p className="mt-0.5 font-mono text-xs font-bold text-sky-700 dark:text-sky-300">
                            {formatTimeSaved(ruleWithStats.stats.total_time_saved_ms)}
                          </p>
                          <p className="mt-0.5 text-[10px] text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.cumulativeWait')}
                          </p>
                        </div>

                        <div className="rounded-md border border-cyan-200/70 bg-white/85 px-2.5 py-2 dark:border-cyan-500/20 dark:bg-surface-900/80">
                          <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.bandwidthSaved')}
                          </p>
                          <p className="mt-0.5 font-mono text-xs font-bold text-cyan-700 dark:text-cyan-300">
                            {formatBytes(ruleWithStats.stats.bytes_saved)}
                          </p>
                          <p className="mt-0.5 text-[10px] text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.offloadedPayload')}
                          </p>
                        </div>

                        <div className="rounded-md border border-emerald-200/70 bg-white/85 px-2.5 py-2 dark:border-emerald-500/20 dark:bg-surface-900/80">
                          <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">
                            {t('drawer.rule.baselineHitLatency')}
                          </p>
                          <p className="mt-0.5 font-mono text-xs font-bold text-slate-900 dark:text-slate-100">
                            {ruleWithStats.stats.baseline_upstream_ms > 0 ? (
                              <span className="inline-flex flex-wrap items-center gap-1">
                                <span className="text-slate-500 dark:text-slate-400">
                                  {formatLatency(ruleWithStats.stats.baseline_upstream_ms)}
                                </span>
                                <ArrowRight className="h-3 w-3 shrink-0 text-emerald-600 dark:text-emerald-400" />
                                <span className="text-emerald-700 dark:text-emerald-300">
                                  {formatLatency(ruleWithStats.stats.avg_hit_latency_ms)}
                                </span>
                              </span>
                            ) : (
                              <span className="text-slate-400 dark:text-slate-500">—</span>
                            )}
                          </p>
                          <p className="mt-0.5 text-[10px] text-slate-500 dark:text-slate-400">
                            {ruleWithStats.stats.baseline_upstream_ms > 0 &&
                            ruleWithStats.stats.baseline_upstream_ms > ruleWithStats.stats.avg_hit_latency_ms
                              ? t('drawer.rule.fasterOnHit', {
                                  pct: (
                                    ((ruleWithStats.stats.baseline_upstream_ms -
                                      ruleWithStats.stats.avg_hit_latency_ms) /
                                      ruleWithStats.stats.baseline_upstream_ms) *
                                    100
                                  ).toFixed(1),
                                })
                              : t('drawer.rule.baselineVsHit')}
                          </p>
                        </div>
                      </div>
                    </div>
                  )}
                </div>
                );
              })()}

              {/* Endpoint Circuit-Breaker History */}
              {breakerEvents.length > 0 && (
                <div className="card overflow-hidden">
                  <div className="flex items-center gap-2 border-b border-slate-200 bg-rose-50/70 px-4 py-2.5 dark:border-slate-800 dark:bg-rose-950/20">
                    <AlertOctagon className="h-4 w-4 text-rose-600 dark:text-rose-400" />
                    <h3 className="text-xs font-semibold text-rose-900 dark:text-rose-200">
                      {t('drawer.breaker.title', { count: breakerEvents.length })}
                    </h3>
                  </div>
                  <div className="divide-y divide-slate-200 dark:divide-slate-800">
                    {breakerEvents.map((ev) => (
                      <div key={ev.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="inline-flex items-center gap-1 rounded border border-rose-200 bg-rose-50 px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300">
                            {ev.from_phase} <ArrowRight className="h-2.5 w-2.5" /> {ev.to_phase}
                          </span>
                          <span className="font-medium text-amber-800 dark:text-amber-300">
                            {describeStatusReason(ev.reason, undefined, t).title}
                          </span>
                          <span className="text-slate-600 dark:text-slate-400">
                            {t('drawer.breaker.diverged', {
                              drift: formatRatePct(ev.drift_rate),
                              samples: ev.sample_count,
                            })}
                          </span>
                        </div>
                        <div className="flex items-center gap-2">
                          <span className="text-[11px] text-slate-500">{formatRelativeTime(ev.timestamp, t)}</span>
                          <button
                            type="button"
                            disabled={busyAction !== null}
                            onClick={() => void handleDismissBreaker(ev.id)}
                            className="btn-ghost !px-1.5 !py-0.5 text-[11px] text-slate-400 hover:text-rose-600 dark:hover:text-rose-300"
                            title={t('drawer.breaker.dismissTitle')}
                          >
                            {busyAction === `dismiss:${ev.id}` ? (
                              <Loader2 className="h-3 w-3 animate-spin" />
                            ) : (
                              <X className="h-3 w-3" />
                            )}
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </>
          )}

          {/* Concrete Keys Tab */}
          {ep && tab === 'keys' && (
            <div className="card overflow-hidden">
              <div className="border-b border-slate-200 bg-surface-850/70 px-4 py-3 dark:border-slate-800">
                <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                  {t('drawer.keys.title', { shown: concreteKeys.length, total: ep.distinct_keys })}
                </h3>
                <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                  {t('drawer.keys.subtitle')}
                </p>
              </div>
              {concreteKeys.length === 0 ? (
                <p className="px-4 py-10 text-center text-xs text-slate-500">
                  {t('drawer.keys.empty')}
                </p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead>
                      <tr className="border-b border-slate-200 bg-surface-850/60 text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:text-slate-400">
                        <th className="px-4 py-2.5">{t('drawer.keys.col.key')}</th>
                        <th className="px-3 py-2.5 text-right">{t('drawer.keys.col.runHits')}</th>
                        <th className="px-3 py-2.5 text-right">{t('drawer.keys.col.stableFor')}</th>
                        <th className="px-3 py-2.5 text-right">{t('drawer.keys.col.authIds')}</th>
                        <th className="px-3 py-2.5">{t('drawer.keys.col.currentHash')}</th>
                        <th className="px-3 py-2.5 text-right">{t('drawer.keys.col.lastSeen')}</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-200 dark:divide-slate-800/70">
                      {concreteKeys.map((k) => (
                        <tr key={k.concrete_key} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                          <td className="max-w-[260px] truncate px-4 py-2.5 font-mono text-[11px] font-medium text-slate-900 dark:text-slate-100" title={k.concrete_key}>
                            {k.concrete_key}
                          </td>
                          <td className="px-3 py-2.5 text-right font-mono text-slate-700 dark:text-slate-200">
                            {formatNumber(k.current_run_hits)}
                          </td>
                          <td className="px-3 py-2.5 text-right font-mono text-emerald-600 dark:text-emerald-300">
                            {formatDuration(k.current_stable_seconds)}
                          </td>
                          <td className="px-3 py-2.5 text-right font-mono text-slate-600 dark:text-slate-300">
                            {k.distinct_auth_count}
                          </td>
                          <td className="px-3 py-2.5">
                            <span className="rounded border border-slate-200 bg-surface-850 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-300">
                              {k.current_hash ? k.current_hash.slice(0, 10) : '—'}
                            </span>
                          </td>
                          <td className="px-3 py-2.5 text-right text-[11px] text-slate-500">
                            {formatRelativeTime(k.last_seen, t)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}

          {/* Recent Requests Tab */}
          {ep && tab === 'events' && (
            <div className="card overflow-hidden">
              <div className="border-b border-slate-200 bg-surface-850/70 px-4 py-3 dark:border-slate-800">
                <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-200">
                  {t('drawer.events.title', { count: recentEvents.length })}
                </h3>
                <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                  {t('drawer.events.subtitle')}
                </p>
              </div>
              {recentEvents.length === 0 ? (
                <p className="px-4 py-10 text-center text-xs text-slate-500">
                  {t('drawer.events.empty')}
                </p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead>
                      <tr className="border-b border-slate-200 bg-surface-850/60 text-[10px] font-semibold uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:text-slate-400">
                        <th className="px-3 py-2.5">{t('drawer.events.col.time')}</th>
                        <th className="px-2 py-2.5">{t('drawer.events.col.status')}</th>
                        <th className="px-3 py-2.5">{t('drawer.events.col.key')}</th>
                        <th className="px-2 py-2.5 text-right">{t('drawer.events.col.latency')}</th>
                        <th className="px-2 py-2.5 text-right">{t('drawer.events.col.size')}</th>
                        <th className="px-3 py-2.5">{t('drawer.events.col.hash')}</th>
                        <th className="px-3 py-2.5">{t('drawer.events.col.authFlags')}</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-200 dark:divide-slate-800/70">
                      {recentEvents.map((ev, idx) => {
                        const statusCls =
                          ev.status_code >= 200 && ev.status_code < 300
                            ? 'text-emerald-700 bg-emerald-50 border-emerald-200 dark:text-emerald-300 dark:bg-emerald-500/15 dark:border-emerald-500/35'
                            : ev.status_code >= 400 && ev.status_code < 500
                              ? 'text-amber-700 bg-amber-50 border-amber-200 dark:text-amber-300 dark:bg-amber-500/15 dark:border-amber-500/35'
                              : 'text-rose-700 bg-rose-50 border-rose-200 dark:text-rose-300 dark:bg-rose-500/15 dark:border-rose-500/35';
                        return (
                          <tr key={`${ev.timestamp}-${idx}`} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                            <td className="whitespace-nowrap px-3 py-2 font-mono text-[10px] text-slate-500">
                              {formatClockTime(ev.timestamp)}
                            </td>
                            <td className="px-2 py-2">
                              <span className={`inline-flex rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold ${statusCls}`}>
                                {ev.status_code}
                              </span>
                            </td>
                            <td className="max-w-[190px] truncate px-3 py-2 font-mono text-[11px] text-slate-900 dark:text-slate-100" title={ev.concrete_key}>
                              {ev.concrete_key}
                            </td>
                            <td className="whitespace-nowrap px-2 py-2 text-right font-mono text-[11px] text-slate-700 dark:text-slate-200">
                              {formatLatency(ev.latency_ms)}
                            </td>
                            <td className="whitespace-nowrap px-2 py-2 text-right font-mono text-[10px] text-slate-500">
                              {formatBytes(ev.response_size_bytes)}
                            </td>
                            <td className="whitespace-nowrap px-3 py-2">
                              <div className="flex items-center gap-1.5">
                                <span className="rounded border border-slate-200 bg-surface-850 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-300">
                                  {ev.response_hash ? ev.response_hash.slice(0, 10) : '—'}
                                </span>
                                {ev.hash_changed && (
                                  <span className="rounded border border-amber-300 bg-amber-50 px-1 py-0.5 font-mono text-[9px] font-bold uppercase text-amber-700 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-300">
                                    {t('drawer.events.changed')}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="whitespace-nowrap px-3 py-2 font-mono text-[10px]">
                              <div className="flex items-center gap-1">
                                {ev.auth_fingerprint ? (
                                  <span className="rounded border border-cyan-200 bg-cyan-50 px-1.5 py-0.5 text-cyan-700 dark:border-cyan-500/35 dark:bg-cyan-500/15 dark:text-cyan-300">
                                    fp:{ev.auth_fingerprint.slice(0, 6)}
                                  </span>
                                ) : (
                                  <span className="text-slate-400">{t('drawer.events.public')}</span>
                                )}
                                {ev.has_set_cookie && (
                                  <span className="rounded border border-rose-200 bg-rose-50 px-1 py-0.5 text-[9px] text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300">
                                    cookie
                                  </span>
                                )}
                              </div>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="flex items-center justify-between border-t border-slate-200 bg-surface-900 px-6 py-3 dark:border-slate-800 dark:bg-surface-900/70">
          <span className="flex items-center gap-1.5 text-[11px] text-slate-500">
            <Activity className="h-3.5 w-3.5" />
            {t('drawer.footer.profileId')}{' '}
            <span className="font-mono text-slate-700 dark:text-slate-400">{endpointId}</span>
          </span>
          <button type="button" onClick={onClose} className="btn-secondary">
            {t('common.close')}
          </button>
        </div>
      </div>
    </div>
  );
}

function MetricTile({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="card-muted px-3 py-2.5">
      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">{label}</p>
      <p className="mt-1 font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">{value}</p>
      {sub && <p className="mt-0.5 text-[10px] text-slate-500">{sub}</p>}
    </div>
  );
}
