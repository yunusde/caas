import { useMemo, useState } from 'react';
import {
  Activity,
  CheckCircle2,
  Clock,
  Database,
  Eraser,
  Globe,
  HardDrive,
  Loader2,
  Network,
  PauseCircle,
  Pencil,
  PlayCircle,
  Plus,
  Radio,
  RefreshCw,
  Save,
  Search,
  Server,
  ShieldAlert,
  Trash2,
  Wifi,
  WifiOff,
} from 'lucide-react';
import { api } from '../api/client';
import type { ProxyInfo, ServiceRoute } from '../api/types';
import { ServiceBadge } from '../components/Badges';
import {
  ObservedResponseHeadersPicker,
  mergeHeadersIntoRaw,
  parseHeaderList,
  toggleHeaderInRaw,
} from '../components/ObservedResponseHeadersPicker';
import { ServiceRouteModal } from '../components/ServiceRouteModal';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';
import { formatBytes, formatDuration, formatNumber, formatRelativeTime } from '../utils/format';

interface ProxiesPageProps {
  proxies: ProxyInfo[];
  services: ServiceRoute[];
  rulesetVersion: number;
  loading: boolean;
  onRefresh: () => Promise<void>;
}

type ProxyFilter = 'all' | 'online' | 'offline' | 'bypassed' | 'out_of_sync';

function formatUptime(startedAt?: string): string {
  if (!startedAt) return '—';
  const ts = new Date(startedAt).getTime();
  if (Number.isNaN(ts)) return '—';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  return formatDuration(diffSec);
}

function parseUpstreamEndpoint(raw: string): { scheme: string; host: string; port: string; full: string } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { scheme: 'http', host: '—', port: '—', full: '' };
  }
  const normalized = trimmed.includes('://') ? trimmed : `http://${trimmed}`;
  try {
    const u = new URL(normalized);
    const scheme = u.protocol.replace(/:$/, '') || 'http';
    const port = u.port || (scheme === 'https' ? '443' : '80');
    return {
      scheme,
      host: u.hostname || trimmed,
      port,
      full: trimmed,
    };
  } catch {
    return { scheme: 'http', host: trimmed, port: '—', full: trimmed };
  }
}

export function ProxiesPage({ proxies, services, rulesetVersion, loading, onRefresh }: ProxiesPageProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<ProxyFilter>('all');
  const [busyAction, setBusyAction] = useState<Record<string, string>>({});
  const [confirmRemoveId, setConfirmRemoveId] = useState<string | null>(null);
  const [routeModalOpen, setRouteModalOpen] = useState(false);
  const [editingRoute, setEditingRoute] = useState<ServiceRoute | null>(null);
  const [editingIsOverride, setEditingIsOverride] = useState(false);
  const [deletingServiceId, setDeletingServiceId] = useState<string | null>(null);
  const [confirmDeleteServiceId, setConfirmDeleteServiceId] = useState<string | null>(null);
  const [editingIgnoredProxyId, setEditingIgnoredProxyId] = useState<string | null>(null);
  const [ignoredHeadersDraft, setIgnoredHeadersDraft] = useState('');

  const cpServiceMap = useMemo(() => {
    const map = new Map<string, ServiceRoute>();
    for (const s of services) {
      map.set(s.service_id, s);
    }
    return map;
  }, [services]);

  const openCreateRoute = () => {
    setEditingRoute(null);
    setEditingIsOverride(false);
    setRouteModalOpen(true);
  };

  const openEditRoute = (route: ServiceRoute, isOverride: boolean) => {
    setEditingRoute(route);
    setEditingIsOverride(isOverride);
    setRouteModalOpen(true);
  };

  const handleDeleteService = async (serviceId: string) => {
    setDeletingServiceId(serviceId);
    try {
      await api.deleteService(serviceId);
      setConfirmDeleteServiceId(null);
      notify(
        'info',
        t('proxies.toast.routeRemoved'),
        t('proxies.toast.routeRemovedDesc', { serviceId }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.routeRemoveFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setDeletingServiceId(null);
    }
  };

  const summary = useMemo(() => {
    let online = 0;
    let sseConnected = 0;
    let inSyncOnline = 0;
    let bypassed = 0;
    let totalL1Bytes = 0;
    let totalL1Items = 0;

    for (const p of proxies) {
      if (p.status === 'online') {
        online++;
        if (p.in_sync) inSyncOnline++;
      }
      if (p.sse_connected) sseConnected++;
      if (p.caching_disabled) bypassed++;
      totalL1Bytes += p.cache_l1_bytes ?? 0;
      totalL1Items += p.cache_l1_items ?? 0;
    }

    return { online, sseConnected, inSyncOnline, bypassed, totalL1Bytes, totalL1Items };
  }, [proxies]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return proxies.filter((p) => {
      if (statusFilter === 'online' && p.status !== 'online') return false;
      if (statusFilter === 'offline' && p.status !== 'offline') return false;
      if (statusFilter === 'bypassed' && !p.caching_disabled) return false;
      if (statusFilter === 'out_of_sync' && p.in_sync) return false;

      if (!q) return true;
      return (
        p.proxy_id.toLowerCase().includes(q) ||
        (p.listen_addr ?? '').toLowerCase().includes(q) ||
        (p.admin_addr ?? '').toLowerCase().includes(q) ||
        (p.service_ids ?? []).some((s) => s.toLowerCase().includes(q))
      );
    });
  }, [proxies, search, statusFilter]);

  const setProxyBusy = (proxyID: string, action: string | null) => {
    setBusyAction((prev) => {
      const next = { ...prev };
      if (action === null) {
        delete next[proxyID];
      } else {
        next[proxyID] = action;
      }
      return next;
    });
  };

  const handleToggleBypass = async (proxy: ProxyInfo) => {
    const nextDisabled = !proxy.caching_disabled;
    setProxyBusy(proxy.proxy_id, 'bypass');
    try {
      await api.updateProxy(proxy.proxy_id, { caching_disabled: nextDisabled });
      notify(
        nextDisabled ? 'info' : 'success',
        nextDisabled ? t('proxies.toast.bypassEnabled') : t('proxies.toast.cachingResumed'),
        nextDisabled
          ? t('proxies.toast.bypassDesc', { id: proxy.proxy_id })
          : t('proxies.toast.resumeDesc', { id: proxy.proxy_id }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.modeUpdateFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setProxyBusy(proxy.proxy_id, null);
    }
  };

  const handleFlushCache = async (proxy: ProxyInfo) => {
    setProxyBusy(proxy.proxy_id, 'flush');
    try {
      const res = await api.flushProxyCache(proxy.proxy_id);
      notify(
        'success',
        t('proxies.toast.flushDispatched'),
        t('proxies.toast.flushDesc', { id: proxy.proxy_id, epoch: res.flush_epoch }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.flushFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setProxyBusy(proxy.proxy_id, null);
    }
  };

  const handleResync = async (proxy: ProxyInfo) => {
    setProxyBusy(proxy.proxy_id, 'resync');
    try {
      const res = await api.resyncProxy(proxy.proxy_id);
      notify(
        'success',
        t('proxies.toast.resyncDispatched'),
        t('proxies.toast.resyncDesc', { id: proxy.proxy_id, version: res.ruleset_version }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.resyncFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setProxyBusy(proxy.proxy_id, null);
    }
  };

  const handleRemove = async (proxy: ProxyInfo) => {
    setProxyBusy(proxy.proxy_id, 'remove');
    try {
      await api.removeProxy(proxy.proxy_id);
      setConfirmRemoveId(null);
      notify(
        'info',
        t('proxies.toast.proxyRemoved'),
        proxy.status === 'online'
          ? t('proxies.toast.proxyRemovedOnline', { id: proxy.proxy_id })
          : t('proxies.toast.proxyRemovedOffline', { id: proxy.proxy_id }),
      );
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.proxyRemoveFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setProxyBusy(proxy.proxy_id, null);
    }
  };

  const handleSaveIgnoredHeaders = async (proxy: ProxyInfo) => {
    const parsed = ignoredHeadersDraft
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    setProxyBusy(proxy.proxy_id, 'ignored_headers');
    try {
      await api.updateProxy(proxy.proxy_id, { ignored_response_headers: parsed });
      setEditingIgnoredProxyId(null);
      notify('success', t('proxies.toast.ignoredHeadersSaved'), proxy.proxy_id);
      await onRefresh();
    } catch (err) {
      notify('error', t('proxies.toast.ignoredHeadersFailed'), err instanceof Error ? err.message : undefined);
    } finally {
      setProxyBusy(proxy.proxy_id, null);
    }
  };

  if (loading && proxies.length === 0) {
    return <LoadingPanel label={t('proxies.loading')} />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title={t('proxies.title')}
        subtitle={t('proxies.subtitle')}
        actions={
          <div className="flex items-center gap-2">
            <button type="button" onClick={openCreateRoute} className="btn-primary !py-1.5 text-xs">
              <Plus className="h-3.5 w-3.5" />
              {t('proxies.addUpstream')}
            </button>
            <span className="inline-flex items-center gap-1.5 rounded-full border border-slate-200 bg-surface-900 px-3 py-1 font-mono text-xs text-slate-600 dark:border-slate-800 dark:text-slate-300">
              <Activity className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
              {t('proxies.targetRuleset', { version: rulesetVersion })}
            </span>
          </div>
        }
      />

      {/* Summary KPI Strip */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <div className="card p-4">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>{t('proxies.kpi.onlineProxies')}</span>
            <Server className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="font-mono text-2xl font-bold text-slate-900 dark:text-slate-100">
              {summary.online}
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400">
              {t('proxies.kpi.registered', { count: proxies.length })}
            </span>
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            {t('proxies.kpi.streamingSse', { count: summary.sseConnected })}
          </p>
        </div>

        <div className="card p-4">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>{t('proxies.kpi.convergence')}</span>
            <CheckCircle2 className="h-4 w-4 text-sky-600 dark:text-sky-400" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="font-mono text-2xl font-bold text-slate-900 dark:text-slate-100">
              {summary.inSyncOnline}
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400">
              {t('proxies.kpi.onlineInSync', { count: summary.online })}
            </span>
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            {t('proxies.kpi.cpAtVersion', { version: rulesetVersion })}
          </p>
        </div>

        <div className="card p-4">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>{t('proxies.kpi.bypassMode')}</span>
            <ShieldAlert
              className={`h-4 w-4 ${
                summary.bypassed > 0
                  ? 'text-amber-600 dark:text-amber-400'
                  : 'text-slate-400 dark:text-slate-500'
              }`}
            />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="font-mono text-2xl font-bold text-slate-900 dark:text-slate-100">
              {summary.bypassed}
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400">
              {t(
                summary.bypassed === 1
                  ? 'proxies.kpi.proxyInOnlyModeSingle'
                  : 'proxies.kpi.proxyInOnlyModePlural',
              )}
            </span>
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            {summary.bypassed > 0
              ? t('proxies.kpi.bypassedDesc')
              : t('proxies.kpi.activeEvalDesc')}
          </p>
        </div>

        <div className="card p-4">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>{t('proxies.kpi.l1Footprint')}</span>
            <HardDrive className="h-4 w-4 text-cyan-600 dark:text-cyan-400" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="font-mono text-2xl font-bold text-slate-900 dark:text-slate-100">
              {formatBytes(summary.totalL1Bytes)}
            </span>
          </div>
          <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
            {t('proxies.kpi.cachedResponses', { count: formatNumber(summary.totalL1Items) })}
          </p>
        </div>
      </div>

      {/* Filter Toolbar */}
      <div className="card flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between">
        <div className="relative flex-1 sm:max-w-sm">
          <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('proxies.searchPlaceholder')}
            className="w-full rounded-lg border border-slate-200 bg-surface-950 py-1.5 pl-8 pr-3 text-xs text-slate-900 placeholder:text-slate-400 focus:border-sky-400 focus:outline-none focus:ring-2 focus:ring-sky-500/20 dark:border-slate-800 dark:text-slate-100 dark:placeholder:text-slate-500"
          />
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {(
            [
              { id: 'all', label: t('proxies.filter.all', { count: proxies.length }) },
              { id: 'online', label: t('proxies.filter.online', { count: summary.online }) },
              { id: 'offline', label: t('proxies.filter.offline', { count: proxies.length - summary.online }) },
              { id: 'bypassed', label: t('proxies.filter.bypassed', { count: summary.bypassed }) },
              { id: 'out_of_sync', label: t('proxies.filter.outOfSync') },
            ] as { id: ProxyFilter; label: string }[]
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setStatusFilter(tab.id)}
              className={`rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                statusFilter === tab.id
                  ? 'bg-sky-100 text-sky-900 ring-1 ring-sky-300 dark:bg-sky-500/20 dark:text-sky-200 dark:ring-sky-500/40'
                  : 'bg-surface-850 text-slate-600 hover:bg-slate-200/70 dark:bg-surface-950 dark:text-slate-400 dark:hover:bg-slate-800'
              }`}
            >
              {tab.label}
            </button>
          ))}
        </div>
      </div>

      {/* Proxy Cards */}
      {filtered.length === 0 ? (
        <EmptyState
          icon={Server}
          title={proxies.length === 0 ? t('proxies.emptyNoneTitle') : t('proxies.emptyFilterTitle')}
          description={
            proxies.length === 0
              ? t('proxies.emptyNoneDesc')
              : t('proxies.emptyFilterDesc')
          }
          action={
            proxies.length > 0 ? (
              <button
                type="button"
                onClick={() => {
                  setSearch('');
                  setStatusFilter('all');
                }}
                className="btn-secondary"
              >
                {t('common.resetFilters')}
              </button>
            ) : undefined
          }
        />
      ) : (
        <div className="space-y-3">
          {filtered.map((proxy) => {
            const busy = busyAction[proxy.proxy_id];
            const isOnline = proxy.status === 'online';
            const flushPending = proxy.flush_epoch > proxy.last_flush_epoch;
            const l1Pct =
              proxy.cache_l1_max_bytes > 0
                ? Math.min(100, (proxy.cache_l1_bytes / proxy.cache_l1_max_bytes) * 100)
                : 0;
            const confirmingRemove = confirmRemoveId === proxy.proxy_id;

            return (
              <div
                key={proxy.proxy_id}
                className={`card p-4 transition ${
                  proxy.caching_disabled
                    ? 'border-amber-300/80 dark:border-amber-500/40'
                    : !isOnline
                      ? 'opacity-80'
                      : ''
                }`}
              >
                {/* Top Header Row */}
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="flex flex-wrap items-center gap-2.5">
                    <div
                      className={`flex h-9 w-9 items-center justify-center rounded-xl border ${
                        isOnline
                          ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                          : 'border-slate-200 bg-slate-100 text-slate-500 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                      }`}
                    >
                      <Server className="h-4 w-4" />
                    </div>
                    <div>
                      <div className="flex flex-wrap items-center gap-2">
                        <h3 className="font-mono text-sm font-bold text-slate-900 dark:text-slate-100">
                          {proxy.proxy_id}
                        </h3>

                        {/* Online / Offline Badge */}
                        <span
                          className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium ${
                            isOnline
                              ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                              : 'border-slate-300 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
                          }`}
                        >
                          <span
                            className={`h-1.5 w-1.5 rounded-full ${
                              isOnline ? 'bg-emerald-500' : 'bg-slate-400'
                            }`}
                          />
                          {isOnline ? t('proxies.status.online') : t('proxies.status.offline')}
                        </span>

                        {/* Caching Active vs Bypass Badge */}
                        {proxy.caching_disabled ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-[11px] font-semibold text-amber-800 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-300">
                            <PauseCircle className="h-3 w-3" />
                            {t('proxies.status.bypassMode')}
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 rounded-full border border-sky-200 bg-sky-50 px-2 py-0.5 text-[11px] font-medium text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
                            <Radio className="h-3 w-3" />
                            {t('proxies.status.cachingActive')}
                          </span>
                        )}

                        {/* SSE vs Poll Badge */}
                        <span
                          className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium ${
                            proxy.sse_connected
                              ? 'border-cyan-200 bg-cyan-50 text-cyan-700 dark:border-cyan-500/35 dark:bg-cyan-500/15 dark:text-cyan-300'
                              : 'border-slate-200 bg-surface-850 text-slate-600 dark:border-slate-700 dark:bg-slate-800/70 dark:text-slate-400'
                          }`}
                        >
                          {proxy.sse_connected ? (
                            <>
                              <Wifi className="h-3 w-3" />
                              {t('proxies.status.ssePush')}
                            </>
                          ) : (
                            <>
                              <WifiOff className="h-3 w-3" />
                              {proxy.sync_mode ? `Sync: ${proxy.sync_mode}` : t('proxies.status.polling')}
                            </>
                          )}
                        </span>

                        {/* Ruleset Sync Badge */}
                        <span
                          className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium ${
                            proxy.in_sync
                              ? 'border-emerald-200 bg-emerald-50/70 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300'
                              : 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300'
                          }`}
                        >
                          {proxy.in_sync
                            ? t('proxies.status.inSync', { version: proxy.current_ruleset_version })
                            : t('proxies.status.behind', {
                                current: proxy.current_ruleset_version,
                                latest: proxy.latest_ruleset_version,
                              })}
                        </span>

                        {flushPending && (
                          <span className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-700 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300">
                            <Eraser className="h-3 w-3" />
                            {t('proxies.status.flushPending', { epoch: proxy.flush_epoch })}
                          </span>
                        )}
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                        <span className="inline-flex items-center gap-1">
                          <Clock className="h-3 w-3" />
                          {t('proxies.meta.lastSeen', { time: formatRelativeTime(proxy.last_seen, t) })}
                        </span>
                        {proxy.started_at && (
                          <span>{t('proxies.meta.uptime', { duration: formatUptime(proxy.started_at) })}</span>
                        )}
                        <span>{t('proxies.meta.syncs', { count: formatNumber(proxy.sync_count) })}</span>
                        {proxy.flush_epoch > 0 && (
                          <span>
                            {t('proxies.meta.flushes', {
                              last: proxy.last_flush_epoch,
                              epoch: proxy.flush_epoch,
                            })}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Management Actions */}
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void handleToggleBypass(proxy)}
                      className={
                        proxy.caching_disabled
                          ? 'btn-emerald !py-1.5 text-[11px]'
                          : 'btn !py-1.5 text-[11px] border border-amber-300 bg-amber-50 font-semibold text-amber-800 hover:bg-amber-100 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-300 dark:hover:bg-amber-500/25'
                      }
                      title={
                        proxy.caching_disabled
                          ? t('proxies.action.resumeTitle')
                          : t('proxies.action.bypassTitle')
                      }
                    >
                      {busy === 'bypass' ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : proxy.caching_disabled ? (
                        <PlayCircle className="h-3.5 w-3.5" />
                      ) : (
                        <PauseCircle className="h-3.5 w-3.5" />
                      )}
                      {proxy.caching_disabled ? t('proxies.action.resumeCaching') : t('proxies.action.bypassCaching')}
                    </button>

                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void handleFlushCache(proxy)}
                      className="btn-secondary !py-1.5 text-[11px]"
                      title={t('proxies.action.flushTitle')}
                    >
                      {busy === 'flush' ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <Eraser className="h-3.5 w-3.5" />
                      )}
                      {t('proxies.action.flushCache')}
                    </button>

                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void handleResync(proxy)}
                      className="btn-secondary !py-1.5 text-[11px]"
                      title={t('proxies.action.resyncTitle')}
                    >
                      <RefreshCw className={`h-3.5 w-3.5 ${busy === 'resync' ? 'animate-spin' : ''}`} />
                      {t('proxies.action.resync')}
                    </button>

                    {confirmingRemove ? (
                      <div className="inline-flex items-center gap-1 rounded-lg border border-rose-300 bg-rose-50 px-2 py-1 dark:border-rose-500/40 dark:bg-rose-950/40">
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => void handleRemove(proxy)}
                          className="text-[11px] font-semibold text-rose-700 hover:underline dark:text-rose-300"
                        >
                          {busy === 'remove' ? t('common.removing') : t('common.confirm')}
                        </button>
                        <span className="text-slate-400">·</span>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => setConfirmRemoveId(null)}
                          className="text-[11px] text-slate-600 hover:underline dark:text-slate-400"
                        >
                          {t('common.cancel')}
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => setConfirmRemoveId(proxy.proxy_id)}
                        className="btn !py-1.5 text-[11px] border border-slate-200 bg-surface-900 text-slate-500 hover:border-rose-300 hover:bg-rose-50 hover:text-rose-700 dark:border-slate-700 dark:bg-surface-900 dark:text-slate-400 dark:hover:border-rose-500/40 dark:hover:bg-rose-500/15 dark:hover:text-rose-300"
                        title={
                          isOnline
                            ? t('proxies.action.removeOnlineTitle')
                            : t('proxies.action.removeOfflineTitle')
                        }
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                        {t('common.remove')}
                      </button>
                    )}
                  </div>
                </div>

                {/* Details Grid */}
                <div className="mt-4 grid grid-cols-1 gap-3 border-t border-slate-200/80 pt-3.5 dark:border-slate-800/80 md:grid-cols-3">
                  {/* Network Endpoints */}
                  <div className="card-muted p-3">
                    <div className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                      {t('proxies.card.endpoints')}
                    </div>
                    <div className="mt-2 space-y-1 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-slate-500 dark:text-slate-400">{t('proxies.card.listen')}</span>
                        <span className="font-mono text-slate-800 dark:text-slate-200">
                          {proxy.listen_addr || '—'}
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-slate-500 dark:text-slate-400">{t('proxies.card.admin')}</span>
                        <span className="font-mono text-slate-800 dark:text-slate-200">
                          {proxy.admin_addr || '—'}
                        </span>
                      </div>
                    </div>
                  </div>

                  {/* Cache Usage */}
                  <div className="card-muted p-3">
                    <div className="flex items-center justify-between">
                      <span className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                        {t('proxies.card.cacheStorage')}
                      </span>
                      {proxy.cache_l2_enabled && (
                        <span className="inline-flex items-center gap-1 rounded bg-violet-100 px-1.5 py-0.5 text-[10px] font-semibold text-violet-700 dark:bg-violet-500/20 dark:text-violet-300">
                          <Database className="h-2.5 w-2.5" />
                          L2 Redis
                        </span>
                      )}
                    </div>
                    <div className="mt-2 flex items-baseline justify-between text-xs">
                      <span className="font-mono font-semibold text-slate-800 dark:text-slate-200">
                        {formatBytes(proxy.cache_l1_bytes)}
                        {proxy.cache_l1_max_bytes > 0 && (
                          <span className="font-normal text-slate-500 dark:text-slate-400">
                            {' '}
                            / {formatBytes(proxy.cache_l1_max_bytes)}
                          </span>
                        )}
                      </span>
                      <span className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                        {t('proxies.card.items', { count: formatNumber(proxy.cache_l1_items) })}
                      </span>
                    </div>
                    <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                      <div
                        className="h-full rounded-full bg-gradient-to-r from-sky-500 to-cyan-500 transition-all"
                        style={{ width: `${Math.max(l1Pct, proxy.cache_l1_bytes > 0 ? 2 : 0)}%` }}
                      />
                    </div>
                  </div>

                  {/* Active Upstreams / Routed Services */}
                  {(() => {
                    const activeRoutes = proxy.routes ?? [];
                    const hasDefault = Boolean(proxy.default_upstream);
                    const totalUpstreams =
                      activeRoutes.length + (hasDefault ? 1 : 0) || (proxy.service_ids?.length ?? 0);

                    return (
                      <div className="card-muted p-3">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                            {t('proxies.card.activeUpstreams', { count: totalUpstreams })}
                          </span>
                          <button
                            type="button"
                            onClick={openCreateRoute}
                            className="inline-flex items-center gap-1 text-[11px] font-medium text-sky-600 hover:text-sky-700 dark:text-sky-400 dark:hover:text-sky-300"
                          >
                            <Plus className="h-3 w-3" />
                            {t('proxies.card.add')}
                          </button>
                        </div>

                        {activeRoutes.length > 0 || hasDefault ? (
                          <div className="mt-2 space-y-1.5">
                            {activeRoutes.map((rt) => {
                              const isCPManaged = cpServiceMap.has(rt.service_id);
                              const ep = parseUpstreamEndpoint(rt.upstream);
                              return (
                                <div
                                  key={`${rt.service_id}-${rt.host ?? ''}-${rt.path_prefix ?? ''}`}
                                  className="flex items-center justify-between gap-2 rounded-lg border border-slate-200/70 bg-surface-900/70 px-2.5 py-2 text-xs dark:border-slate-800 dark:bg-surface-900/60"
                                >
                                  <div className="min-w-0 flex-1">
                                    <div className="flex flex-wrap items-center gap-1.5">
                                      <ServiceBadge serviceId={rt.service_id} />
                                      <span
                                        className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${
                                          isCPManaged
                                            ? 'bg-sky-100 text-sky-700 dark:bg-sky-500/20 dark:text-sky-300'
                                            : 'bg-slate-200/70 text-slate-600 dark:bg-slate-800 dark:text-slate-400'
                                        }`}
                                      >
                                        {isCPManaged ? 'CP' : t('proxies.card.static')}
                                      </span>
                                      {rt.path_prefix ? (
                                        <span className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                                          path: {rt.path_prefix}
                                          {rt.strip_prefix ? ' (strip)' : ''}
                                        </span>
                                      ) : (
                                        <span className="rounded bg-emerald-100/70 px-1.5 py-0.5 font-mono text-[10px] text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                                          {t('proxies.card.allPaths')}
                                        </span>
                                      )}
                                      {rt.host && (
                                        <span className="font-mono text-[10px] text-slate-500 dark:text-slate-400">
                                          match-host: {rt.host}
                                        </span>
                                      )}
                                    </div>
                                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px] text-slate-600 dark:text-slate-300">
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">host:</span> {ep.host}
                                      </span>
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">port:</span> {ep.port}
                                      </span>
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">scheme:</span> {ep.scheme}
                                      </span>
                                    </div>
                                  </div>
                                  <button
                                    type="button"
                                    onClick={() => openEditRoute(rt, !isCPManaged)}
                                    className="shrink-0 rounded-md border border-slate-200 bg-surface-900 px-2 py-1 text-[11px] font-medium text-slate-600 transition hover:border-sky-300 hover:text-sky-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-300 dark:hover:border-sky-500/50 dark:hover:text-sky-300"
                                    title={
                                      isCPManaged
                                        ? t('proxies.card.editCpRoute')
                                        : t('proxies.card.overrideStatic')
                                    }
                                  >
                                    <Pencil className="h-3 w-3" />
                                  </button>
                                </div>
                              );
                            })}
                            {hasDefault && (() => {
                              const defServiceId = proxy.default_service_id || 'default';
                              const defUpstream = proxy.default_upstream ?? '';
                              const ep = parseUpstreamEndpoint(defUpstream);
                              const isCPManaged = cpServiceMap.has(defServiceId);
                              return (
                                <div className="flex items-center justify-between gap-2 rounded-lg border border-slate-200/80 bg-surface-900/70 px-2.5 py-2 text-xs dark:border-slate-800 dark:bg-surface-900/60">
                                  <div className="min-w-0 flex-1">
                                    <div className="flex flex-wrap items-center gap-1.5">
                                      <ServiceBadge serviceId={defServiceId} />
                                      <span className="rounded bg-slate-200/80 px-1.5 py-0.5 text-[10px] font-medium text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                                        {t('proxies.card.default')}
                                      </span>
                                      <span className="rounded bg-emerald-100/70 px-1.5 py-0.5 font-mono text-[10px] text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                                        {t('proxies.card.allPaths')}
                                      </span>
                                    </div>
                                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px] text-slate-600 dark:text-slate-300">
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">host:</span> {ep.host}
                                      </span>
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">port:</span> {ep.port}
                                      </span>
                                      <span>
                                        <span className="text-slate-400 dark:text-slate-500">scheme:</span> {ep.scheme}
                                      </span>
                                    </div>
                                  </div>
                                  <button
                                    type="button"
                                    onClick={() =>
                                      openEditRoute(
                                        { service_id: defServiceId, upstream: defUpstream },
                                        !isCPManaged,
                                      )
                                    }
                                    className="shrink-0 rounded-md border border-slate-200 bg-surface-900 px-2 py-1 text-[11px] font-medium text-slate-600 transition hover:border-sky-300 hover:text-sky-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-300 dark:hover:border-sky-500/50 dark:hover:text-sky-300"
                                    title={t('proxies.card.overrideDefault')}
                                  >
                                    <Pencil className="h-3 w-3" />
                                  </button>
                                </div>
                              );
                            })()}
                          </div>
                        ) : (
                          <div className="mt-2 flex flex-wrap gap-1.5">
                            {proxy.service_ids && proxy.service_ids.length > 0 ? (
                              proxy.service_ids.map((svc) => <ServiceBadge key={svc} serviceId={svc} />)
                            ) : (
                              <span className="text-xs text-slate-500 dark:text-slate-400">
                                {t('proxies.card.noServices')}
                              </span>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })()}
                </div>

                {/* Per-Proxy Ignored Response Headers */}
                <div className="mt-3 card-muted p-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <span className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                        {t('proxies.card.ignoredRespHeaders')}
                      </span>
                      <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                        {t('proxies.card.ignoredRespHeadersHint')}
                      </p>
                    </div>
                    {editingIgnoredProxyId !== proxy.proxy_id && (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => {
                          setEditingIgnoredProxyId(proxy.proxy_id);
                          setIgnoredHeadersDraft((proxy.ignored_response_headers ?? []).join(', '));
                        }}
                        className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-surface-900 px-2 py-1 text-[11px] font-medium text-slate-600 transition hover:border-sky-300 hover:text-sky-700 dark:border-slate-700 dark:bg-surface-950 dark:text-slate-300 dark:hover:border-sky-500/50 dark:hover:text-sky-300"
                      >
                        <Pencil className="h-3 w-3" />
                        {t('common.edit')}
                      </button>
                    )}
                  </div>

                  {editingIgnoredProxyId === proxy.proxy_id ? (
                    <div className="mt-2 space-y-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={ignoredHeadersDraft}
                          onChange={(e) => setIgnoredHeadersDraft(e.target.value)}
                          placeholder={t('proxies.card.ignoredRespHeadersPlaceholder')}
                          className="input-field flex-1 font-mono text-xs"
                        />
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => void handleSaveIgnoredHeaders(proxy)}
                          className="btn-primary !py-1.5 text-[11px]"
                        >
                          {busy === 'ignored_headers' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <Save className="h-3.5 w-3.5" />
                          )}
                          {t('common.saveChanges')}
                        </button>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => setEditingIgnoredProxyId(null)}
                          className="btn-secondary !py-1.5 text-[11px]"
                        >
                          {t('common.cancel')}
                        </button>
                      </div>
                      <ObservedResponseHeadersPicker
                        headers={proxy.observed_response_headers ?? []}
                        selectedHeaders={parseHeaderList(ignoredHeadersDraft)}
                        disabled={Boolean(busy)}
                        onToggleHeader={(headerName, nextSelected) => {
                          setIgnoredHeadersDraft((prev) => toggleHeaderInRaw(prev, headerName, nextSelected));
                        }}
                        onSelectVolatile={(volatileNames) => {
                          setIgnoredHeadersDraft((prev) => mergeHeadersIntoRaw(prev, volatileNames));
                        }}
                      />
                    </div>
                  ) : (
                    <>
                      <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        {proxy.ignored_response_headers && proxy.ignored_response_headers.length > 0 ? (
                          proxy.ignored_response_headers.map((hdr) => (
                            <span
                              key={hdr}
                              className="rounded-md border border-amber-200 bg-amber-50 px-2 py-0.5 font-mono text-[11px] text-amber-800 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300"
                            >
                              {hdr}
                            </span>
                          ))
                        ) : (
                          <span className="text-xs text-slate-500 dark:text-slate-400">
                            {t('proxies.card.noIgnoredRespHeaders')}
                          </span>
                        )}
                      </div>
                      {proxy.observed_response_headers && proxy.observed_response_headers.length > 0 && (
                        <ObservedResponseHeadersPicker
                          headers={proxy.observed_response_headers}
                          selectedHeaders={proxy.ignored_response_headers ?? []}
                          disabled={Boolean(busy)}
                          onToggleHeader={(headerName, nextSelected) => {
                            const nextRaw = toggleHeaderInRaw(
                              (proxy.ignored_response_headers ?? []).join(', '),
                              headerName,
                              nextSelected,
                            );
                            setEditingIgnoredProxyId(proxy.proxy_id);
                            setIgnoredHeadersDraft(nextRaw);
                          }}
                          onSelectVolatile={(volatileNames) => {
                            const nextRaw = mergeHeadersIntoRaw(
                              (proxy.ignored_response_headers ?? []).join(', '),
                              volatileNames,
                            );
                            setEditingIgnoredProxyId(proxy.proxy_id);
                            setIgnoredHeadersDraft(nextRaw);
                          }}
                        />
                      )}
                    </>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Control Plane Managed Upstream Routes */}
      <div className="card overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 px-5 py-4 dark:border-slate-800">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-violet-100 text-violet-700 dark:bg-violet-500/20 dark:text-violet-300">
              <Network className="h-4 w-4" />
            </div>
            <div>
              <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                {t('proxies.routes.title')}
              </h3>
              <p className="text-xs text-slate-500 dark:text-slate-400">
                {t('proxies.routes.subtitle')}
              </p>
            </div>
          </div>
          <button type="button" onClick={openCreateRoute} className="btn-secondary !py-1.5 text-xs">
            <Plus className="h-3.5 w-3.5" />
            {t('proxies.routes.addRoute')}
          </button>
        </div>

        {services.length === 0 ? (
          <div className="px-5 py-8 text-center">
            <Globe className="mx-auto h-7 w-7 text-slate-400 dark:text-slate-600" />
            <p className="mt-2 text-xs font-medium text-slate-700 dark:text-slate-300">
              {t('proxies.routes.emptyTitle')}
            </p>
            <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
              {t('proxies.routes.emptyDesc')}
            </p>
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-surface-850/60 text-[11px] uppercase tracking-wider text-slate-500 dark:border-slate-800 dark:bg-surface-950/60 dark:text-slate-400">
                <tr>
                  <th className="px-5 py-3 font-semibold">{t('proxies.routes.col.serviceId')}</th>
                  <th className="px-4 py-3 font-semibold">{t('proxies.routes.col.upstreamUrl')}</th>
                  <th className="px-4 py-3 font-semibold">{t('proxies.routes.col.matchRule')}</th>
                  <th className="px-5 py-3 text-right font-semibold">{t('proxies.routes.col.actions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200/80 dark:divide-slate-800/80">
                {services.map((svc) => {
                  const isDeleting = deletingServiceId === svc.service_id;
                  return (
                    <tr
                      key={svc.service_id}
                      className="transition hover:bg-slate-50/70 dark:hover:bg-slate-800/30"
                    >
                      <td className="px-5 py-3">
                        <ServiceBadge serviceId={svc.service_id} />
                      </td>
                      <td className="px-4 py-3 font-mono text-slate-800 dark:text-slate-200">
                        {svc.upstream}
                      </td>
                      <td className="px-4 py-3 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {svc.host && (
                            <span className="rounded bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">
                              host: {svc.host}
                            </span>
                          )}
                          {svc.path_prefix && (
                            <span className="rounded bg-slate-100 px-1.5 py-0.5 dark:bg-slate-800">
                              prefix: {svc.path_prefix}
                            </span>
                          )}
                          {svc.strip_prefix && (
                            <span className="rounded bg-amber-100 px-1.5 py-0.5 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300">
                              {t('proxies.routes.stripPrefix')}
                            </span>
                          )}
                          {!svc.host && !svc.path_prefix && (
                            <span className="text-slate-400 dark:text-slate-500">{t('proxies.routes.catchAll')}</span>
                          )}
                        </div>
                      </td>
                      <td className="px-5 py-3 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => openEditRoute(svc, false)}
                            disabled={isDeleting}
                            className="btn-secondary !px-2.5 !py-1 text-[11px]"
                          >
                            <Pencil className="h-3 w-3" />
                            {t('common.edit')}
                          </button>
                          {confirmDeleteServiceId === svc.service_id ? (
                            <>
                              <button
                                type="button"
                                disabled={isDeleting}
                                onClick={() => void handleDeleteService(svc.service_id)}
                                className="btn !px-2.5 !py-1 text-[11px] border border-rose-300 bg-rose-600 font-semibold text-white hover:bg-rose-700"
                              >
                                {isDeleting ? <Loader2 className="h-3 w-3 animate-spin" /> : t('common.confirm')}
                              </button>
                              <button
                                type="button"
                                disabled={isDeleting}
                                onClick={() => setConfirmDeleteServiceId(null)}
                                className="btn-secondary !px-2 !py-1 text-[11px]"
                              >
                                {t('common.cancel')}
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              disabled={isDeleting}
                              onClick={() => setConfirmDeleteServiceId(svc.service_id)}
                              className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] text-slate-500 transition hover:bg-rose-50 hover:text-rose-600 dark:text-slate-400 dark:hover:bg-rose-500/15 dark:hover:text-rose-300"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                              {t('common.remove')}
                            </button>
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

      <ServiceRouteModal
        open={routeModalOpen}
        initial={editingRoute}
        isOverride={editingIsOverride}
        onClose={() => setRouteModalOpen(false)}
        onSaved={onRefresh}
      />
    </div>
  );
}
