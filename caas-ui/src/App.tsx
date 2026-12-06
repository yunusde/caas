import { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  Box,
  Compass,
  FlaskConical,
  History,
  LayoutDashboard,
  Moon,
  Pause,
  Play,
  Radio,
  RefreshCw,
  Server,
  ShieldAlert,
  Sparkles,
  Sun,
  Wifi,
  WifiOff,
} from 'lucide-react';
import { api } from './api/client';
import type {
  CircuitBreakerEvent,
  EndpointProfile,
  OverviewStats,
  ProxyInfo,
  RuleWithStats,
  RulesetHistoryEntry,
  ServiceRoute,
  Suggestion,
} from './api/types';
import { EmergencyPauseModal } from './components/EmergencyPauseModal';
import { EndpointDetailDrawer } from './components/EndpointDetailDrawer';
import { ErrorBanner } from './components/States';
import { ThemeProvider, useTheme } from './context/ThemeContext';
import { ToastProvider, useToast } from './context/ToastContext';
import { usePolling } from './hooks/usePolling';
import { EndpointsPage } from './pages/EndpointsPage';
import { LiveRulesPage } from './pages/LiveRulesPage';
import { OverviewPage, type NavTab, type OverviewTrendPoint } from './pages/OverviewPage';
import { ProxiesPage } from './pages/ProxiesPage';
import { RulesetHistoryPage } from './pages/RulesetHistoryPage';
import { ShadowPage } from './pages/ShadowPage';
import { SuggestionsPage } from './pages/SuggestionsPage';
import { formatClockTime } from './utils/format';

export interface EndpointLookup {
  endpointId?: string;
  serviceId?: string;
  method?: string;
  routeTemplate?: string;
}

interface DashboardSnapshot {
  overview: OverviewStats;
  proxies: ProxyInfo[];
  services: ServiceRoute[];
  endpoints: EndpointProfile[];
  suggestions: Suggestion[];
  rules: RuleWithStats[];
  rulesetVersion: number;
  rulesetHistory: RulesetHistoryEntry[];
  breakerEvents: CircuitBreakerEvent[];
}

function DashboardShell() {
  const { isDark, toggleTheme } = useTheme();
  const { notify } = useToast();
  const [activeTab, setActiveTab] = useState<NavTab>('overview');
  const [pollingEnabled, setPollingEnabled] = useState(true);
  const [trendHistory, setTrendHistory] = useState<OverviewTrendPoint[]>([]);
  const [inspectedEndpointId, setInspectedEndpointId] = useState<string | null>(null);
  const [emergencyPauseOpen, setEmergencyPauseOpen] = useState(false);
  const [focusAlertsToken, setFocusAlertsToken] = useState(0);

  const fetchSnapshot = useCallback(async (): Promise<DashboardSnapshot> => {
    const [overview, proxiesRes, services, endpoints, suggestions, rulesRes, breakerEvents, historyRes] =
      await Promise.all([
        api.getOverview(),
        api.getProxies(),
        api.getServices(),
        api.getEndpoints(),
        api.getSuggestions(),
        api.getRules(),
        api.getBreakerEvents(),
        api.getRulesetHistory({ limit: 150 }),
      ]);

    return {
      overview,
      proxies: proxiesRes.proxies,
      services,
      endpoints,
      suggestions,
      rules: rulesRes.rules,
      rulesetVersion: rulesRes.ruleset_version,
      rulesetHistory: historyRes.entries,
      breakerEvents,
    };
  }, []);

  const { data, error, loading, refreshing, lastUpdated, refresh } = usePolling(
    fetchSnapshot,
    3000,
    pollingEnabled,
  );

  // Append rolling trend point whenever fresh overview telemetry arrives
  useEffect(() => {
    if (!data?.overview || !lastUpdated) return;
    const ov = data.overview;
    const point: OverviewTrendPoint = {
      time: formatClockTime(lastUpdated),
      hitRatePct: Number((ov.overall_hit_rate * 100).toFixed(1)),
      hits: ov.total_cache_hits,
      misses: ov.total_cache_misses,
      savedReqMin: Number(ov.estimated_saved_req_per_min.toFixed(1)),
    };
    setTrendHistory((prev) => {
      if (prev.length > 0 && prev[prev.length - 1].time === point.time) {
        return prev;
      }
      return [...prev.slice(-29), point];
    });
  }, [data?.overview, lastUpdated]);

  const overview = data?.overview ?? null;
  const proxies = data?.proxies ?? [];
  const services = data?.services ?? [];
  const endpoints = data?.endpoints ?? [];
  const suggestions = data?.suggestions ?? [];
  const rules = data?.rules ?? [];
  const rulesetVersion = data?.rulesetVersion ?? 0;
  const rulesetHistory = data?.rulesetHistory ?? [];
  const breakerEvents = data?.breakerEvents ?? [];

  const pendingCount = overview?.pending_suggestions ?? suggestions.filter((s) => s.status === 'pending').length;
  const shadowCount = overview?.shadow_rules_count ?? rules.filter((r) => r.rule.phase === 'shadow').length;
  const liveCount = overview?.live_rules_count ?? rules.filter((r) => r.rule.phase === 'live').length;

  // Count only rules currently demoted by the circuit breaker (still in shadow/paused with a status_reason).
  const activeBreakerRuleIds = new Set(
    rules
      .filter((r) => r.rule.phase !== 'live' && Boolean(r.rule.status_reason))
      .map((r) => r.rule.rule_id),
  );
  const allBreakerEvents = [...breakerEvents, ...(overview?.recent_breaker_events ?? [])];
  const breakerCount = new Set(
    allBreakerEvents.filter((ev) => activeBreakerRuleIds.has(ev.rule_id)).map((ev) => ev.rule_id),
  ).size;

  const handleInspectEndpoint = useCallback(
    (target: EndpointLookup) => {
      if (target.endpointId) {
        setInspectedEndpointId(target.endpointId);
        return;
      }
      const normRoute = (target.routeTemplate ?? '').trim();
      const normMethod = (target.method ?? '').toUpperCase();
      const match =
        endpoints.find(
          (ep) =>
            (!target.serviceId || ep.service_id === target.serviceId) &&
            (!normMethod || ep.method.toUpperCase() === normMethod) &&
            ep.route_template === normRoute,
        ) ??
        endpoints.find(
          (ep) =>
            (!target.serviceId || ep.service_id === target.serviceId) &&
            ep.route_template === normRoute,
        ) ??
        endpoints.find((ep) => ep.route_template === normRoute);

      if (match) {
        setInspectedEndpointId(match.id);
      } else {
        notify(
          'info',
          'No endpoint profile observed yet',
          normRoute
            ? `Send traffic to ${normRoute} through caas-proxy to inspect live telemetry.`
            : 'Send traffic through caas-proxy to inspect endpoint telemetry.',
        );
      }
    },
    [endpoints, notify],
  );

  const navItems: {
    id: NavTab;
    label: string;
    icon: typeof LayoutDashboard;
    badge?: number;
    badgeTone?: 'sky' | 'indigo' | 'emerald' | 'slate';
  }[] = [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard },
    { id: 'suggestions', label: 'Suggestions Inbox', icon: Sparkles, badge: pendingCount, badgeTone: 'sky' },
    { id: 'shadow', label: 'Shadow Validation', icon: FlaskConical, badge: shadowCount, badgeTone: 'indigo' },
    { id: 'live', label: 'Live Rules', icon: Radio, badge: liveCount, badgeTone: 'emerald' },
    { id: 'endpoints', label: 'Endpoints Explorer', icon: Compass, badge: endpoints.length, badgeTone: 'slate' },
    {
      id: 'proxies',
      label: 'Connected Proxies',
      icon: Server,
      badge: overview?.connected_proxies ?? proxies.filter((p) => p.status === 'online').length,
      badgeTone: 'emerald',
    },
    { id: 'history', label: 'Ruleset History', icon: History, badge: rulesetHistory.length, badgeTone: 'slate' },
  ];

  const isConnected = error === null && (data !== null || loading);

  return (
    <div className="flex min-h-screen bg-surface-950 text-slate-900 dark:text-slate-100">
      {/* Sidebar */}
      <aside className="sticky top-0 hidden h-screen w-64 shrink-0 flex-col border-r border-slate-200 bg-surface-900 dark:border-slate-800/90 dark:bg-surface-900/95 lg:flex">
        {/* Brand */}
        <div className="flex items-center gap-3 border-b border-slate-200 px-5 py-4 dark:border-slate-800/80">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-sky-500 to-cyan-600 text-white shadow-md shadow-sky-500/20 dark:from-sky-400 dark:to-cyan-600 dark:text-slate-950">
            <Box className="h-5 w-5 stroke-[2.25]" />
          </div>
          <div>
            <div className="flex items-center gap-1.5">
              <span className="text-sm font-bold tracking-tight text-slate-900 dark:text-slate-100">CaaS</span>
              <span className="rounded bg-sky-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-sky-700 dark:bg-sky-500/15 dark:text-sky-300">
                v1
              </span>
            </div>
            <p className="text-[11px] text-slate-500 dark:text-slate-400">Adaptive Cache Control Plane</p>
          </div>
        </div>

        {/* Navigation */}
        <nav className="flex-1 space-y-1 px-3 py-4">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = activeTab === item.id;
            const badgeClass = {
              sky: 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-500/20 dark:text-sky-300 dark:border-sky-500/30',
              indigo: 'bg-indigo-50 text-indigo-700 border-indigo-200 dark:bg-indigo-500/20 dark:text-indigo-300 dark:border-indigo-500/30',
              emerald: 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-500/20 dark:text-emerald-300 dark:border-emerald-500/30',
              slate: 'bg-slate-100 text-slate-600 border-slate-200 dark:bg-slate-800 dark:text-slate-300 dark:border-slate-700',
            }[item.badgeTone ?? 'slate'];

            return (
              <button
                key={item.id}
                type="button"
                onClick={() => setActiveTab(item.id)}
                className={`flex w-full items-center justify-between rounded-xl px-3 py-2.5 text-left text-xs font-medium transition ${
                  active
                    ? 'bg-sky-50 text-sky-900 ring-1 ring-sky-200 dark:bg-sky-500/15 dark:text-sky-200 dark:ring-sky-500/35'
                    : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800/70 dark:hover:text-slate-100'
                }`}
              >
                <span className="flex items-center gap-2.5">
                  <Icon
                    className={`h-4 w-4 ${
                      active ? 'text-sky-600 dark:text-sky-400' : 'text-slate-400 dark:text-slate-500'
                    }`}
                  />
                  {item.label}
                </span>
                {item.badge !== undefined && item.badge > 0 && (
                  <span
                    className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold ${badgeClass}`}
                  >
                    {item.badge}
                  </span>
                )}
              </button>
            );
          })}
        </nav>

        {/* Breaker Alert Indicator */}
        {breakerCount > 0 && (
          <div className="mx-3 mb-3 rounded-xl border border-rose-200 bg-rose-50 p-3 dark:border-rose-500/35 dark:bg-rose-950/30">
            <div className="flex items-center gap-2 text-xs font-semibold text-rose-700 dark:text-rose-300">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>{breakerCount} Circuit-Breaker Alert{breakerCount > 1 ? 's' : ''}</span>
            </div>
            <p className="mt-1 text-[11px] text-rose-700/80 dark:text-rose-200/80">
              Live rule drift triggered auto-demotion.
            </p>
            <button
              type="button"
              onClick={() => {
                setActiveTab('overview');
                setFocusAlertsToken((n) => n + 1);
              }}
              className="mt-2 text-[11px] font-semibold text-rose-700 underline-offset-2 hover:underline dark:text-rose-300"
            >
              Inspect alerts →
            </button>
          </div>
        )}

        {/* Sidebar Footer */}
        <div className="border-t border-slate-200 px-4 py-3 text-[11px] text-slate-500 dark:border-slate-800/80 dark:text-slate-400">
          <button
            type="button"
            onClick={() => setActiveTab('history')}
            className="flex w-full items-center justify-between rounded-md py-0.5 text-left transition hover:text-sky-600 dark:hover:text-sky-300"
            title="View Ruleset History"
          >
            <span className="flex items-center gap-1.5">
              <Activity className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
              Ruleset Version
            </span>
            <span className="font-mono font-semibold text-slate-900 dark:text-slate-200">v{rulesetVersion}</span>
          </button>
          <button
            type="button"
            onClick={() => setActiveTab('proxies')}
            className="mt-1.5 flex w-full items-center justify-between rounded-md py-0.5 text-left transition hover:text-emerald-600 dark:hover:text-emerald-300"
            title="Manage Connected Proxies"
          >
            <span>Connected Proxies</span>
            <span className="font-mono font-semibold text-emerald-600 dark:text-emerald-300">
              {overview?.connected_proxies ?? 0}
            </span>
          </button>
        </div>
      </aside>

      {/* Main Content Area */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top Bar */}
        <header className="sticky top-0 z-30 border-b border-slate-200 bg-surface-900/95 px-4 py-3 backdrop-blur dark:border-slate-800/90 dark:bg-surface-900/90 lg:px-8">
          <div className="flex flex-wrap items-center justify-between gap-3">
            {/* Mobile Brand + Nav */}
            <div className="flex items-center gap-3 lg:hidden">
              <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-600 text-white dark:bg-sky-500 dark:text-slate-950">
                <Box className="h-4 w-4" />
              </div>
              <span className="text-sm font-bold text-slate-900 dark:text-slate-100">CaaS</span>
            </div>

            {/* Connection & Status */}
            <div className="flex flex-wrap items-center gap-2.5 text-xs">
              <span
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium ${
                  isConnected
                    ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/10 dark:text-emerald-300'
                    : 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-300'
                }`}
              >
                {isConnected ? <Wifi className="h-3 w-3" /> : <WifiOff className="h-3 w-3" />}
                {isConnected ? 'Control Plane Online' : 'Disconnected'}
              </span>

              <button
                type="button"
                onClick={() => setActiveTab('history')}
                className="hidden rounded-full border border-slate-200 bg-surface-850 px-2.5 py-1 font-mono text-[11px] text-slate-600 transition hover:border-sky-300 hover:text-sky-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400 dark:hover:border-sky-500/40 dark:hover:text-sky-300 sm:inline-flex"
                title="View Ruleset History"
              >
                Ruleset v{rulesetVersion}
              </button>

              {lastUpdated && (
                <span className="hidden text-[11px] text-slate-500 md:inline">
                  Updated {formatClockTime(lastUpdated)}
                </span>
              )}
            </div>

            {/* Emergency Kill-Switch, Theme, Polling & Refresh Controls */}
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={liveCount + shadowCount === 0}
                onClick={() => setEmergencyPauseOpen(true)}
                className="btn !py-1.5 text-[11px] border border-rose-300 bg-rose-50 font-semibold text-rose-700 hover:bg-rose-100 disabled:cursor-not-allowed disabled:opacity-45 dark:border-rose-500/45 dark:bg-rose-500/15 dark:text-rose-300 dark:hover:bg-rose-500/25"
                title={
                  liveCount + shadowCount > 0
                    ? `Emergency pause all ${liveCount + shadowCount} active rules`
                    : 'No active rules to pause'
                }
              >
                <AlertOctagon className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">Pause All</span>
                {liveCount + shadowCount > 0 && (
                  <span className="rounded bg-rose-200/80 px-1 py-0.2 font-mono text-[10px] text-rose-900 dark:bg-rose-500/30 dark:text-rose-100">
                    {liveCount + shadowCount}
                  </span>
                )}
              </button>
              <button
                type="button"
                onClick={toggleTheme}
                className="btn-secondary !py-1.5 text-[11px]"
                title={isDark ? 'Switch to light theme' : 'Switch to dark theme'}
                aria-label={isDark ? 'Switch to light theme' : 'Switch to dark theme'}
              >
                {isDark ? (
                  <>
                    <Sun className="h-3.5 w-3.5 text-amber-400" />
                    <span className="hidden sm:inline">Light</span>
                  </>
                ) : (
                  <>
                    <Moon className="h-3.5 w-3.5 text-indigo-600" />
                    <span className="hidden sm:inline">Dark</span>
                  </>
                )}
              </button>

              <button
                type="button"
                onClick={() => setPollingEnabled((v) => !v)}
                className={`btn !py-1.5 text-[11px] ${
                  pollingEnabled
                    ? 'border border-emerald-200 bg-emerald-50 text-emerald-700 hover:bg-emerald-100 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300 dark:hover:bg-emerald-500/25'
                    : 'border border-amber-200 bg-amber-50 text-amber-800 hover:bg-amber-100 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-300 dark:hover:bg-amber-500/25'
                }`}
                title={pollingEnabled ? 'Pause 3s live polling' : 'Resume 3s live polling'}
              >
                {pollingEnabled ? (
                  <>
                    <Pause className="h-3 w-3" />
                    Live 3s
                  </>
                ) : (
                  <>
                    <Play className="h-3 w-3" />
                    Paused
                  </>
                )}
              </button>

              <button
                type="button"
                onClick={() => void refresh()}
                disabled={refreshing}
                className="btn-secondary !py-1.5 text-[11px]"
                title="Refresh now"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin text-sky-600 dark:text-sky-400' : ''}`} />
                Refresh
              </button>
            </div>
          </div>

          {/* Mobile Tab Strip */}
          <div className="mt-3 flex gap-1.5 overflow-x-auto pb-1 lg:hidden">
            {navItems.map((item) => {
              const active = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setActiveTab(item.id)}
                  className={`shrink-0 rounded-lg px-2.5 py-1.5 text-xs font-medium transition ${
                    active
                      ? 'bg-sky-100 text-sky-900 ring-1 ring-sky-300 dark:bg-sky-500/20 dark:text-sky-200 dark:ring-sky-500/40'
                      : 'bg-surface-850 text-slate-600 dark:bg-surface-950 dark:text-slate-400'
                  }`}
                >
                  {item.label}
                  {item.badge !== undefined && item.badge > 0 ? ` (${item.badge})` : ''}
                </button>
              );
            })}
          </div>
        </header>

        {/* Page Content */}
        <main className="mx-auto w-full max-w-7xl flex-1 space-y-5 px-4 py-6 lg:px-8">
          {error && <ErrorBanner message={error} onRetry={() => void refresh()} />}

          {activeTab === 'overview' && (
            <OverviewPage
              overview={overview}
              rules={rules}
              endpoints={endpoints}
              breakerEvents={breakerEvents}
              trendHistory={trendHistory}
              loading={loading}
              focusAlertsToken={focusAlertsToken}
              onRefresh={refresh}
              onNavigate={setActiveTab}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'suggestions' && (
            <SuggestionsPage
              suggestions={suggestions}
              endpoints={endpoints}
              loading={loading}
              onRefresh={refresh}
              onNavigateToShadow={() => setActiveTab('shadow')}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'shadow' && (
            <ShadowPage
              rules={rules}
              loading={loading}
              onRefresh={refresh}
              onNavigateToSuggestions={() => setActiveTab('suggestions')}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'live' && (
            <LiveRulesPage
              rules={rules}
              rulesetVersion={rulesetVersion}
              services={services}
              loading={loading}
              onRefresh={refresh}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'endpoints' && (
            <EndpointsPage
              endpoints={endpoints}
              loading={loading}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'proxies' && (
            <ProxiesPage
              proxies={proxies}
              services={services}
              rulesetVersion={rulesetVersion}
              loading={loading}
              onRefresh={refresh}
            />
          )}

          {activeTab === 'history' && (
            <RulesetHistoryPage
              entries={rulesetHistory}
              rulesetVersion={rulesetVersion}
              loading={loading}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}
        </main>
      </div>

      <EndpointDetailDrawer
        endpointId={inspectedEndpointId}
        onClose={() => setInspectedEndpointId(null)}
        onActionComplete={() => {
          void refresh();
        }}
      />

      <EmergencyPauseModal
        open={emergencyPauseOpen}
        rules={rules}
        onClose={() => setEmergencyPauseOpen(false)}
        onPaused={() => {
          void refresh();
        }}
      />
    </div>
  );
}

export default function App() {
  return (
    <ThemeProvider>
      <ToastProvider>
        <DashboardShell />
      </ToastProvider>
    </ThemeProvider>
  );
}
