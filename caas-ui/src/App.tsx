import { useCallback, useEffect, useRef, useState } from 'react';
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
  Workflow,
} from 'lucide-react';
import { api } from './api/client';
import type {
  AuthSafety,
  CircuitBreakerEvent,
  EndpointProfile,
  OverviewStats,
  ProxyInfo,
  ProxyStatus,
  RuleWithStats,
  RulesetHistoryEntry,
  ServiceRoute,
  Suggestion,
} from './api/types';
import { EmergencyPauseModal } from './components/EmergencyPauseModal';
import { EndpointDetailDrawer } from './components/EndpointDetailDrawer';
import { LanguageSwitcher } from './components/LanguageSwitcher';
import {
  GlobalAlertBanner,
  NotificationCenter,
  type AppNotification,
} from './components/NotificationCenter';
import { ErrorBanner } from './components/States';
import { I18nProvider, useI18n } from './context/I18nContext';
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
import { TrafficFlowPage } from './pages/TrafficFlowPage';
import { formatClockTime, formatDuration } from './utils/format';
import { evaluateShadowReadiness, useShadowReadinessConfig } from './utils/shadowReadiness';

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
  const { t } = useI18n();
  const { notify } = useToast();
  const { config: shadowReadinessConfig } = useShadowReadinessConfig();
  const [activeTab, setActiveTab] = useState<NavTab>('overview');
  const [pollingEnabled, setPollingEnabled] = useState(true);
  const [trendHistory, setTrendHistory] = useState<OverviewTrendPoint[]>([]);
  const [inspectedEndpointId, setInspectedEndpointId] = useState<string | null>(null);
  const [emergencyPauseOpen, setEmergencyPauseOpen] = useState(false);
  const [focusAlertsToken, setFocusAlertsToken] = useState(0);
  const [notifications, setNotifications] = useState<AppNotification[]>([]);

  const alertTrackerRef = useRef({
    initialized: false,
    seenPendingSuggestionIds: new Set<string>(),
    seenBreakerEventIds: new Set<string>(),
    seenShadowReadyRuleIds: new Set<string>(),
    seenEndpointIds: new Set<string>(),
    endpointAuthSafety: new Map<string, AuthSafety>(),
    proxyStatuses: new Map<string, ProxyStatus>(),
  });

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
  const activeBreakerEvents = allBreakerEvents.filter((ev) => activeBreakerRuleIds.has(ev.rule_id));
  const breakerCount = new Set(activeBreakerEvents.map((ev) => ev.rule_id)).size;
  const latestBreakerRoute = activeBreakerEvents[0]?.route_template;
  const offlineProxyCount = proxies.filter((p) => p.status === 'offline').length;

  const findEndpointRpm = useCallback(
    (eps: EndpointProfile[], serviceId: string, method: string, routeTemplate: string): number | undefined => {
      const m = method.toUpperCase();
      const ep = eps.find(
        (e) => e.service_id === serviceId && e.method.toUpperCase() === m && e.route_template === routeTemplate,
      );
      return ep?.requests_per_minute;
    },
    [],
  );

  const readyShadowRules = rules.filter((item) => {
    if (item.rule.phase !== 'shadow') return false;
    const rpm = findEndpointRpm(endpoints, item.rule.service_id, item.rule.method, item.rule.route_template);
    return evaluateShadowReadiness(item.rule, item.stats, {
      requestsPerMinute: rpm,
      config: shadowReadinessConfig,
    }).isReady;
  });
  const readyToPromoteCount = readyShadowRules.length;
  const latestReadyRoute = readyShadowRules[0]
    ? `${readyShadowRules[0].rule.method} ${readyShadowRules[0].rule.route_template || readyShadowRules[0].rule.path_pattern}`
    : undefined;

  // Detect important live events across 3s polling snapshots and surface Alerts + Notifications.
  useEffect(() => {
    if (!data) return;
    const tracker = alertTrackerRef.current;
    const incomingSuggestions = data.suggestions;
    const incomingRules = data.rules;
    const incomingProxies = data.proxies;
    const incomingEndpoints = data.endpoints;
    const nowMs = Date.now();

    // Deduplicate breaker events by ID (newest first).
    const breakerById = new Map<string, CircuitBreakerEvent>();
    for (const ev of [...data.breakerEvents, ...(data.overview?.recent_breaker_events ?? [])]) {
      if (!breakerById.has(ev.id)) {
        breakerById.set(ev.id, ev);
      }
    }
    const uniqueBreakerEvents = Array.from(breakerById.values());

    if (!tracker.initialized) {
      tracker.initialized = true;
      for (const s of incomingSuggestions) {
        if (s.status === 'pending') tracker.seenPendingSuggestionIds.add(s.id);
      }
      for (const ev of uniqueBreakerEvents) {
        tracker.seenBreakerEventIds.add(ev.id);
      }
      const initialReadyRules: { item: RuleWithStats; accuracyPct: number; totalSamples: number; soakSec: number }[] = [];
      for (const item of incomingRules) {
        if (item.rule.phase !== 'shadow') continue;
        const rpm = findEndpointRpm(incomingEndpoints, item.rule.service_id, item.rule.method, item.rule.route_template);
        const readiness = evaluateShadowReadiness(item.rule, item.stats, {
          requestsPerMinute: rpm,
          nowMs,
          config: shadowReadinessConfig,
        });
        if (readiness.isReady) {
          tracker.seenShadowReadyRuleIds.add(item.rule.rule_id);
          initialReadyRules.push({
            item,
            accuracyPct: readiness.accuracyPct,
            totalSamples: readiness.totalSamples,
            soakSec: readiness.elapsedSoakSeconds,
          });
        }
      }
      for (const p of incomingProxies) {
        tracker.proxyStatuses.set(p.proxy_id, p.status);
      }
      for (const ep of incomingEndpoints) {
        tracker.seenEndpointIds.add(ep.id);
        tracker.endpointAuthSafety.set(ep.id, ep.auth_safety);
      }

      // Seed the notification bell with currently active important items (no toast storm on initial load).
      const seeded: AppNotification[] = [];
      const activeIds = new Set(
        incomingRules
          .filter((r) => r.rule.phase !== 'live' && Boolean(r.rule.status_reason))
          .map((r) => r.rule.rule_id),
      );
      const seenActiveRule = new Set<string>();
      for (const ev of uniqueBreakerEvents) {
        if (!activeIds.has(ev.rule_id) || seenActiveRule.has(ev.rule_id)) continue;
        seenActiveRule.add(ev.rule_id);
        seeded.push({
          id: `breaker:${ev.id}`,
          severity: 'critical',
          category: 'breaker',
          title: t('notif.autoDemoted.title', { phase: ev.to_phase, route: ev.route_template }),
          description: t('notif.autoDemoted.desc', {
            reason: ev.reason,
            drift: (ev.drift_rate * 100).toFixed(1),
            samples: ev.sample_count,
          }),
          timestamp: ev.timestamp,
          read: false,
          actionLabel: t('notif.autoDemoted.action'),
          targetTab: 'shadow',
          endpointLookup: { serviceId: ev.service_id, routeTemplate: ev.route_template },
        });
      }
      for (const p of incomingProxies) {
        if (p.status === 'offline') {
          seeded.push({
            id: `proxy-offline:${p.proxy_id}:${p.last_seen}`,
            severity: 'warning',
            category: 'proxy',
            title: t('notif.proxyOffline.title', { id: p.proxy_id }),
            description: t('notif.proxyOffline.desc'),
            timestamp: p.last_seen,
            read: false,
            actionLabel: t('notif.proxyOffline.action'),
            targetTab: 'proxies',
          });
        }
      }
      for (const { item, accuracyPct, totalSamples, soakSec } of initialReadyRules) {
        seeded.push({
          id: `shadow-ready-initial:${item.rule.rule_id}`,
          severity: 'success',
          category: 'shadow_ready',
          title: t('notif.shadowReady.title', {
            method: item.rule.method,
            route: item.rule.route_template || item.rule.path_pattern,
          }),
          description: t('notif.shadowReady.desc', {
            accuracy: accuracyPct.toFixed(1),
            samples: totalSamples,
            soak: formatDuration(soakSec),
          }),
          timestamp: item.stats.updated_at || item.rule.updated_at || new Date().toISOString(),
          read: false,
          actionLabel: t('notif.shadowReady.action'),
          targetTab: 'shadow',
          endpointLookup: {
            serviceId: item.rule.service_id,
            method: item.rule.method,
            routeTemplate: item.rule.route_template,
          },
        });
      }
      const initialPending = incomingSuggestions.filter((s) => s.status === 'pending');
      if (initialPending.length > 0) {
        seeded.push({
          id: `suggestions-initial:${initialPending.length}`,
          severity: 'info',
          category: 'suggestion',
          title: t(
            initialPending.length === 1
              ? 'notif.suggestionsInitial.titleSingle'
              : 'notif.suggestionsInitial.titlePlural',
            { count: initialPending.length },
          ),
          description: initialPending
            .slice(0, 3)
            .map((s) => `${s.method} ${s.route_template}`)
            .join(', '),
          timestamp: initialPending[0].updated_at || new Date().toISOString(),
          read: false,
          actionLabel: t('notif.suggestionsInitial.action'),
          targetTab: 'suggestions',
        });
      }
      if (seeded.length > 0) {
        setNotifications(seeded.slice(0, 40));
      }
      return;
    }

    const newItems: AppNotification[] = [];

    // 1. New Circuit-Breaker Auto-Demotions
    for (const ev of uniqueBreakerEvents) {
      if (tracker.seenBreakerEventIds.has(ev.id)) continue;
      tracker.seenBreakerEventIds.add(ev.id);
      const title = t('notif.autoDemoted.title', { phase: ev.to_phase, route: ev.route_template });
      const description = t('notif.autoDemoted.desc', {
        reason: ev.reason,
        drift: (ev.drift_rate * 100).toFixed(1),
        samples: ev.sample_count,
      });
      newItems.push({
        id: `breaker:${ev.id}`,
        severity: 'critical',
        category: 'breaker',
        title,
        description,
        timestamp: ev.timestamp || new Date().toISOString(),
        read: false,
        actionLabel: t('notif.autoDemoted.action'),
        targetTab: 'shadow',
        endpointLookup: { serviceId: ev.service_id, routeTemplate: ev.route_template },
      });
      notify('error', title, description, {
        durationMs: 10000,
        action: {
          label: t('notif.autoDemoted.action'),
          onClick: () => setActiveTab('shadow'),
        },
      });
    }

    // 2. Newly Discovered Pending Suggestions
    const newlyPending: Suggestion[] = [];
    for (const s of incomingSuggestions) {
      if (s.status !== 'pending') continue;
      if (tracker.seenPendingSuggestionIds.has(s.id)) continue;
      tracker.seenPendingSuggestionIds.add(s.id);
      newlyPending.push(s);
    }
    if (newlyPending.length > 0) {
      for (const s of newlyPending) {
        newItems.push({
          id: `suggestion:${s.id}`,
          severity: 'info',
          category: 'suggestion',
          title: t('notif.suggestionNew.title', { method: s.method, route: s.route_template }),
          description: t('notif.suggestionNew.desc', {
            ttl: s.suggested_ttl_seconds,
            hitRate: Math.round(s.simulated_hit_rate * 100),
          }),
          timestamp: s.updated_at || new Date().toISOString(),
          read: false,
          actionLabel: t('notif.suggestionsInitial.action'),
          targetTab: 'suggestions',
          endpointLookup: { endpointId: s.endpoint_id },
        });
      }
      if (newlyPending.length === 1) {
        const s = newlyPending[0];
        notify(
          'info',
          t('notif.suggestionNew.title', { method: s.method, route: s.route_template }),
          t('notif.suggestionNew.toastDesc', {
            ttl: s.suggested_ttl_seconds,
            hitRate: Math.round(s.simulated_hit_rate * 100),
          }),
          {
            durationMs: 6500,
            action: {
              label: t('notif.suggestionsInitial.action'),
              onClick: () => setActiveTab('suggestions'),
            },
          },
        );
      } else {
        notify(
          'info',
          t('notif.suggestionsDiscovered.title', { count: newlyPending.length }),
          newlyPending
            .slice(0, 3)
            .map((s) => `${s.method} ${s.route_template}`)
            .join(', '),
          {
            durationMs: 6500,
            action: {
              label: t('notif.suggestionsInitial.action'),
              onClick: () => setActiveTab('suggestions'),
            },
          },
        );
      }
    }

    // 3. Shadow Rules Ready for Live Promotion (using shared shadowReadiness thresholds)
    for (const item of incomingRules) {
      if (item.rule.phase !== 'shadow') {
        tracker.seenShadowReadyRuleIds.delete(item.rule.rule_id);
        continue;
      }
      const rpm = findEndpointRpm(incomingEndpoints, item.rule.service_id, item.rule.method, item.rule.route_template);
      const readiness = evaluateShadowReadiness(item.rule, item.stats, {
        requestsPerMinute: rpm,
        nowMs,
        config: shadowReadinessConfig,
        t,
      });
      if (!readiness.isReady) {
        tracker.seenShadowReadyRuleIds.delete(item.rule.rule_id);
        continue;
      }
      if (!tracker.seenShadowReadyRuleIds.has(item.rule.rule_id)) {
        tracker.seenShadowReadyRuleIds.add(item.rule.rule_id);
        const route = item.rule.route_template || item.rule.path_pattern;
        const title = t('notif.shadowReady.title', { method: item.rule.method, route });
        const description = t('notif.shadowReady.desc', {
          accuracy: readiness.accuracyPct.toFixed(1),
          samples: readiness.totalSamples,
          soak: formatDuration(readiness.elapsedSoakSeconds),
        });
        newItems.push({
          id: `shadow-ready:${item.rule.rule_id}:${Date.now()}`,
          severity: 'success',
          category: 'shadow_ready',
          title,
          description,
          timestamp: new Date().toISOString(),
          read: false,
          actionLabel: t('notif.shadowReady.action'),
          targetTab: 'shadow',
          endpointLookup: {
            serviceId: item.rule.service_id,
            method: item.rule.method,
            routeTemplate: item.rule.route_template,
          },
        });
        notify('success', title, description, {
          durationMs: 8000,
          action: {
            label: t('notif.shadowReady.action'),
            onClick: () => setActiveTab('shadow'),
          },
        });
      }
    }

    // 4. Proxy Online/Offline Transitions
    for (const p of incomingProxies) {
      const prev = tracker.proxyStatuses.get(p.proxy_id);
      tracker.proxyStatuses.set(p.proxy_id, p.status);
      if (!prev || prev === p.status) continue;
      if (p.status === 'offline') {
        const title = t('notif.proxyDisconnected.title', { id: p.proxy_id });
        const description = t('notif.proxyDisconnected.desc');
        newItems.push({
          id: `proxy-down:${p.proxy_id}:${Date.now()}`,
          severity: 'warning',
          category: 'proxy',
          title,
          description,
          timestamp: new Date().toISOString(),
          read: false,
          actionLabel: t('notif.proxyOffline.action'),
          targetTab: 'proxies',
        });
        notify('warning', title, description, {
          durationMs: 8000,
          action: {
            label: t('notif.proxyOffline.action'),
            onClick: () => setActiveTab('proxies'),
          },
        });
      } else if (p.status === 'online') {
        const title = t('notif.proxyReconnected.title', { id: p.proxy_id });
        const description = t('notif.proxyReconnected.desc', { version: p.current_ruleset_version });
        newItems.push({
          id: `proxy-up:${p.proxy_id}:${Date.now()}`,
          severity: 'success',
          category: 'proxy',
          title,
          description,
          timestamp: new Date().toISOString(),
          read: false,
          actionLabel: t('notif.proxyReconnected.action'),
          targetTab: 'proxies',
        });
        notify('success', title, description);
      }
    }

    // 5. Endpoint Explorer Discovery & Auth-Safety Transitions
    const newlyDiscoveredEndpoints: EndpointProfile[] = [];
    for (const ep of incomingEndpoints) {
      const prevSafety = tracker.endpointAuthSafety.get(ep.id);
      const isNew = !tracker.seenEndpointIds.has(ep.id);
      tracker.seenEndpointIds.add(ep.id);
      tracker.endpointAuthSafety.set(ep.id, ep.auth_safety);

      if (isNew) {
        if (ep.hidden) continue;
        newlyDiscoveredEndpoints.push(ep);
        const isBlockedSafety =
          ep.auth_safety === 'personalized_private' || ep.auth_safety === 'explicit_no_cache';
        newItems.push({
          id: `endpoint-new:${ep.id}`,
          severity: isBlockedSafety ? 'warning' : 'info',
          category: 'endpoint',
          title: t('notif.endpointDiscovered.title', { method: ep.method, route: ep.route_template }),
          description: isBlockedSafety
            ? t('notif.endpointDiscovered.blockedDesc', {
                service: ep.service_id,
                reason: ep.block_reason || ep.auth_safety,
              })
            : t('notif.endpointDiscovered.desc', {
                service: ep.service_id,
                safety: ep.auth_safety.replace(/_/g, ' '),
              }),
          timestamp: ep.first_seen || new Date().toISOString(),
          read: false,
          actionLabel: t('notif.endpointDiscovered.action'),
          targetTab: 'endpoints',
          endpointLookup: { endpointId: ep.id },
        });
        continue;
      }

      if (prevSafety && prevSafety !== ep.auth_safety) {
        if (ep.auth_safety === 'personalized_private' || ep.auth_safety === 'explicit_no_cache') {
          const title = t('notif.endpointBlocked.title', { method: ep.method, route: ep.route_template });
          const description =
            ep.block_reason ||
            ep.auth_safety_note ||
            t('notif.endpointBlocked.fallbackDesc', { safety: ep.auth_safety.replace(/_/g, ' ') });
          newItems.push({
            id: `endpoint-safety:${ep.id}:${ep.auth_safety}:${Date.now()}`,
            severity: 'warning',
            category: 'endpoint',
            title,
            description,
            timestamp: ep.last_seen || new Date().toISOString(),
            read: false,
            actionLabel: t('notif.endpointDiscovered.action'),
            targetTab: 'endpoints',
            endpointLookup: { endpointId: ep.id },
          });
          notify('warning', title, description, {
            durationMs: 7000,
            action: {
              label: t('notif.endpointDiscovered.action'),
              onClick: () => {
                setActiveTab('endpoints');
                setInspectedEndpointId(ep.id);
              },
            },
          });
        } else if (prevSafety === 'unverified_auth' && ep.auth_safety === 'shared_behind_auth') {
          const title = t('notif.endpointVerified.title', { method: ep.method, route: ep.route_template });
          const description = ep.auth_safety_note || t('notif.endpointVerified.fallbackDesc');
          newItems.push({
            id: `endpoint-verified:${ep.id}:${Date.now()}`,
            severity: 'success',
            category: 'endpoint',
            title,
            description,
            timestamp: ep.last_seen || new Date().toISOString(),
            read: false,
            actionLabel: t('notif.endpointDiscovered.action'),
            targetTab: 'endpoints',
            endpointLookup: { endpointId: ep.id },
          });
          notify('success', title, description, {
            durationMs: 6000,
            action: {
              label: t('notif.endpointDiscovered.action'),
              onClick: () => {
                setActiveTab('endpoints');
                setInspectedEndpointId(ep.id);
              },
            },
          });
        }
      }
    }

    if (newlyDiscoveredEndpoints.length === 1) {
      const ep = newlyDiscoveredEndpoints[0];
      const isBlockedSafety =
        ep.auth_safety === 'personalized_private' || ep.auth_safety === 'explicit_no_cache';
      notify(
        isBlockedSafety ? 'warning' : 'info',
        t('notif.endpointDiscovered.title', { method: ep.method, route: ep.route_template }),
        isBlockedSafety
          ? `${ep.service_id} · ${ep.block_reason || ep.auth_safety.replace(/_/g, ' ')}`
          : `${ep.service_id} · ${ep.auth_safety.replace(/_/g, ' ')}`,
        {
          durationMs: 5500,
          action: {
            label: t('notif.endpointDiscovered.action'),
            onClick: () => {
              setActiveTab('endpoints');
              setInspectedEndpointId(ep.id);
            },
          },
        },
      );
    } else if (newlyDiscoveredEndpoints.length > 1) {
      notify(
        'info',
        t('notif.endpointsDiscovered.title', { count: newlyDiscoveredEndpoints.length }),
        newlyDiscoveredEndpoints
          .slice(0, 3)
          .map((ep) => `${ep.method} ${ep.route_template}`)
          .join(', '),
        {
          durationMs: 5500,
          action: {
            label: t('notif.endpointsDiscovered.action'),
            onClick: () => setActiveTab('endpoints'),
          },
        },
      );
    }

    if (newItems.length > 0) {
      setNotifications((prev) => [...newItems, ...prev].slice(0, 40));
    }
  }, [data, notify, findEndpointRpm, shadowReadinessConfig, t]);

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
          t('notif.noEndpointProfile.title'),
          normRoute
            ? t('notif.noEndpointProfile.descWithRoute', { route: normRoute })
            : t('notif.noEndpointProfile.descGeneric'),
        );
      }
    },
    [endpoints, notify, t],
  );

  const navItems: {
    id: NavTab;
    label: string;
    icon: typeof LayoutDashboard;
    badge?: number;
    badgeTone?: 'sky' | 'indigo' | 'emerald' | 'slate';
  }[] = [
    { id: 'overview', label: t('app.nav.overview'), icon: LayoutDashboard },
    { id: 'flow', label: t('app.nav.flow'), icon: Workflow },
    { id: 'suggestions', label: t('app.nav.suggestions'), icon: Sparkles, badge: pendingCount, badgeTone: 'sky' },
    { id: 'shadow', label: t('app.nav.shadow'), icon: FlaskConical, badge: shadowCount, badgeTone: 'indigo' },
    { id: 'live', label: t('app.nav.live'), icon: Radio, badge: liveCount, badgeTone: 'emerald' },
    { id: 'endpoints', label: t('app.nav.endpoints'), icon: Compass, badge: endpoints.filter((e) => !e.hidden).length, badgeTone: 'slate' },
    {
      id: 'proxies',
      label: t('app.nav.proxies'),
      icon: Server,
      badge: overview?.connected_proxies ?? proxies.filter((p) => p.status === 'online').length,
      badgeTone: 'emerald',
    },
    { id: 'history', label: t('app.nav.history'), icon: History, badge: rulesetHistory.length, badgeTone: 'slate' },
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
            <p className="text-[11px] text-slate-500 dark:text-slate-400">{t('app.subtitle')}</p>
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
              <span>
                {t(breakerCount === 1 ? 'app.sidebar.breakerAlertSingle' : 'app.sidebar.breakerAlerts', {
                  count: breakerCount,
                })}
              </span>
            </div>
            <p className="mt-1 text-[11px] text-rose-700/80 dark:text-rose-200/80">
              {t('app.sidebar.breakerDesc')}
            </p>
            <button
              type="button"
              onClick={() => {
                setActiveTab('overview');
                setFocusAlertsToken((n) => n + 1);
              }}
              className="mt-2 text-[11px] font-semibold text-rose-700 underline-offset-2 hover:underline dark:text-rose-300"
            >
              {t('app.sidebar.inspectAlerts')}
            </button>
          </div>
        )}

        {/* Sidebar Footer */}
        <div className="border-t border-slate-200 px-4 py-3 text-[11px] text-slate-500 dark:border-slate-800/80 dark:text-slate-400">
          <button
            type="button"
            onClick={() => setActiveTab('history')}
            className="flex w-full items-center justify-between rounded-md py-0.5 text-left transition hover:text-sky-600 dark:hover:text-sky-300"
            title={t('app.sidebar.viewRulesetHistory')}
          >
            <span className="flex items-center gap-1.5">
              <Activity className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
              {t('app.sidebar.rulesetVersion')}
            </span>
            <span className="font-mono font-semibold text-slate-900 dark:text-slate-200">v{rulesetVersion}</span>
          </button>
          <button
            type="button"
            onClick={() => setActiveTab('proxies')}
            className="mt-1.5 flex w-full items-center justify-between rounded-md py-0.5 text-left transition hover:text-emerald-600 dark:hover:text-emerald-300"
            title={t('app.sidebar.manageProxies')}
          >
            <span>{t('app.sidebar.connectedProxies')}</span>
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
                {isConnected ? t('app.header.online') : t('app.header.disconnected')}
              </span>

              <button
                type="button"
                onClick={() => setActiveTab('history')}
                className="hidden rounded-full border border-slate-200 bg-surface-850 px-2.5 py-1 font-mono text-[11px] text-slate-600 transition hover:border-sky-300 hover:text-sky-700 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400 dark:hover:border-sky-500/40 dark:hover:text-sky-300 sm:inline-flex"
                title={t('app.sidebar.viewRulesetHistory')}
              >
                {t('app.header.rulesetVersion', { version: rulesetVersion })}
              </button>

              {lastUpdated && (
                <span className="hidden text-[11px] text-slate-500 md:inline">
                  {t('app.header.updatedAt', { time: formatClockTime(lastUpdated) })}
                </span>
              )}
            </div>

            {/* Emergency Kill-Switch, Notifications, Language, Theme, Polling & Refresh Controls */}
            <div className="flex items-center gap-2">
              <NotificationCenter
                notifications={notifications}
                onMarkRead={(id) =>
                  setNotifications((prev) => prev.map((n) => (n.id === id ? { ...n, read: true } : n)))
                }
                onMarkAllRead={() => setNotifications((prev) => prev.map((n) => ({ ...n, read: true })))}
                onClearAll={() => setNotifications([])}
                onSelectNotification={(item) => {
                  if (item.targetTab) {
                    setActiveTab(item.targetTab);
                  }
                  if (item.endpointLookup) {
                    handleInspectEndpoint(item.endpointLookup);
                  }
                }}
              />
              <button
                type="button"
                disabled={liveCount + shadowCount === 0}
                onClick={() => setEmergencyPauseOpen(true)}
                className="btn !py-1.5 text-[11px] border border-rose-300 bg-rose-50 font-semibold text-rose-700 hover:bg-rose-100 disabled:cursor-not-allowed disabled:opacity-45 dark:border-rose-500/45 dark:bg-rose-500/15 dark:text-rose-300 dark:hover:bg-rose-500/25"
                title={
                  liveCount + shadowCount > 0
                    ? t('app.header.proxyAllTitle', { count: liveCount + shadowCount })
                    : t('app.header.proxyAllEmptyTitle')
                }
              >
                <AlertOctagon className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">{t('app.header.proxyAll')}</span>
                {liveCount + shadowCount > 0 && (
                  <span className="rounded bg-rose-200/80 px-1 py-0.2 font-mono text-[10px] text-rose-900 dark:bg-rose-500/30 dark:text-rose-100">
                    {liveCount + shadowCount}
                  </span>
                )}
              </button>
              <LanguageSwitcher />
              <button
                type="button"
                onClick={toggleTheme}
                className="btn-secondary !py-1.5 text-[11px]"
                title={isDark ? t('app.header.switchToLight') : t('app.header.switchToDark')}
                aria-label={isDark ? t('app.header.switchToLight') : t('app.header.switchToDark')}
              >
                {isDark ? (
                  <>
                    <Sun className="h-3.5 w-3.5 text-amber-400" />
                    <span className="hidden sm:inline">{t('app.header.themeLight')}</span>
                  </>
                ) : (
                  <>
                    <Moon className="h-3.5 w-3.5 text-indigo-600" />
                    <span className="hidden sm:inline">{t('app.header.themeDark')}</span>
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
                title={pollingEnabled ? t('app.header.pausePollingTitle') : t('app.header.resumePollingTitle')}
              >
                {pollingEnabled ? (
                  <>
                    <Pause className="h-3 w-3" />
                    {t('app.header.livePolling')}
                  </>
                ) : (
                  <>
                    <Play className="h-3 w-3" />
                    {t('app.header.pausedPolling')}
                  </>
                )}
              </button>

              <button
                type="button"
                onClick={() => void refresh()}
                disabled={refreshing}
                className="btn-secondary !py-1.5 text-[11px]"
                title={t('app.header.refreshNow')}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin text-sky-600 dark:text-sky-400' : ''}`} />
                {t('app.header.refresh')}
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

          <GlobalAlertBanner
            activeTab={activeTab}
            breakerCount={breakerCount}
            latestBreakerRoute={latestBreakerRoute}
            offlineProxyCount={offlineProxyCount}
            pendingCount={pendingCount}
            readyToPromoteCount={readyToPromoteCount}
            latestReadyRoute={latestReadyRoute}
            onInspectBreaker={() => {
              setActiveTab('overview');
              setFocusAlertsToken((n) => n + 1);
            }}
            onOpenShadow={() => setActiveTab('shadow')}
            onOpenProxies={() => setActiveTab('proxies')}
            onOpenSuggestions={() => setActiveTab('suggestions')}
          />

          {activeTab === 'overview' && (
            <OverviewPage
              overview={overview}
              rules={rules}
              endpoints={endpoints}
              proxies={proxies}
              breakerEvents={breakerEvents}
              trendHistory={trendHistory}
              loading={loading}
              focusAlertsToken={focusAlertsToken}
              onRefresh={refresh}
              onNavigate={setActiveTab}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'flow' && (
            <TrafficFlowPage
              overview={overview}
              proxies={proxies}
              services={services}
              endpoints={endpoints}
              rules={rules}
              rulesetVersion={rulesetVersion}
              breakerEvents={breakerEvents}
              loading={loading}
              onNavigate={setActiveTab}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'suggestions' && (
            <SuggestionsPage
              suggestions={suggestions}
              endpoints={endpoints}
              proxies={proxies}
              loading={loading}
              onRefresh={refresh}
              onNavigateToShadow={() => setActiveTab('shadow')}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'shadow' && (
            <ShadowPage
              rules={rules}
              endpoints={endpoints}
              proxies={proxies}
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
              endpoints={endpoints}
              proxies={proxies}
              loading={loading}
              onRefresh={refresh}
              onInspectEndpoint={handleInspectEndpoint}
            />
          )}

          {activeTab === 'endpoints' && (
            <EndpointsPage
              endpoints={endpoints}
              proxies={proxies}
              loading={loading}
              onRefresh={refresh}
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
    <I18nProvider>
      <ThemeProvider>
        <ToastProvider>
          <DashboardShell />
        </ToastProvider>
      </ThemeProvider>
    </I18nProvider>
  );
}
