import { useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  Bell,
  CheckCheck,
  Compass,
  FlaskConical,
  Server,
  ShieldAlert,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react';
import type { EndpointLookup } from '../App';
import { useI18n } from '../context/I18nContext';
import type { NavTab } from '../pages/OverviewPage';
import { formatRelativeTime } from '../utils/format';

export type NotificationSeverity = 'critical' | 'warning' | 'info' | 'success';
export type NotificationCategory = 'breaker' | 'suggestion' | 'shadow_ready' | 'proxy' | 'endpoint';

export interface AppNotification {
  id: string;
  severity: NotificationSeverity;
  category: NotificationCategory;
  title: string;
  description: string;
  timestamp: string;
  read: boolean;
  actionLabel?: string;
  targetTab?: NavTab;
  endpointLookup?: EndpointLookup;
}

interface NotificationCenterProps {
  notifications: AppNotification[];
  onMarkRead: (id: string) => void;
  onMarkAllRead: () => void;
  onClearAll: () => void;
  onSelectNotification: (item: AppNotification) => void;
}

export function NotificationCenter({
  notifications,
  onMarkRead,
  onMarkAllRead,
  onClearAll,
  onSelectNotification,
}: NotificationCenterProps) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);

  const unreadCount = notifications.filter((n) => !n.read).length;
  const hasUnreadCritical = notifications.some((n) => !n.read && n.severity === 'critical');

  useEffect(() => {
    if (!open) return;
    const handleClickOutside = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', handleClickOutside);
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handleClickOutside);
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [open]);

  return (
    <div ref={containerRef} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className={`btn-secondary relative !py-1.5 text-[11px] ${
          hasUnreadCritical
            ? 'border-rose-300 bg-rose-50 text-rose-700 hover:bg-rose-100 dark:border-rose-500/45 dark:bg-rose-500/15 dark:text-rose-300'
            : ''
        }`}
        title={
          unreadCount > 0
            ? t(unreadCount === 1 ? 'notifCenter.unreadSingle' : 'notifCenter.unreadPlural', { count: unreadCount })
            : t('notifCenter.ariaLabel')
        }
        aria-label={t('notifCenter.ariaLabel')}
        aria-expanded={open}
      >
        <Bell className="h-3.5 w-3.5" />
        {unreadCount > 0 && (
          <span
            className={`inline-flex min-w-[1.1rem] items-center justify-center rounded-full px-1 py-0.2 font-mono text-[10px] font-bold leading-tight ${
              hasUnreadCritical
                ? 'bg-rose-600 text-white dark:bg-rose-500'
                : 'bg-sky-600 text-white dark:bg-sky-500 dark:text-slate-950'
            }`}
          >
            {unreadCount > 99 ? '99+' : unreadCount}
          </span>
        )}
      </button>

      {open && (
        <div className="absolute right-0 mt-2 w-80 overflow-hidden rounded-2xl border border-slate-200 bg-surface-900 shadow-2xl shadow-slate-900/15 dark:border-slate-700/90 dark:shadow-black/60 sm:w-96">
          <div className="flex items-center justify-between border-b border-slate-200 px-4 py-3 dark:border-slate-800">
            <div className="flex items-center gap-2">
              <Bell className="h-3.5 w-3.5 text-sky-600 dark:text-sky-400" />
              <h3 className="text-xs font-semibold text-slate-900 dark:text-slate-100">
                {t('notifCenter.title')}
              </h3>
              {unreadCount > 0 && (
                <span className="rounded-full bg-sky-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-sky-700 dark:bg-sky-500/20 dark:text-sky-300">
                  {t('notifCenter.newBadge', { count: unreadCount })}
                </span>
              )}
            </div>
            <div className="flex items-center gap-1">
              {unreadCount > 0 && (
                <button
                  type="button"
                  onClick={onMarkAllRead}
                  className="rounded-md p-1 text-[11px] text-slate-500 transition hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100"
                  title={t('notifCenter.markAllRead')}
                >
                  <CheckCheck className="h-3.5 w-3.5" />
                </button>
              )}
              {notifications.length > 0 && (
                <button
                  type="button"
                  onClick={onClearAll}
                  className="rounded-md p-1 text-[11px] text-slate-500 transition hover:bg-slate-100 hover:text-rose-600 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-rose-400"
                  title={t('notifCenter.clearAll')}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          </div>

          <div className="max-h-96 divide-y divide-slate-200/80 overflow-y-auto dark:divide-slate-800/80">
            {notifications.length === 0 ? (
              <div className="px-4 py-8 text-center">
                <Bell className="mx-auto h-6 w-6 text-slate-300 dark:text-slate-600" />
                <p className="mt-2 text-xs font-medium text-slate-600 dark:text-slate-400">
                  {t('notifCenter.emptyTitle')}
                </p>
                <p className="mt-0.5 text-[11px] text-slate-500 dark:text-slate-500">
                  {t('notifCenter.emptyDesc')}
                </p>
              </div>
            ) : (
              notifications.map((item) => {
                const Icon =
                  item.category === 'breaker'
                    ? ShieldAlert
                    : item.category === 'suggestion'
                      ? Sparkles
                      : item.category === 'shadow_ready'
                        ? FlaskConical
                        : item.category === 'endpoint'
                          ? Compass
                          : Server;

                const iconTone =
                  item.severity === 'critical'
                    ? 'bg-rose-100 text-rose-600 dark:bg-rose-500/20 dark:text-rose-400'
                    : item.severity === 'warning'
                      ? 'bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-400'
                      : item.severity === 'success'
                        ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-400'
                        : 'bg-sky-100 text-sky-700 dark:bg-sky-500/20 dark:text-sky-400';

                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => {
                      onMarkRead(item.id);
                      onSelectNotification(item);
                      setOpen(false);
                    }}
                    className={`flex w-full items-start gap-3 px-4 py-3 text-left transition hover:bg-slate-50 dark:hover:bg-slate-800/60 ${
                      !item.read ? 'bg-sky-50/40 dark:bg-sky-500/[0.04]' : ''
                    }`}
                  >
                    <div className={`mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg ${iconTone}`}>
                      <Icon className="h-3.5 w-3.5" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex items-start justify-between gap-2">
                        <p className="text-xs font-semibold text-slate-900 dark:text-slate-100">
                          {item.title}
                        </p>
                        {!item.read && (
                          <span className="mt-1 h-2 w-2 shrink-0 rounded-full bg-sky-500" />
                        )}
                      </div>
                      <p className="mt-0.5 line-clamp-2 text-[11px] text-slate-600 dark:text-slate-400">
                        {item.description}
                      </p>
                      <div className="mt-1 flex items-center justify-between gap-2 text-[10px]">
                        <span className="text-slate-400 dark:text-slate-500">
                          {formatRelativeTime(item.timestamp, t)}
                        </span>
                        {item.actionLabel && (
                          <span className="font-semibold text-sky-600 dark:text-sky-400">
                            {item.actionLabel} →
                          </span>
                        )}
                      </div>
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>
      )}
    </div>
  );
}

interface GlobalAlertBannerProps {
  activeTab: NavTab;
  breakerCount: number;
  latestBreakerRoute?: string;
  offlineProxyCount: number;
  pendingCount: number;
  readyToPromoteCount: number;
  latestReadyRoute?: string;
  onInspectBreaker: () => void;
  onOpenShadow: () => void;
  onOpenProxies: () => void;
  onOpenSuggestions: () => void;
}

export function GlobalAlertBanner({
  activeTab,
  breakerCount,
  latestBreakerRoute,
  offlineProxyCount,
  pendingCount,
  readyToPromoteCount,
  latestReadyRoute,
  onInspectBreaker,
  onOpenShadow,
  onOpenProxies,
  onOpenSuggestions,
}: GlobalAlertBannerProps) {
  const { t } = useI18n();
  const [dismissedBreakerSig, setDismissedBreakerSig] = useState<string | null>(null);
  const [dismissedProxyCount, setDismissedProxyCount] = useState<number>(0);
  const [dismissedPendingCount, setDismissedPendingCount] = useState<number>(0);
  const [dismissedReadyCount, setDismissedReadyCount] = useState<number>(0);

  const breakerSig = `${breakerCount}:${latestBreakerRoute ?? ''}`;
  const showBreaker = breakerCount > 0 && dismissedBreakerSig !== breakerSig;
  const showOfflineProxy = offlineProxyCount > 0 && offlineProxyCount !== dismissedProxyCount && activeTab !== 'proxies';
  const showReadyToPromote =
    readyToPromoteCount > 0 && readyToPromoteCount > dismissedReadyCount && activeTab !== 'shadow';
  const showPendingSuggestions =
    pendingCount > 0 && pendingCount > dismissedPendingCount && activeTab !== 'suggestions';

  if (!showBreaker && !showOfflineProxy && !showReadyToPromote && !showPendingSuggestions) {
    return null;
  }

  return (
    <div className="space-y-2">
      {showBreaker && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-rose-300 bg-rose-50 px-4 py-2.5 text-xs text-rose-900 dark:border-rose-500/45 dark:bg-rose-950/35 dark:text-rose-100"
        >
          <div className="flex min-w-0 items-center gap-2.5">
            <ShieldAlert className="h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />
            <p className="min-w-0 leading-snug">
              <span className="font-semibold">
                {t(breakerCount === 1 ? 'banner.breaker.titleSingle' : 'banner.breaker.titlePlural', {
                  count: breakerCount,
                })}
              </span>{' '}
              {latestBreakerRoute ? (
                <>
                  <code className="rounded bg-rose-100 px-1 py-0.5 font-mono text-[11px] dark:bg-rose-500/20">
                    {latestBreakerRoute}
                  </code>{' '}
                  {t('banner.breaker.withRoute')}
                </>
              ) : (
                t('banner.breaker.generic')
              )}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onOpenShadow}
              className="rounded-lg border border-rose-300 bg-white px-2.5 py-1 text-[11px] font-semibold text-rose-700 transition hover:bg-rose-100 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-200 dark:hover:bg-rose-500/25"
            >
              {t('banner.breaker.reviewShadow')}
            </button>
            <button
              type="button"
              onClick={onInspectBreaker}
              className="text-[11px] font-semibold text-rose-700 underline-offset-2 hover:underline dark:text-rose-300"
            >
              {t('banner.breaker.viewAlerts')}
            </button>
            <button
              type="button"
              onClick={() => setDismissedBreakerSig(breakerSig)}
              className="rounded p-0.5 text-rose-500 hover:bg-rose-200/60 hover:text-rose-900 dark:hover:bg-rose-500/20 dark:hover:text-rose-100"
              aria-label={t('banner.breaker.dismissAria')}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      {showOfflineProxy && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-2.5 text-xs text-amber-950 dark:border-amber-500/40 dark:bg-amber-950/30 dark:text-amber-100"
        >
          <div className="flex items-center gap-2.5">
            <AlertTriangle className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <p>
              <span className="font-semibold">
                {t(offlineProxyCount === 1 ? 'banner.proxy.titleSingle' : 'banner.proxy.titlePlural', {
                  count: offlineProxyCount,
                })}
              </span>{' '}
              {t('banner.proxy.desc')}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onOpenProxies}
              className="rounded-lg border border-amber-300 bg-white px-2.5 py-1 text-[11px] font-semibold text-amber-800 transition hover:bg-amber-100 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-200 dark:hover:bg-amber-500/25"
            >
              {t('banner.proxy.action')}
            </button>
            <button
              type="button"
              onClick={() => setDismissedProxyCount(offlineProxyCount)}
              className="rounded p-0.5 text-amber-600 hover:bg-amber-200/60 hover:text-amber-900 dark:hover:bg-amber-500/20 dark:hover:text-amber-100"
              aria-label={t('banner.proxy.dismissAria')}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      {showReadyToPromote && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-300 bg-emerald-50/90 px-4 py-2 text-xs text-emerald-950 dark:border-emerald-500/40 dark:bg-emerald-950/30 dark:text-emerald-100"
        >
          <div className="flex min-w-0 items-center gap-2.5">
            <FlaskConical className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
            <p className="min-w-0 leading-snug">
              <span className="font-semibold">
                {t(readyToPromoteCount === 1 ? 'banner.ready.titleSingle' : 'banner.ready.titlePlural', {
                  count: readyToPromoteCount,
                })}
              </span>{' '}
              {latestReadyRoute ? (
                <>
                  <code className="rounded bg-emerald-100 px-1 py-0.5 font-mono text-[11px] dark:bg-emerald-500/20">
                    {latestReadyRoute}
                  </code>{' '}
                  {t('banner.ready.withRoute')}
                </>
              ) : (
                t('banner.ready.generic')
              )}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onOpenShadow}
              className="rounded-lg border border-emerald-300 bg-white px-2.5 py-1 text-[11px] font-semibold text-emerald-700 transition hover:bg-emerald-100 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-200 dark:hover:bg-emerald-500/25"
            >
              {t('banner.ready.action')}
            </button>
            <button
              type="button"
              onClick={() => setDismissedReadyCount(readyToPromoteCount)}
              className="rounded p-0.5 text-emerald-600 hover:bg-emerald-200/60 hover:text-emerald-900 dark:hover:bg-emerald-500/20 dark:hover:text-emerald-100"
              aria-label={t('banner.ready.dismissAria')}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      {showPendingSuggestions && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-sky-200 bg-sky-50/90 px-4 py-2 text-xs text-sky-950 dark:border-sky-500/35 dark:bg-sky-950/30 dark:text-sky-100"
        >
          <div className="flex items-center gap-2.5">
            <Sparkles className="h-4 w-4 shrink-0 text-sky-600 dark:text-sky-400" />
            <p>
              <span className="font-semibold">
                {t(pendingCount === 1 ? 'banner.suggestions.titleSingle' : 'banner.suggestions.titlePlural', {
                  count: pendingCount,
                })}
              </span>{' '}
              {t('banner.suggestions.desc')}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onOpenSuggestions}
              className="rounded-lg border border-sky-300 bg-white px-2.5 py-1 text-[11px] font-semibold text-sky-700 transition hover:bg-sky-100 dark:border-sky-500/40 dark:bg-sky-500/15 dark:text-sky-200 dark:hover:bg-sky-500/25"
            >
              {t('banner.suggestions.action')}
            </button>
            <button
              type="button"
              onClick={() => setDismissedPendingCount(pendingCount)}
              className="rounded p-0.5 text-sky-500 hover:bg-sky-200/60 hover:text-sky-900 dark:hover:bg-sky-500/20 dark:hover:text-sky-100"
              aria-label={t('banner.suggestions.dismissAria')}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
