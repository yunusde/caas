import { useMemo, useState } from 'react';
import {
  Activity,
  ArrowRight,
  Clock,
  Eraser,
  FlaskConical,
  HardDriveDownload,
  Loader2,
  Pencil,
  Plus,
  Radio,
  RefreshCw,
  Rocket,
  RotateCcw,
  Search,
  ShieldCheck,
  Trash2,
  TrendingDown,
  X,
  Zap,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import { api } from '../api/client';
import type { CacheRule, RuleWithStats, ServiceRoute } from '../api/types';
import { MethodBadge, PhaseBadge, ServiceBadge } from '../components/Badges';
import { RollbackModal } from '../components/RollbackModal';
import { RuleEditorModal } from '../components/RuleEditorModal';
import { EmptyState, LoadingPanel, SectionHeader } from '../components/States';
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

interface LiveRulesPageProps {
  rules: RuleWithStats[];
  rulesetVersion: number;
  services: ServiceRoute[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onInspectEndpoint: (target: EndpointLookup) => void;
}

export function LiveRulesPage({
  rules,
  rulesetVersion,
  services,
  loading,
  onRefresh,
  onInspectEndpoint,
}: LiveRulesPageProps) {
  const { notify } = useToast();
  const [phaseFilter, setPhaseFilter] = useState<'active' | 'live' | 'paused'>('active');
  const [search, setSearch] = useState('');
  const [createOpen, setCreateOpen] = useState(false);
  const [editingRule, setEditingRule] = useState<CacheRule | null>(null);
  const [rollbackRule, setRollbackRule] = useState<CacheRule | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [busyMap, setBusyMap] = useState<Record<string, string>>({});

  const availableServices = useMemo(() => {
    const set = new Set<string>();
    for (const s of services) set.add(s.service_id);
    for (const r of rules) set.add(r.rule.service_id);
    return Array.from(set).sort();
  }, [services, rules]);

  const activeRules = useMemo(() => {
    const q = search.trim().toLowerCase();
    return rules
      .filter((r) => {
        if (phaseFilter === 'active' && r.rule.phase !== 'live' && r.rule.phase !== 'paused') return false;
        if (phaseFilter === 'live' && r.rule.phase !== 'live') return false;
        if (phaseFilter === 'paused' && r.rule.phase !== 'paused') return false;
        if (q) {
          const hay = `${r.rule.method} ${r.rule.route_template} ${r.rule.path_pattern} ${r.rule.service_id}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .sort((a, b) => {
        if (a.rule.phase !== b.rule.phase) return a.rule.phase === 'live' ? -1 : 1;
        return b.stats.hit_l1 + b.stats.hit_l2 - (a.stats.hit_l1 + a.stats.hit_l2);
      });
  }, [rules, phaseFilter, search]);

  const liveCount = useMemo(() => rules.filter((r) => r.rule.phase === 'live').length, [rules]);
  const pausedCount = useMemo(() => rules.filter((r) => r.rule.phase === 'paused').length, [rules]);

  const handlePurge = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'purge' }));
    try {
      const res = await api.purgeRule(id);
      notify(
        'success',
        'Cache Purged Across Proxies',
        `${r.rule.route_template || r.rule.path_pattern} · purge_epoch=${res.purge_epoch} (ruleset v${res.ruleset_version})`,
      );
      await onRefresh();
    } catch (err) {
      notify('error', 'Purge failed', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handlePromote = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'promote' }));
    try {
      await api.promoteRule(id);
      notify('success', 'Rule Re-enabled to Live', `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`);
      await onRefresh();
    } catch (err) {
      notify('error', 'Promote failed', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDemoteToShadow = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'demote' }));
    try {
      const reason = r.rule.phase === 'live' ? 'manual_demote_to_shadow' : 'resume_shadow_validation';
      await api.rollbackRule(id, { target_phase: 'shadow', reason });
      notify(
        'info',
        r.rule.phase === 'live' ? 'Demoted to Shadow' : 'Moved to Shadow',
        `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern} is now validating silently in Shadow mode.`,
      );
      await onRefresh();
    } catch (err) {
      notify('error', 'Failed to move rule to Shadow', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDismissNotice = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'dismiss' }));
    try {
      await api.updateRule(id, { status_reason: '' });
      notify('info', 'Notice dismissed', `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`);
      await onRefresh();
    } catch (err) {
      notify('error', 'Failed to dismiss notice', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  const handleDelete = async (r: RuleWithStats) => {
    const id = r.rule.rule_id;
    setBusyMap((prev) => ({ ...prev, [id]: 'delete' }));
    try {
      await api.deleteRule(id);
      notify('info', 'Rule deleted', `${r.rule.method} ${r.rule.route_template || r.rule.path_pattern}`);
      setConfirmDeleteId(null);
      await onRefresh();
    } catch (err) {
      notify('error', 'Delete failed', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyMap((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
    }
  };

  if (loading && rules.length === 0) {
    return <LoadingPanel label="Loading live rules & guardrails…" />;
  }

  return (
    <div className="space-y-5">
      <SectionHeader
        title="Live Rules & Guardrails"
        subtitle={`Serving cached traffic on proxies (Ruleset v${rulesetVersion}) with continuous canary drift protection.`}
        actions={
          <button type="button" onClick={() => setCreateOpen(true)} className="btn-primary">
            <Plus className="h-3.5 w-3.5" />
            Create Manual Rule
          </button>
        }
      />

      {/* Filter Bar */}
      <div className="card flex flex-wrap items-center justify-between gap-3 p-3">
        <div className="flex items-center gap-1.5">
          {[
            { id: 'active' as const, label: 'All Live & Proxy', count: liveCount + pausedCount },
            { id: 'live' as const, label: 'Live', count: liveCount },
            { id: 'paused' as const, label: 'Proxy', count: pausedCount },
          ].map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setPhaseFilter(tab.id)}
              className={`rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                phaseFilter === tab.id
                  ? 'bg-sky-50 text-sky-700 ring-1 ring-sky-200 dark:bg-sky-500/20 dark:text-sky-300 dark:ring-sky-500/40'
                  : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-200'
              }`}
            >
              {tab.label}
              <span className="ml-1.5 rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:bg-slate-950/70 dark:text-slate-300">
                {tab.count}
              </span>
            </button>
          ))}
        </div>

        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400 dark:text-slate-500" />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search live rules…"
            className="input-field w-52 pl-8"
          />
        </div>
      </div>

      {activeRules.length === 0 ? (
        <EmptyState
          title="No Live or Proxy Rules"
          description="Promote a validated Shadow rule to Live, or create a manual caching rule directly to start offloading upstream services."
          icon={Radio}
          action={
            <button type="button" onClick={() => setCreateOpen(true)} className="btn-primary">
              <Plus className="h-3.5 w-3.5" />
              Create Manual Rule
            </button>
          }
        />
      ) : (
        <div className="space-y-4">
          {activeRules.map((item) => {
            const { rule, stats } = item;
            const busy = busyMap[rule.rule_id];
            const canaryTotal = stats.canary_match + stats.canary_mismatch + stats.canary_error;
            const maxDrift = rule.max_drift_rate > 0 ? rule.max_drift_rate : 0.05;
            const driftRatioToThreshold = Math.min(1, stats.canary_drift / maxDrift);
            const driftBarColor =
              stats.canary_drift >= maxDrift
                ? 'bg-rose-500'
                : driftRatioToThreshold >= 0.6
                  ? 'bg-amber-500'
                  : 'bg-emerald-500';
            const driftTextColor =
              stats.canary_drift >= maxDrift
                ? 'text-rose-600 dark:text-rose-300'
                : driftRatioToThreshold >= 0.6
                  ? 'text-amber-600 dark:text-amber-300'
                  : 'text-emerald-600 dark:text-emerald-300';

            return (
              <div key={rule.rule_id} className="card overflow-hidden">
                {/* Header */}
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 bg-surface-850/70 px-5 py-3.5 dark:border-slate-800/80 dark:bg-surface-850/60">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <MethodBadge method={rule.method} />
                    <button
                      type="button"
                      onClick={() =>
                        onInspectEndpoint({
                          serviceId: rule.service_id,
                          method: rule.method,
                          routeTemplate: rule.route_template || rule.path_pattern,
                        })
                      }
                      className="truncate text-left font-mono text-sm font-semibold text-slate-900 underline-offset-2 transition hover:text-sky-600 hover:underline dark:text-slate-100 dark:hover:text-sky-300"
                      title="Click to inspect endpoint telemetry, concrete keys, and recent requests"
                    >
                      {rule.route_template || rule.path_pattern}
                    </button>
                    <ServiceBadge serviceId={rule.service_id} />
                    <PhaseBadge phase={rule.phase} />
                    <span className="font-mono text-[10px] text-slate-500">
                      v{rule.version} · epoch {rule.purge_epoch}
                    </span>
                  </div>

                  {/* Action Buttons */}
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => handlePurge(item)}
                      className="btn-secondary"
                      title="Increment purge_epoch to invalidate cached entries immediately"
                    >
                      {busy === 'purge' ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <Eraser className="h-3.5 w-3.5 text-cyan-600 dark:text-cyan-400" />
                      )}
                      Purge Cache
                    </button>

                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => setEditingRule(rule)}
                      className="btn-secondary"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                      Edit TTL
                    </button>

                    {rule.phase === 'live' ? (
                      <>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => handleDemoteToShadow(item)}
                          className="btn border border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                          title="Demote rule from Live back to Shadow validation"
                        >
                          {busy === 'demote' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <FlaskConical className="h-3.5 w-3.5" />
                          )}
                          Demote to Shadow
                        </button>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => setRollbackRule(rule)}
                          className="btn-amber"
                          title="Switch to Proxy or rollback with an audit reason"
                        >
                          <RotateCcw className="h-3.5 w-3.5" />
                          Rollback / Proxy
                        </button>
                      </>
                    ) : (
                      <>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => handleDemoteToShadow(item)}
                          className="btn border border-indigo-200 bg-indigo-50 text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/35 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                          title="Resume rule in Shadow validation mode"
                        >
                          {busy === 'demote' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <FlaskConical className="h-3.5 w-3.5" />
                          )}
                          Move to Shadow
                        </button>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => handlePromote(item)}
                          className="btn-emerald"
                        >
                          {busy === 'promote' ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <Rocket className="h-3.5 w-3.5" />
                          )}
                          Promote to Live
                        </button>
                      </>
                    )}

                    {confirmDeleteId === rule.rule_id ? (
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => handleDelete(item)}
                          className="btn-danger"
                        >
                          Confirm
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteId(null)}
                          className="btn-ghost"
                        >
                          Cancel
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => setConfirmDeleteId(rule.rule_id)}
                        className="btn-ghost text-slate-500 hover:text-rose-600 dark:text-slate-400 dark:hover:text-rose-300"
                        title="Delete rule"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>
                </div>

                {/* Metrics Body */}
                <div className="grid grid-cols-1 gap-4 p-5 lg:grid-cols-12">
                  {/* Hit Rate & Latency */}
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:col-span-7">
                    <div className="card-muted p-3">
                      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">Hit Rate</p>
                      <p className="mt-1 font-mono text-base font-bold text-emerald-600 dark:text-emerald-300">
                        {formatRatePct(stats.hit_rate)}
                      </p>
                      <p className="mt-0.5 text-[10px] text-slate-500">
                        {formatNumber(stats.hit_l1 + stats.hit_l2)} hits
                      </p>
                    </div>

                    <div className="card-muted p-3">
                      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">L1 / L2 / Miss</p>
                      <p className="mt-1 font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
                        <span className="text-emerald-600 dark:text-emerald-300">{formatNumber(stats.hit_l1)}</span>
                        <span className="text-slate-400 dark:text-slate-600"> / </span>
                        <span className="text-cyan-600 dark:text-cyan-300">{formatNumber(stats.hit_l2)}</span>
                        <span className="text-slate-400 dark:text-slate-600"> / </span>
                        <span className="text-amber-600 dark:text-amber-300">{formatNumber(stats.miss)}</span>
                      </p>
                      <p className="mt-0.5 text-[10px] text-slate-500">Stale: {formatNumber(stats.stale)}</p>
                    </div>

                    <div className="card-muted p-3">
                      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">Avg Latency</p>
                      <p className="mt-1 font-mono text-base font-bold text-sky-600 dark:text-sky-300">
                        {formatLatency(stats.avg_latency_ms)}
                      </p>
                      <p className="mt-0.5 text-[10px] text-slate-500">Served response time</p>
                    </div>

                    <div className="card-muted p-3">
                      <p className="text-[10px] font-medium uppercase tracking-wider text-slate-500 dark:text-slate-400">TTL & SWR</p>
                      <p className="mt-1 font-mono text-sm font-bold text-slate-900 dark:text-slate-100">
                        {formatDuration(rule.ttl_seconds)}
                      </p>
                      <p className="mt-0.5 flex items-center gap-1 text-[10px] text-slate-500 dark:text-slate-400">
                        <RefreshCw
                          className={`h-2.5 w-2.5 ${
                            rule.enable_background_refresh ? 'text-sky-600 dark:text-sky-400' : 'text-slate-400 dark:text-slate-600'
                          }`}
                        />
                        {rule.enable_background_refresh
                          ? `SWR ${formatDuration(rule.refresh_interval_seconds)}`
                          : 'SWR Disabled'}
                      </p>
                    </div>
                  </div>

                  {/* Canary Drift Guardrail */}
                  <div className="card-muted flex flex-col justify-between p-3.5 lg:col-span-5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="flex items-center gap-1.5 text-[11px] font-semibold text-slate-800 dark:text-slate-200">
                        <ShieldCheck className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                        Live Canary Drift Guardrail
                      </span>
                      <span className={`font-mono text-xs font-bold ${driftTextColor}`}>
                        {formatRatePct(stats.canary_drift)}{' '}
                        <span className="font-normal text-slate-500">/ {formatRatePct(maxDrift)} max</span>
                      </span>
                    </div>

                    <div className="my-2.5 h-2 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                      <div
                        className={`h-full rounded-full transition-all duration-500 ${driftBarColor}`}
                        style={{
                          width: `${Math.max(stats.canary_drift > 0 ? 4 : 0, Math.min(100, driftRatioToThreshold * 100))}%`,
                        }}
                      />
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-slate-500 dark:text-slate-400">
                      <span>
                        {canaryTotal > 0 ? (
                          <>
                            <span className="font-mono text-emerald-600 dark:text-emerald-300">{stats.canary_match}</span> match ·{' '}
                            <span className="font-mono text-rose-600 dark:text-rose-300">{stats.canary_mismatch}</span> drift ·{' '}
                            <span className="font-mono text-amber-600 dark:text-amber-300">{stats.canary_error}</span> err
                          </>
                        ) : (
                          'Awaiting canary samples…'
                        )}
                      </span>
                      <span className="font-mono text-slate-500">
                        Rate {formatRatePct(rule.canary_sample_rate)} · Stale-if-Err {formatDuration(rule.stale_if_error_seconds)}
                      </span>
                    </div>
                  </div>
                </div>

                {/* Realized Benefits Strip */}
                <div className="flex flex-wrap items-center gap-2 border-t border-emerald-200/75 bg-emerald-50/50 px-5 py-2.5 dark:border-emerald-500/20 dark:bg-emerald-950/20">
                  <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold text-emerald-800 dark:text-emerald-300">
                    <TrendingDown className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                    Realized Benefits
                  </span>

                  <div className="flex flex-wrap items-center gap-2 text-[11px]">
                    <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-200/80 bg-white/90 px-2.5 py-0.5 text-slate-700 dark:border-emerald-500/25 dark:bg-surface-900/80 dark:text-slate-300">
                      <Zap className="h-3 w-3 text-emerald-600 dark:text-emerald-400" />
                      <span className="text-slate-500 dark:text-slate-400">Requests Saved:</span>
                      <strong className="font-mono font-semibold text-emerald-700 dark:text-emerald-300">
                        {formatNumber(stats.requests_saved)}
                      </strong>
                      <span className="text-[10px] text-slate-500 dark:text-slate-400">upstream calls avoided</span>
                    </span>

                    <span className="inline-flex items-center gap-1.5 rounded-full border border-sky-200/80 bg-white/90 px-2.5 py-0.5 text-slate-700 dark:border-sky-500/25 dark:bg-surface-900/80 dark:text-slate-300">
                      <Clock className="h-3 w-3 text-sky-600 dark:text-sky-400" />
                      <span className="text-slate-500 dark:text-slate-400">Total Time Saved:</span>
                      <strong className="font-mono font-semibold text-sky-700 dark:text-sky-300">
                        {formatTimeSaved(stats.total_time_saved_ms)}
                      </strong>
                    </span>

                    <span className="inline-flex items-center gap-1.5 rounded-full border border-cyan-200/80 bg-white/90 px-2.5 py-0.5 text-slate-700 dark:border-cyan-500/25 dark:bg-surface-900/80 dark:text-slate-300">
                      <HardDriveDownload className="h-3 w-3 text-cyan-600 dark:text-cyan-400" />
                      <span className="text-slate-500 dark:text-slate-400">Bandwidth Offloaded:</span>
                      <strong className="font-mono font-semibold text-cyan-700 dark:text-cyan-300">
                        {formatBytes(stats.bytes_saved)}
                      </strong>
                    </span>

                    {stats.baseline_upstream_ms > 0 && (
                      <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-200/80 bg-white/90 px-2.5 py-0.5 text-slate-700 dark:border-emerald-500/25 dark:bg-surface-900/80 dark:text-slate-300">
                        <span className="text-slate-500 dark:text-slate-400">Latency Drop:</span>
                        <span className="inline-flex items-center gap-1 font-mono font-semibold">
                          <span className="text-slate-600 dark:text-slate-400">
                            {formatLatency(stats.baseline_upstream_ms)}
                          </span>
                          <ArrowRight className="h-3 w-3 text-emerald-600 dark:text-emerald-400" />
                          <span className="text-emerald-700 dark:text-emerald-300">
                            {formatLatency(stats.avg_hit_latency_ms)}
                          </span>
                        </span>
                        {stats.baseline_upstream_ms > stats.avg_hit_latency_ms && (
                          <span className="rounded bg-emerald-100 px-1 py-0.2 font-mono text-[10px] font-semibold text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-300">
                            -{(((stats.baseline_upstream_ms - stats.avg_hit_latency_ms) / stats.baseline_upstream_ms) * 100).toFixed(0)}%
                          </span>
                        )}
                      </span>
                    )}
                  </div>
                </div>

                {/* Footer Metadata */}
                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-200 bg-surface-850/40 px-5 py-2 text-[11px] text-slate-500 dark:border-slate-800/60 dark:bg-surface-950/40">
                  <div className="flex flex-wrap items-center gap-3 font-mono">
                    <span>Pattern: {rule.path_pattern}</span>
                    {rule.cache_key_headers && rule.cache_key_headers.length > 0 && (
                      <span>Vary: {rule.cache_key_headers.join(', ')}</span>
                    )}
                    {rule.include_request_body === false ? (
                      <span>Body: ignored</span>
                    ) : rule.cache_key_body_fields && rule.cache_key_body_fields.length > 0 ? (
                      <span>Body: {rule.cache_key_body_fields.join(', ')}</span>
                    ) : rule.method !== 'GET' && rule.method !== 'HEAD' ? (
                      <span>Body: canonical hash</span>
                    ) : null}
                    {rule.status_reason && (
                      <span className="inline-flex items-center gap-1 rounded border border-amber-200/80 bg-amber-50/80 px-1.5 py-0.5 font-sans text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-400" title={rule.status_reason}>
                        <span>{describeStatusReason(rule.status_reason).title}</span>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => void handleDismissNotice(item)}
                          className="rounded p-0.5 text-amber-600/80 hover:bg-amber-200/60 hover:text-amber-900 disabled:opacity-40 dark:text-amber-300/80 dark:hover:bg-amber-500/20 dark:hover:text-amber-100"
                          title="Dismiss message"
                          aria-label="Dismiss message"
                        >
                          {busy === 'dismiss' ? <Loader2 className="h-2.5 w-2.5 animate-spin" /> : <X className="h-2.5 w-2.5" />}
                        </button>
                      </span>
                    )}
                  </div>
                  <span className="flex items-center gap-1">
                    <Activity className="h-3 w-3" />
                    Updated {formatRelativeTime(stats.updated_at || rule.updated_at)}
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      )}

      <RuleEditorModal
        open={createOpen}
        mode="create"
        availableServices={availableServices}
        onClose={() => setCreateOpen(false)}
        onSaved={() => {
          void onRefresh();
        }}
      />

      <RuleEditorModal
        open={editingRule !== null}
        mode="edit"
        initialRule={editingRule}
        availableServices={availableServices}
        onClose={() => setEditingRule(null)}
        onSaved={() => {
          void onRefresh();
        }}
      />

      <RollbackModal
        rule={rollbackRule}
        onClose={() => setRollbackRule(null)}
        onRolledBack={() => {
          void onRefresh();
        }}
      />
    </div>
  );
}
