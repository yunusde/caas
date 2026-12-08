import React, { useEffect, useMemo, useState } from 'react';
import { AlertOctagon, Loader2, OctagonX, X } from 'lucide-react';
import { api } from '../api/client';
import type { RuleWithStats } from '../api/types';
import { useI18n } from '../context/I18nContext';
import { useToast } from '../context/ToastContext';

interface EmergencyPauseModalProps {
  open: boolean;
  rules: RuleWithStats[];
  onClose: () => void;
  onPaused: () => void;
}

export function EmergencyPauseModal({
  open,
  rules,
  onClose,
  onPaused,
}: EmergencyPauseModalProps) {
  const { t } = useI18n();
  const { notify } = useToast();
  const [serviceId, setServiceId] = useState('');
  const [reason, setReason] = useState('emergency_pause_all');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    setServiceId('');
    setReason('emergency_pause_all');
  }, [open]);

  const activeServices = useMemo(
    () =>
      Array.from(
        new Set(
          rules
            .filter((r) => r.rule.phase !== 'paused')
            .map((r) => r.rule.service_id),
        ),
      ).sort(),
    [rules],
  );

  const { liveToPause, shadowToPause } = useMemo(() => {
    let live = 0;
    let shadow = 0;
    for (const r of rules) {
      if (r.rule.phase === 'paused') continue;
      if (serviceId && r.rule.service_id !== serviceId) continue;
      if (r.rule.phase === 'live') live++;
      else if (r.rule.phase === 'shadow') shadow++;
    }
    return { liveToPause: live, shadowToPause: shadow };
  }, [rules, serviceId]);

  const totalToPause = liveToPause + shadowToPause;

  if (!open) return null;

  const handleConfirm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (totalToPause === 0) return;

    setSubmitting(true);
    try {
      const res = await api.pauseAllRules({
        service_id: serviceId || undefined,
        reason: reason.trim() || 'emergency_pause_all',
      });
      notify(
        'info',
        t('emergencyModal.toastSuccessTitle', { version: res.ruleset_version }),
        t(
          res.paused_count === 1
            ? 'emergencyModal.toastSuccessDescSingle'
            : 'emergencyModal.toastSuccessDescPlural',
          { count: res.paused_count, live: res.live_paused, shadow: res.shadow_paused },
        ),
      );
      onPaused();
      onClose();
    } catch (err) {
      notify(
        'error',
        t('emergencyModal.toastError'),
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/55 p-4 backdrop-blur-sm dark:bg-black/75">
      <div className="w-full max-w-md rounded-2xl border border-rose-300 bg-surface-900 shadow-2xl dark:border-rose-500/45">
        <div className="flex items-center justify-between border-b border-rose-200/80 bg-rose-50/70 px-5 py-4 dark:border-rose-500/30 dark:bg-rose-950/35">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-xl border border-rose-200 bg-white text-rose-600 dark:border-rose-500/40 dark:bg-rose-500/15 dark:text-rose-300">
              <AlertOctagon className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-rose-950 dark:text-rose-100">
                {t('emergencyModal.title')}
              </h2>
              <p className="text-[11px] text-rose-700/85 dark:text-rose-200/80">
                {t('emergencyModal.subtitle')}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-rose-500 hover:bg-rose-100 hover:text-rose-800 dark:hover:bg-rose-900/50 dark:hover:text-rose-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleConfirm} className="space-y-4 px-5 py-4">
          <div className="rounded-xl border border-rose-200 bg-rose-50/60 p-3 text-xs text-rose-900 dark:border-rose-500/30 dark:bg-rose-950/25 dark:text-rose-200">
            {t('emergencyModal.warningPrefix')}{' '}
            <strong className="font-mono">{totalToPause}</strong>{' '}
            {t(totalToPause === 1 ? 'emergencyModal.activeRuleSingle' : 'emergencyModal.activeRulePlural')} (
            <strong className="font-mono">{t('emergencyModal.liveLabel', { count: liveToPause })}</strong>,{' '}
            <strong className="font-mono">{t('emergencyModal.shadowLabel', { count: shadowToPause })}</strong>){' '}
            {t('emergencyModal.warningSuffix')}
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('emergencyModal.scope')}
            </label>
            <select
              value={serviceId}
              onChange={(e) => setServiceId(e.target.value)}
              className="input-field w-full"
            >
              <option value="">
                {t('emergencyModal.allServicesOption', {
                  count: rules.filter((r) => r.rule.phase !== 'paused').length,
                })}
              </option>
              {activeServices.map((svc) => (
                <option key={svc} value={svc}>
                  {t('emergencyModal.serviceOption', {
                    service: svc,
                    count: rules.filter((r) => r.rule.phase !== 'paused' && r.rule.service_id === svc).length,
                  })}
                </option>
              ))}
            </select>
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              {t('emergencyModal.reasonLabel')}
            </label>
            <input
              type="text"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t('emergencyModal.reasonPlaceholder')}
              className="input-field w-full font-mono"
            />
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
            <button type="button" onClick={onClose} className="btn-secondary">
              {t('common.cancel')}
            </button>
            <button
              type="submit"
              disabled={submitting || totalToPause === 0}
              className="btn-danger"
            >
              {submitting ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <OctagonX className="h-3.5 w-3.5" />
              )}
              {t(totalToPause === 1 ? 'emergencyModal.submitSingle' : 'emergencyModal.submitPlural', {
                count: totalToPause,
              })}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
