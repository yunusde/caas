import {
  Ban,
  CheckCircle2,
  Globe,
  HelpCircle,
  Lock,
  PauseCircle,
  Radio,
  ShieldAlert,
  ShieldCheck,
  ShieldOff,
  Sparkles,
} from 'lucide-react';
import type { AuthSafety, RulePhase, SuggestionStatus } from '../api/types';
import { useI18n } from '../context/I18nContext';

export function MethodBadge({ method }: { method: string }) {
  const m = (method || 'GET').toUpperCase();
  const palette: Record<string, string> = {
    GET: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300',
    POST: 'border-violet-200 bg-violet-50 text-violet-700 dark:border-violet-500/30 dark:bg-violet-500/15 dark:text-violet-300',
    PUT: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300',
    PATCH: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300',
    DELETE: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300',
  };

  return (
    <span
      className={`inline-flex items-center rounded border px-1.5 py-0.5 font-mono text-[10px] font-bold tracking-wider ${
        palette[m] ?? 'border-slate-300 bg-slate-100 text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300'
      }`}
    >
      {m}
    </span>
  );
}

export function ServiceBadge({ serviceId }: { serviceId: string }) {
  return (
    <span className="inline-flex items-center rounded-md border border-slate-200 bg-slate-100 px-2 py-0.5 font-mono text-[11px] font-medium text-slate-700 dark:border-slate-700/80 dark:bg-slate-800/80 dark:text-slate-300">
      {serviceId}
    </span>
  );
}

export function AuthSafetyBadge({
  safety,
  note,
  compact = false,
}: {
  safety: AuthSafety | string;
  note?: string;
  compact?: boolean;
}) {
  const { t } = useI18n();
  const configs: Record<
    string,
    { label: string; className: string; icon: typeof Globe }
  > = {
    public: {
      label: t('badge.auth.public'),
      className: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300',
      icon: Globe,
    },
    shared_behind_auth: {
      label: t('badge.auth.shared_behind_auth'),
      className: 'border-cyan-200 bg-cyan-50 text-cyan-700 dark:border-cyan-500/35 dark:bg-cyan-500/15 dark:text-cyan-300',
      icon: ShieldCheck,
    },
    personalized_private: {
      label: t('badge.auth.personalized_private'),
      className: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-300',
      icon: ShieldAlert,
    },
    unverified_auth: {
      label: t('badge.auth.unverified_auth'),
      className: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-300',
      icon: HelpCircle,
    },
    explicit_no_cache: {
      label: t('badge.auth.explicit_no_cache'),
      className: 'border-orange-200 bg-orange-50 text-orange-700 dark:border-orange-500/40 dark:bg-orange-500/15 dark:text-orange-300',
      icon: ShieldOff,
    },
  };

  const cfg = configs[safety] ?? {
    label: safety || t('common.unknown'),
    className: 'border-slate-300 bg-slate-100 text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300',
    icon: Lock,
  };
  const Icon = cfg.icon;

  return (
    <span
      title={note || cfg.label}
      className={`inline-flex items-center gap-1 rounded-full border font-medium ${
        compact ? 'px-2 py-0.5 text-[10px]' : 'px-2.5 py-0.5 text-[11px]'
      } ${cfg.className}`}
    >
      <Icon className={compact ? 'h-3 w-3 shrink-0' : 'h-3.5 w-3.5 shrink-0'} />
      <span>{cfg.label}</span>
    </span>
  );
}

export function PhaseBadge({ phase }: { phase: RulePhase | string }) {
  const { t } = useI18n();
  if (phase === 'live') {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-200 bg-emerald-50 px-2.5 py-0.5 text-[11px] font-semibold text-emerald-700 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-300">
        <span className="relative flex h-2 w-2">
          <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-500 opacity-75 dark:bg-emerald-400" />
          <span className="relative inline-flex h-2 w-2 rounded-full bg-emerald-500 dark:bg-emerald-400" />
        </span>
        {t('badge.phase.live')}
      </span>
    );
  }
  if (phase === 'shadow') {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2.5 py-0.5 text-[11px] font-semibold text-indigo-700 dark:border-indigo-500/40 dark:bg-indigo-500/15 dark:text-indigo-300">
        <Radio className="h-3 w-3" />
        {t('badge.phase.shadow')}
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-slate-300 bg-slate-100 px-2.5 py-0.5 text-[11px] font-semibold text-slate-700 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300">
      <PauseCircle className="h-3 w-3" />
      {t('badge.phase.proxy')}
    </span>
  );
}

export function SuggestionStatusBadge({ status }: { status: SuggestionStatus | string }) {
  const { t } = useI18n();
  switch (status) {
    case 'pending':
      return (
        <span className="inline-flex items-center gap-1 rounded-full border border-sky-200 bg-sky-50 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-sky-700 dark:border-sky-500/35 dark:bg-sky-500/15 dark:text-sky-300">
          <Sparkles className="h-3 w-3" />
          {t('badge.suggestion.pending')}
        </span>
      );
    case 'shadow':
      return <PhaseBadge phase="shadow" />;
    case 'live':
      return (
        <span className="inline-flex items-center gap-1 rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300">
          <CheckCircle2 className="h-3 w-3" />
          {t('badge.suggestion.live')}
        </span>
      );
    case 'dismissed':
      return (
        <span className="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-slate-100 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-slate-500 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-400">
          <Ban className="h-3 w-3" />
          {t('badge.suggestion.dismissed')}
        </span>
      );
    default:
      return (
        <span className="inline-flex items-center rounded-full border border-slate-200 bg-slate-100 px-2 py-0.5 text-[10px] text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300">
          {status}
        </span>
      );
  }
}

export function BlockReasonBadge({
  reason,
  full = false,
}: {
  reason: string;
  full?: boolean;
}) {
  return (
    <span
      title={reason}
      className={`inline-flex items-center gap-1 rounded-md border border-rose-200 bg-rose-50 px-2 py-0.5 text-[11px] font-medium text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300 ${
        full ? 'max-w-full whitespace-normal break-words' : 'max-w-[240px] truncate'
      }`}
    >
      <Ban className="h-3 w-3 shrink-0" />
      <span className={full ? 'whitespace-normal break-words' : 'truncate'}>{reason}</span>
    </span>
  );
}

export function ConfidenceBadge({ score }: { score: number }) {
  const s = Math.max(0, Math.min(100, Math.round(score)));
  const color =
    s >= 80
      ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/35 dark:bg-emerald-500/15 dark:text-emerald-300'
      : s >= 55
        ? 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/35 dark:bg-amber-500/15 dark:text-amber-300'
        : 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/15 dark:text-rose-300';

  return (
    <span className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] font-semibold ${color}`}>
      <span>{s}</span>
      <span className="text-[10px] opacity-75">/100</span>
    </span>
  );
}
