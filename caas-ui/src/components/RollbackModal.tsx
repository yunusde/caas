import React, { useEffect, useState } from 'react';
import { Loader2, RotateCcw, X } from 'lucide-react';
import { api } from '../api/client';
import type { CacheRule, RuleWithStats } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';

interface RollbackModalProps {
  rule: CacheRule | null;
  onClose: () => void;
  onRolledBack: (updated: RuleWithStats) => void;
}

export function RollbackModal({ rule, onClose, onRolledBack }: RollbackModalProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [targetPhase, setTargetPhase] = useState<'shadow' | 'paused'>('shadow');
  const [reason, setReason] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!rule) return;
    setTargetPhase('shadow');
    setReason('');
  }, [rule?.rule_id]);

  if (!rule) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    try {
      const updated = await api.rollbackRule(rule.rule_id, {
        target_phase: targetPhase,
        reason: reason.trim() || undefined,
      });
      const phaseLabel = targetPhase === 'paused' ? 'proxy' : targetPhase;
      notify(
        'info',
        t('rollbackModal.toastSuccessTitle', { phase: phaseLabel }),
        t('rollbackModal.toastSuccessDesc', {
          method: rule.method,
          route: rule.route_template || rule.path_pattern,
        }),
      );
      onRolledBack(updated);
      onClose();
    } catch (err) {
      notify('error', t('rollbackModal.toastError'), err instanceof Error ? err.message : undefined);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/50 p-4 backdrop-blur-sm dark:bg-black/70">
      <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-surface-900 shadow-2xl dark:border-slate-700/90">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-4 dark:border-slate-800">
          <div className="flex items-center gap-2">
            <RotateCcw className="h-4 w-4 text-amber-600 dark:text-amber-400" />
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('rollbackModal.title')}</h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4 px-5 py-4">
          <div className="rounded-lg border border-slate-200 bg-surface-850 px-3 py-2 font-mono text-xs text-slate-800 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-300">
            <span className="text-sky-600 dark:text-sky-400">{rule.method}</span> {rule.route_template || rule.path_pattern}{' '}
            <span className="text-slate-500">({rule.service_id})</span>
          </div>

          <div>
            <label className="mb-1.5 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('rollbackModal.targetPhase')}
            </label>
            <div className="grid grid-cols-2 gap-2">
              <button
                type="button"
                onClick={() => setTargetPhase('shadow')}
                className={`rounded-lg border px-3 py-2 text-left transition ${
                  targetPhase === 'shadow'
                    ? 'border-indigo-400 bg-indigo-50 text-indigo-900 dark:border-indigo-500/60 dark:bg-indigo-500/15 dark:text-indigo-200'
                    : 'border-slate-200 bg-surface-850 text-slate-600 hover:border-slate-300 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400 dark:hover:border-slate-700'
                }`}
              >
                <p className="text-xs font-semibold">{t('rollbackModal.shadowTitle')}</p>
                <p className="mt-0.5 text-[10px] opacity-80">{t('rollbackModal.shadowDesc')}</p>
              </button>
              <button
                type="button"
                onClick={() => setTargetPhase('paused')}
                className={`rounded-lg border px-3 py-2 text-left transition ${
                  targetPhase === 'paused'
                    ? 'border-amber-400 bg-amber-50 text-amber-900 dark:border-amber-500/60 dark:bg-amber-500/15 dark:text-amber-200'
                    : 'border-slate-200 bg-surface-850 text-slate-600 hover:border-slate-300 dark:border-slate-800 dark:bg-surface-950 dark:text-slate-400 dark:hover:border-slate-700'
                }`}
              >
                <p className="text-xs font-semibold">{t('rollbackModal.proxyTitle')}</p>
                <p className="mt-0.5 text-[10px] opacity-80">{t('rollbackModal.proxyDesc')}</p>
              </button>
            </div>
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('rollbackModal.reasonLabel')}{' '}
              <span className="text-slate-400 dark:text-slate-500">{t('rollbackModal.reasonOptional')}</span>
            </label>
            <input
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t('rollbackModal.reasonPlaceholder')}
              className="input-field w-full"
            />
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
            <button type="button" onClick={onClose} className="btn-secondary">
              {t('common.cancel')}
            </button>
            <button type="submit" disabled={submitting} className="btn-amber">
              {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />}
              {t('rollbackModal.confirm')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
