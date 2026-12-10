import { useMemo, useState } from 'react';
import {
  Bot,
  Clock,
  EyeOff,
  FlaskConical,
  Loader2,
  Search,
  Sparkles,
  TrendingDown,
  XCircle,
  Zap,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import { api } from '../api/client';
import type { EndpointProfile, ProxyInfo, Suggestion, SuggestionStatus } from '../api/types';
import {
  AuthSafetyBadge,
  ConfidenceBadge,
  MethodBadge,
  ServiceBadge,
  SuggestionStatusBadge,
} from '../components/Badges';
import { ProxyGroupSection } from '../components/ProxyGroupSection';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';
import {
  formatDuration,
  formatLatency,
  formatPctValue,
  formatRatePct,
  formatRelativeTime,
} from '../utils/format';
import { buildProxyLookup, groupItemsByProxy } from '../utils/proxyGrouping';

interface SuggestionsPageProps {
  suggestions: Suggestion[];
  endpoints: EndpointProfile[];
  proxies: ProxyInfo[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onNavigateToShadow: () => void;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

interface InlineDraft {
  ttlSeconds: number;
  enableSWR: boolean;
  refreshIntervalSeconds: number;
  cacheKeyHeadersRaw: string;
  includeRequestBody: boolean;
  cacheKeyBodyFieldsRaw: string;
  ignoredResponseHeadersRaw: string;
}

export function SuggestionsPage({
  suggestions,
  endpoints,
  proxies,
  loading,
  onRefresh,
  onNavigateToShadow,
  onInspectEndpoint,
}: SuggestionsPageProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [statusFilter, setStatusFilter] = useState<SuggestionStatus | 'all'>('pending');
  const [serviceFilter, setServiceFilter] = useState<string>('');
  const [search, setSearch] = useState('');
  const [collapsedProxies, setCollapsedProxies] = useState<Record<string, boolean>>({});
  const [drafts, setDrafts] = useState<Record<string, InlineDraft>>({});
  const [busyMap, setBusyMap] = useState<Record<string, string>>({});

  const proxyLookup = useMemo(() => buildProxyLookup(proxies, endpoints), [proxies, endpoints]);

  const endpointById = useMemo(() => {
    const map = new Map<string, EndpointProfile>();
    for (const ep of endpoints) {
      map.set(ep.id, ep);
    }
    return map;
  }, [endpoints]);

  const services = useMemo(() => {
    return Array.from(new Set(suggestions.map((s) => s.service_id))).sort();
  }, [suggestions]);

  const counts = useMemo(() => {
    const c = { all: suggestions.length, pending: 0, shadow: 0, live: 0, dismissed: 0 };
    for (const s of suggestions) {
      if (s.status in c) {
        c[s.status as SuggestionStatus] += 1;
      }
    }
    return c;
  }, [suggestions]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return suggestions.filter((s) => {
      if (statusFilter !== 'all' && s.status !== statusFilter) return false;
      if (serviceFilter && s.service_id !== serviceFilter) return false;
      if (q) {
        const hay = `${s.method} ${s.route_template} ${s.service_id} ${s.rationale}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [suggestions, statusFilter, serviceFilter, search]);

  const suggestionGroups = useMemo(
    () =>
      groupItemsByProxy(filtered, proxyLookup, (s) => ({
        serviceId: s.service_id,
        endpointId: s.endpoint_id,
        method: s.method,
        routeTemplate: s.route_template,
        weight: s.confidence_score,
      })),
    [filtered, proxyLookup],
  );

  const getDraft = (s: Suggestion): InlineDraft => {
    return (
      drafts[s.id] ?? {
        ttlSeconds: s.suggested_ttl_seconds,
        enableSWR: s.enable_background_refresh,
        refreshIntervalSeconds:
          s.refresh_interval_seconds || Math.max(1, Math.floor(s.suggested_ttl_seconds * 0.8)),
        cacheKeyHeadersRaw: (s.cache_key_headers ?? []).join(', '),
        includeRequestBody: s.include_request_body !== false,
        cacheKeyBodyFieldsRaw: (s.cache_key_body_fields ?? []).join(', '),
        ignoredResponseHeadersRaw: (s.ignored_response_headers ?? []).join(', '),
      }
    );
  };

  const updateDraft = (s: Suggestion, patch: Partial<InlineDraft>) => {
    setDrafts((prev) => {
      const current = prev[s.id] ?? getDraft(s);
      const next = { ...current, ...patch };
      if (patch.ttlSeconds !== undefined && next.enableSWR) {
        next.refreshIntervalSeconds = Math.max(1, Math.floor(next.ttlSeconds * 0.8));
      }
      return { ...prev, [s.id]: next };
    });
  };

  const handleTestInShadow = async (s: Suggestion) => {
    const draft = getDraft(s);
    const ttl = Math.max(1, Math.round(Number(draft.ttlSeconds) || s.suggested_ttl_seconds));
    const refresh = draft.enableSWR
      ? Math.max(1, Math.min(ttl, Math.round(Number(draft.refreshIntervalSeconds) || Math.floor(ttl * 0.8))))
      : 0;

    const cacheKeyHeaders = draft.cacheKeyHeadersRaw
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);
    const cacheKeyBodyFields = draft.cacheKeyBodyFieldsRaw
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);
    const ignoredResponseHeaders = draft.ignoredResponseHeadersRaw
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);

    setBusyMap((prev) => ({ ...prev, [s.id]: 'shadow' }));
    try {
      await api.shadowSuggestion(s.id, {
        ttl_seconds: ttl,
        enable_background_refresh: draft.enableSWR,
        refresh_interval_seconds: refresh,
        cache_key_headers: cacheKeyHeaders,
        include_request_body: draft.includeRequestBody,
        cache_key_body_fields: draft.includeRequestBody ? cacheKeyBodyFields : [],
        ignored_response_headers: ignoredResponseHeaders,
      });
      notify(
        'success',
        t('suggestions.toastShadowTitle'),
        `${s.method} ${s.route_template} (TTL ${ttl}s${draft.enableSWR ? `, SWR ${refresh}s` : ''})`,
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('suggestions.toastShadowFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[s.id];
        return next;
      });
    }
  };

  const handleHideEndpoint = async (s: Suggestion) => {
    setBusyMap((prev) => ({ ...prev, [s.id]: 'hide' }));
    try {
      await api.updateEndpoint(s.endpoint_id, { hidden: true });
      notify(
        'info',
        t('endpoints.toastHiddenTitle'),
        t('endpoints.toastHiddenDesc', { method: s.method, route: s.route_template }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('endpoints.toastUpdateFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[s.id];
        return next;
      });
    }
  };

  const handleDismiss = async (s: Suggestion) => {
    setBusyMap((prev) => ({ ...prev, [s.id]: 'dismiss' }));
    try {
      await api.dismissSuggestion(s.id);
      notify('info', t('suggestions.toastDismissed'), `${s.method} ${s.route_template}`);
      await onRefresh();
    } catch (err) {
      notify('error', t('suggestions.toastDismissFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[s.id];
        return next;
      });
    }
  };

  const handleAdvise = async (s: Suggestion) => {
    setBusyMap((prev) => ({ ...prev, [s.id]: 'advise' }));
    try {
      await api.adviseSuggestion(s.id);
      notify('success', t('suggestions.toastAiUpdated'), t('suggestions.toastAiUpdatedDesc', { route: s.route_template }));
      await onRefresh();
    } catch (err) {
      notify('error', t('suggestions.toastAiUnavailable'), err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[s.id];
        return next;
      });
    }
  };

  if (loading && suggestions.length === 0) {
    return <LoadingPanel label={t('suggestions.loading')} />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title={t('suggestions.title')}
        subtitle={t('suggestions.subtitle')}
      />

      {/* Filter Bar */}
      <div className="card flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="flex flex-wrap items-center gap-1.5">
          {(['pending', 'shadow', 'live', 'dismissed', 'all'] as const).map((st) => (
            <button
              key={st}
              type="button"
              onClick={() => setStatusFilter(st)}
              className={`rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                statusFilter === st
                  ? 'bg-sky-50 text-sky-700 ring-1 ring-sky-200 dark:bg-sky-500/20 dark:text-sky-300 dark:ring-sky-500/40'
                  : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-200'
              }`}
            >
              {t(`suggestions.filter.${st}` as const)}{' '}
              <span className="ml-1 rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:bg-slate-950/70 dark:text-slate-300">
                {counts[st]}
              </span>
            </button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400 dark:text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('suggestions.searchPlaceholder')}
              className="input-field w-48 pl-8"
            />
          </div>
          {services.length > 0 && (
            <select
              value={serviceFilter}
              onChange={(e) => setServiceFilter(e.target.value)}
              className="input-field font-mono"
            >
              <option value="">{t('common.allServices')}</option>
              {services.map((svc) => (
                <option key={svc} value={svc}>
                  {svc}
                </option>
              ))}
            </select>
          )}
        </div>
      </div>

      {/* Suggestion Cards */}
      {filtered.length === 0 ? (
        <EmptyState
          title={
            statusFilter === 'pending'
              ? t('suggestions.emptyPendingTitle')
              : t('suggestions.emptyFilterTitle')
          }
          description={
            statusFilter === 'pending'
              ? t('suggestions.emptyPendingDesc')
              : t('suggestions.emptyFilterDesc')
          }
          icon={Sparkles}
        />
      ) : (
        <div className="space-y-5">
          {suggestionGroups.map((group) => (
            <ProxyGroupSection
              key={group.id}
              groupId={group.id}
              proxy={group.proxy}
              services={group.services}
              count={group.items.length}
              collapsed={Boolean(collapsedProxies[group.id])}
              onToggle={() =>
                setCollapsedProxies((prev) => ({ ...prev, [group.id]: !prev[group.id] }))
              }
              variant="list"
            >
              {group.items.map((s, idx) => {
            const ep = endpointById.get(s.endpoint_id);
            const draft = getDraft(s);
            const busy = busyMap[s.id];

            return (
              <div key={`${group.id}:${s.id}`} className="card overflow-hidden transition hover:border-slate-300 dark:hover:border-slate-700/90">
                {/* Top Header */}
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 bg-surface-850/70 px-5 py-3.5 dark:border-slate-800/80 dark:bg-surface-850/60">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="font-mono text-xs font-bold text-slate-400 dark:text-slate-500">#{idx + 1}</span>
                    <MethodBadge method={s.method} />
                    <button
                      type="button"
                      onClick={() =>
                        onInspectEndpoint({
                          endpointId: s.endpoint_id,
                          serviceId: s.service_id,
                          method: s.method,
                          routeTemplate: s.route_template,
                        })
                      }
                      className="truncate text-left font-mono text-sm font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                      title={t('suggestions.inspectTooltip')}
                    >
                      {s.route_template}
                    </button>
                    <ServiceBadge serviceId={s.service_id} />
                    <AuthSafetyBadge safety={s.auth_safety} note={s.auth_safety_note} />
                    <SuggestionStatusBadge status={s.status} />
                  </div>
                  <div className="flex items-center gap-2.5">
                    <span className="text-[11px] text-slate-500 dark:text-slate-400">{t('suggestions.confidence')}</span>
                    <ConfidenceBadge score={s.confidence_score} />
                  </div>
                </div>

                {/* Body */}
                <div className="space-y-4 p-5">
                  <div className="flex flex-wrap items-start justify-between gap-4">
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <p className="text-xs leading-relaxed text-slate-700 dark:text-slate-200">{s.rationale}</p>
                      {s.auth_safety_note && (
                        <p className="text-[11px] text-cyan-700 dark:text-cyan-300/90">{s.auth_safety_note}</p>
                      )}
                      <p className="font-mono text-[10px] text-slate-500">
                        {t('suggestions.patternUpdated', {
                          pattern: s.path_pattern,
                          time: formatRelativeTime(s.updated_at, t),
                        })}
                      </p>
                    </div>
                  </div>

                  {/* Stability & Simulated Impact Grid */}
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
                    <ImpactStat
                      icon={Clock}
                      label={t('suggestions.stat.stability')}
                      value={
                        ep
                          ? `${formatDuration(ep.stability_p10_seconds)} / ${formatDuration(ep.stability_p50_seconds)}`
                          : formatDuration(s.suggested_ttl_seconds)
                      }
                      sub={
                        ep
                          ? t('suggestions.stat.keysChanges', {
                              keys: ep.distinct_keys,
                              changes: ep.hash_changes_observed,
                            })
                          : t('suggestions.stat.observedStability')
                      }
                      tone="slate"
                    />
                    <ImpactStat
                      icon={Zap}
                      label={t('suggestions.stat.simHitRate')}
                      value={formatRatePct(s.simulated_hit_rate)}
                      sub={t('suggestions.stat.staleness', { rate: formatRatePct(s.simulated_staleness_rate) })}
                      tone="emerald"
                    />
                    <ImpactStat
                      icon={TrendingDown}
                      label={t('suggestions.stat.loadReduction')}
                      value={formatPctValue(s.estimated_load_reduction_pct)}
                      sub={t('suggestions.stat.estOffload')}
                      tone="cyan"
                    />
                    <ImpactStat
                      icon={Sparkles}
                      label={t('suggestions.stat.latencySaved')}
                      value={formatLatency(s.estimated_latency_saved_ms)}
                      sub={
                        ep
                          ? t('suggestions.stat.p95Upstream', { latency: formatLatency(ep.latency_p95_ms) })
                          : t('suggestions.stat.avgPerReq')
                      }
                      tone="sky"
                    />
                    <ImpactStat
                      icon={FlaskConical}
                      label={t('suggestions.stat.suggestedPolicy')}
                      value={`TTL ${formatDuration(s.suggested_ttl_seconds)}`}
                      sub={
                        s.enable_background_refresh
                          ? t('suggestions.stat.swrEvery', { duration: formatDuration(s.refresh_interval_seconds) })
                          : t('suggestions.stat.onDemandExpiry')
                      }
                      tone="indigo"
                    />
                  </div>

                  {/* Detected Cache Key & Ignored Response Headers Metadata */}
                  {((s.cache_key_headers && s.cache_key_headers.length > 0) ||
                    (s.ignored_response_headers && s.ignored_response_headers.length > 0) ||
                    ep?.has_request_body) && (
                    <div className="flex flex-wrap items-center gap-2 text-[11px]">
                      {((s.cache_key_headers && s.cache_key_headers.length > 0) || ep?.has_request_body) && (
                        <>
                          <span className="font-medium text-slate-500 dark:text-slate-400">{t('suggestions.cacheKey')}</span>
                          {ep?.has_request_body && (
                            <span className="rounded-md border border-sky-200 bg-sky-50 px-2 py-0.5 font-mono text-sky-700 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-300">
                              {t('suggestions.requestBodyHash')}
                            </span>
                          )}
                          {s.cache_key_headers?.map((hdr) => (
                            <span
                              key={hdr}
                              className="rounded-md border border-indigo-200 bg-indigo-50 px-2 py-0.5 font-mono text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-indigo-300"
                            >
                              {t('suggestions.headerPrefix', { header: hdr })}
                            </span>
                          ))}
                        </>
                      )}
                      {s.ignored_response_headers && s.ignored_response_headers.length > 0 && (
                        <>
                          <span className="font-medium text-slate-500 dark:text-slate-400">
                            {t('suggestions.ignoredRespHeaders')}
                          </span>
                          {s.ignored_response_headers.map((hdr) => (
                            <span
                              key={hdr}
                              className="rounded-md border border-amber-200 bg-amber-50 px-2 py-0.5 font-mono text-amber-800 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300"
                            >
                              {hdr}
                            </span>
                          ))}
                        </>
                      )}
                    </div>
                  )}

                  {/* Optional LLM Advisor Panel */}
                  {s.advice && (
                    <div className="rounded-xl border border-violet-200 bg-violet-50 p-3.5 dark:border-violet-500/30 dark:bg-violet-950/20">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2 text-xs font-semibold text-violet-700 dark:text-violet-300">
                          <Bot className="h-4 w-4" />
                          {t('suggestions.aiAssessment')}
                          <span className="rounded bg-violet-200/70 px-1.5 py-0.5 font-mono text-[10px] font-normal text-violet-800 dark:bg-violet-500/20 dark:text-violet-200">
                            {s.advice.provider}
                          </span>
                        </div>
                        {s.advice.recommended_action && (
                          <span className="rounded-full border border-violet-300 bg-violet-100 px-2 py-0.5 text-[10px] font-semibold text-violet-800 dark:border-violet-400/35 dark:bg-violet-500/15 dark:text-violet-200">
                            {s.advice.recommended_action}
                          </span>
                        )}
                      </div>
                      <p className="mt-1.5 text-xs leading-relaxed text-slate-700 dark:text-slate-200">{s.advice.rationale}</p>
                      {s.advice.risk_notes && s.advice.risk_notes.length > 0 && (
                        <ul className="mt-2 list-disc space-y-0.5 pl-4 text-[11px] text-amber-800 dark:text-amber-200/90">
                          {s.advice.risk_notes.map((note, nIdx) => (
                            <li key={nIdx}>{note}</li>
                          ))}
                        </ul>
                      )}
                    </div>
                  )}

                  {/* Inline Action Controls */}
                  <div className="flex flex-wrap items-center justify-between gap-4 border-t border-slate-200 pt-3.5 dark:border-slate-800/80">
                    {s.status === 'pending' ? (
                      <>
                        <div className="flex flex-wrap items-center gap-4">
                          <label className="flex items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
                            <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">
                              {t('suggestions.ttlLabel')}
                            </span>
                            <input
                              type="number"
                              min={1}
                              max={86400}
                              value={draft.ttlSeconds}
                              onChange={(e) => updateDraft(s, { ttlSeconds: Number(e.target.value) })}
                              className="input-field w-20 font-mono"
                            />
                          </label>

                          <label className="flex cursor-pointer items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
                            <input
                              type="checkbox"
                              checked={draft.enableSWR}
                              onChange={(e) => updateDraft(s, { enableSWR: e.target.checked })}
                              className="h-3.5 w-3.5 rounded border-slate-300 bg-white text-sky-600 focus:ring-sky-500/40 dark:border-slate-600 dark:bg-surface-950 dark:text-sky-500"
                            />
                            <span className="text-[11px] font-medium">{t('suggestions.bgRefresh')}</span>
                          </label>

                          {draft.enableSWR && (
                            <label className="flex items-center gap-1.5 text-xs text-slate-700 dark:text-slate-300">
                              <span className="text-[11px] text-slate-500 dark:text-slate-400">{t('suggestions.every')}</span>
                              <input
                                type="number"
                                min={1}
                                max={draft.ttlSeconds || 3600}
                                value={draft.refreshIntervalSeconds}
                                onChange={(e) =>
                                  updateDraft(s, { refreshIntervalSeconds: Number(e.target.value) })
                                }
                                className="input-field w-16 font-mono"
                              />
                              <span className="text-[11px] text-slate-500">s</span>
                            </label>
                          )}

                          <label className="flex items-center gap-1.5 text-xs text-slate-700 dark:text-slate-300">
                            <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">
                              {t('suggestions.varyHeaders')}
                            </span>
                            <input
                              type="text"
                              value={draft.cacheKeyHeadersRaw}
                              onChange={(e) => updateDraft(s, { cacheKeyHeadersRaw: e.target.value })}
                              placeholder="Accept-Language, X-Currency"
                              className="input-field w-44 font-mono"
                            />
                          </label>

                          <label className="flex items-center gap-1.5 text-xs text-slate-700 dark:text-slate-300">
                            <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">
                              {t('suggestions.ignoredRespHeaders')}
                            </span>
                            <input
                              type="text"
                              value={draft.ignoredResponseHeadersRaw}
                              onChange={(e) => updateDraft(s, { ignoredResponseHeadersRaw: e.target.value })}
                              placeholder={t('suggestions.ignoredRespHeadersPlaceholder')}
                              className="input-field w-44 font-mono"
                            />
                          </label>

                          {ep?.has_request_body && (
                            <>
                              <label className="flex cursor-pointer items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
                                <input
                                  type="checkbox"
                                  checked={draft.includeRequestBody}
                                  onChange={(e) => updateDraft(s, { includeRequestBody: e.target.checked })}
                                  className="h-3.5 w-3.5 rounded border-slate-300 bg-white text-sky-600 focus:ring-sky-500/40 dark:border-slate-600 dark:bg-surface-950 dark:text-sky-500"
                                />
                                <span className="text-[11px] font-medium">{t('suggestions.keyBody')}</span>
                              </label>
                              {draft.includeRequestBody && (
                                <label className="flex items-center gap-1.5 text-xs text-slate-700 dark:text-slate-300">
                                  <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">
                                    {t('suggestions.bodyFields')}
                                  </span>
                                  <input
                                    type="text"
                                    value={draft.cacheKeyBodyFieldsRaw}
                                    onChange={(e) => updateDraft(s, { cacheKeyBodyFieldsRaw: e.target.value })}
                                    placeholder="$.category, $.q"
                                    className="input-field w-36 font-mono"
                                  />
                                </label>
                              )}
                            </>
                          )}
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                          <button
                            type="button"
                            disabled={Boolean(busy)}
                            onClick={() => handleAdvise(s)}
                            className="btn-secondary"
                          >
                            {busy === 'advise' ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <Bot className="h-3.5 w-3.5 text-violet-600 dark:text-violet-400" />
                            )}
                            {s.advice ? t('suggestions.refreshAiAdvice') : t('suggestions.askAiAdvisor')}
                          </button>

                          <button
                            type="button"
                            disabled={Boolean(busy)}
                            onClick={() => void handleHideEndpoint(s)}
                            className="btn-ghost text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100"
                            title={t('endpoints.hideTitle')}
                          >
                            {busy === 'hide' ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <EyeOff className="h-3.5 w-3.5" />
                            )}
                            {t('endpoints.hideAction')}
                          </button>

                          <button
                            type="button"
                            disabled={Boolean(busy)}
                            onClick={() => handleDismiss(s)}
                            className="btn-ghost text-slate-500 hover:text-rose-600 dark:text-slate-400 dark:hover:text-rose-300"
                          >
                            {busy === 'dismiss' ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <XCircle className="h-3.5 w-3.5" />
                            )}
                            {t('common.dismiss')}
                          </button>

                          <button
                            type="button"
                            disabled={Boolean(busy)}
                            onClick={() => handleTestInShadow(s)}
                            className="btn-primary"
                          >
                            {busy === 'shadow' ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <FlaskConical className="h-3.5 w-3.5" />
                            )}
                            {t('suggestions.testInShadow')}
                          </button>
                        </div>
                      </>
                    ) : (
                      <div className="flex w-full flex-wrap items-center justify-between gap-2">
                        <span className="text-xs text-slate-500 dark:text-slate-400">
                          {s.status === 'shadow' && t('suggestions.status.shadow')}
                          {s.status === 'live' && t('suggestions.status.live')}
                          {s.status === 'dismissed' && t('suggestions.status.dismissed')}
                        </span>
                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            disabled={Boolean(busy)}
                            onClick={() => handleAdvise(s)}
                            className="btn-secondary"
                          >
                            {busy === 'advise' ? (
                              <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            ) : (
                              <Bot className="h-3.5 w-3.5 text-violet-600 dark:text-violet-400" />
                            )}
                            {t('suggestions.askAiAdvisor')}
                          </button>
                          {s.status === 'shadow' && (
                            <button
                              type="button"
                              onClick={onNavigateToShadow}
                              className="btn-primary"
                            >
                              {t('suggestions.viewInShadow')}
                            </button>
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                </div>
              </div>
            );
          })}
            </ProxyGroupSection>
          ))}
        </div>
      )}
    </div>
  );
}

function ImpactStat({
  icon: Icon,
  label,
  value,
  sub,
  tone,
}: {
  icon: typeof Zap;
  label: string;
  value: string;
  sub: string;
  tone: 'emerald' | 'cyan' | 'sky' | 'indigo' | 'slate';
}) {
  const toneText = {
    emerald: 'text-emerald-600 dark:text-emerald-300',
    cyan: 'text-cyan-600 dark:text-cyan-300',
    sky: 'text-sky-600 dark:text-sky-300',
    indigo: 'text-indigo-600 dark:text-indigo-300',
    slate: 'text-slate-900 dark:text-slate-100',
  }[tone];

  return (
    <div className="card-muted p-3">
      <div className="flex items-center gap-1.5 text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">
        <Icon className="h-3 w-3 text-slate-400 dark:text-slate-500" />
        <span className="truncate">{label}</span>
      </div>
      <p className={`mt-1.5 font-mono text-sm font-semibold ${toneText}`}>{value}</p>
      <p className="mt-0.5 truncate text-[10px] text-slate-500">{sub}</p>
    </div>
  );
}
