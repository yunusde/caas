import React, { createContext, useCallback, useContext, useState } from 'react';
import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react';
import { useI18n } from './I18nContext';

export type ToastKind = 'success' | 'error' | 'warning' | 'info';

export interface ToastAction {
  label: string;
  onClick: () => void;
}

export interface ToastOptions {
  /** Auto-dismiss delay in milliseconds. Set to 0 to keep visible until manually dismissed. */
  durationMs?: number;
  action?: ToastAction;
}

interface ToastItem {
  id: number;
  kind: ToastKind;
  title: string;
  description?: string;
  action?: ToastAction;
}

interface ToastContextValue {
  notify: (kind: ToastKind, title: string, description?: string, options?: ToastOptions) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

let nextToastId = 1;

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const { t } = useI18n();
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const dismiss = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const notify = useCallback(
    (kind: ToastKind, title: string, description?: string, options?: ToastOptions) => {
      const id = nextToastId++;
      setToasts((prev) => [...prev.slice(-4), { id, kind, title, description, action: options?.action }]);
      const duration = options?.durationMs ?? (kind === 'error' ? 8000 : kind === 'warning' ? 6500 : 4500);
      if (duration > 0) {
        window.setTimeout(() => {
          dismiss(id);
        }, duration);
      }
    },
    [dismiss],
  );

  return (
    <ToastContext.Provider value={{ notify }}>
      {children}
      <div
        aria-live="polite"
        className="pointer-events-none fixed bottom-4 right-4 z-50 flex w-full max-w-sm flex-col gap-2"
      >
        {toasts.map((toast) => {
          const styles =
            toast.kind === 'success'
              ? 'border-emerald-300 bg-white/95 text-emerald-950 dark:border-emerald-500/40 dark:bg-surface-900/95 dark:text-emerald-100'
              : toast.kind === 'error'
                ? 'border-rose-300 bg-white/95 text-rose-950 dark:border-rose-500/40 dark:bg-surface-900/95 dark:text-rose-100'
                : toast.kind === 'warning'
                  ? 'border-amber-300 bg-white/95 text-amber-950 dark:border-amber-500/40 dark:bg-surface-900/95 dark:text-amber-100'
                  : 'border-sky-300 bg-white/95 text-sky-950 dark:border-sky-500/40 dark:bg-surface-900/95 dark:text-sky-100';

          const actionStyles =
            toast.kind === 'success'
              ? 'text-emerald-700 hover:bg-emerald-100 dark:text-emerald-300 dark:hover:bg-emerald-500/20'
              : toast.kind === 'error'
                ? 'text-rose-700 hover:bg-rose-100 dark:text-rose-300 dark:hover:bg-rose-500/20'
                : toast.kind === 'warning'
                  ? 'text-amber-800 hover:bg-amber-100 dark:text-amber-300 dark:hover:bg-amber-500/20'
                  : 'text-sky-700 hover:bg-sky-100 dark:text-sky-300 dark:hover:bg-sky-500/20';

          return (
            <div
              key={toast.id}
              className={`pointer-events-auto flex items-start gap-3 rounded-xl border px-3.5 py-3 shadow-xl shadow-slate-900/10 backdrop-blur dark:shadow-2xl dark:shadow-black/50 ${styles}`}
            >
              {toast.kind === 'success' && <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />}
              {toast.kind === 'error' && <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />}
              {toast.kind === 'warning' && <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />}
              {toast.kind === 'info' && <Info className="mt-0.5 h-4 w-4 shrink-0 text-sky-600 dark:text-sky-400" />}
              <div className="min-w-0 flex-1">
                <p className="text-xs font-semibold leading-5">{toast.title}</p>
                {toast.description && (
                  <p className="mt-0.5 text-xs text-slate-600 dark:text-slate-300/90">{toast.description}</p>
                )}
                {toast.action && (
                  <button
                    type="button"
                    onClick={() => {
                      toast.action?.onClick();
                      dismiss(toast.id);
                    }}
                    className={`mt-1.5 inline-flex items-center rounded-md px-2 py-0.5 text-[11px] font-semibold transition ${actionStyles}`}
                  >
                    {toast.action.label} →
                  </button>
                )}
              </div>
              <button
                type="button"
                onClick={() => dismiss(toast.id)}
                className="rounded p-0.5 text-slate-400 transition hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
                aria-label={t('common.dismissNotification')}
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          );
        })}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) {
    throw new Error('useToast must be used within a ToastProvider');
  }
  return ctx;
}
