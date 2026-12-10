import type { ReactNode } from 'react';
import { ChevronDown, ChevronRight, Server } from 'lucide-react';
import type { ProxyInfo } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { UNASSIGNED_PROXY_ID } from '../utils/proxyGrouping';
import { ServiceBadge } from './Badges';

interface ProxyGroupSectionProps {
  groupId: string;
  proxy?: ProxyInfo;
  services: string[];
  count: number;
  collapsed: boolean;
  onToggle: () => void;
  rightMeta?: ReactNode;
  variant?: 'card' | 'list';
  children: ReactNode;
}

export function ProxyGroupSection({
  groupId,
  proxy,
  services,
  count,
  collapsed,
  onToggle,
  rightMeta,
  variant = 'card',
  children,
}: ProxyGroupSectionProps) {
  const { t } = useI18n();
  const isUnassigned = groupId === UNASSIGNED_PROXY_ID;
  const isOnline = proxy?.status === 'online';

  const header = (
    <button
      type="button"
      onClick={onToggle}
      className={`flex w-full flex-wrap items-center justify-between gap-3 px-4 py-3 text-left transition ${
        variant === 'card'
          ? 'border-b border-slate-200 bg-slate-50/90 hover:bg-slate-100/80 dark:border-slate-800 dark:bg-surface-850/90 dark:hover:bg-slate-800/60'
          : 'rounded-xl border border-slate-200 bg-slate-50/90 hover:bg-slate-100/80 dark:border-slate-800 dark:bg-surface-850/80 dark:hover:bg-slate-800/60'
      }`}
    >
      <div className="flex flex-wrap items-center gap-2.5">
        {collapsed ? (
          <ChevronRight className="h-4 w-4 text-slate-400" />
        ) : (
          <ChevronDown className="h-4 w-4 text-slate-400" />
        )}
        <Server className="h-4 w-4 text-sky-600 dark:text-sky-400" />
        <span className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">
          {isUnassigned ? t('endpoints.group.unassigned') : groupId}
        </span>
        {!isUnassigned && proxy && (
          <span
            className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[10px] font-semibold ${
              isOnline
                ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
                : 'border-slate-300 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-400'
            }`}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${isOnline ? 'bg-emerald-500' : 'bg-slate-400'}`}
            />
            {isOnline ? t('endpoints.group.online') : t('endpoints.group.offline')}
          </span>
        )}
        {proxy?.default_upstream && (
          <span className="hidden font-mono text-[11px] text-slate-500 sm:inline dark:text-slate-400">
            → {proxy.default_upstream}
          </span>
        )}
        <div className="flex flex-wrap items-center gap-1">
          {services.map((svc) => (
            <ServiceBadge key={svc} serviceId={svc} />
          ))}
        </div>
      </div>

      <div className="flex items-center gap-3 text-[11px] text-slate-500 dark:text-slate-400">
        {rightMeta}
        <span className="rounded-md bg-slate-200/80 px-2 py-0.5 font-mono text-[10px] font-semibold text-slate-700 dark:bg-slate-800 dark:text-slate-300">
          {t('endpoints.group.endpointCount', { count })}
        </span>
      </div>
    </button>
  );

  if (variant === 'list') {
    return (
      <div className="space-y-3">
        {header}
        {!collapsed && <div className="space-y-3">{children}</div>}
      </div>
    );
  }

  return (
    <div className="card overflow-hidden">
      {header}
      {!collapsed && children}
    </div>
  );
}
