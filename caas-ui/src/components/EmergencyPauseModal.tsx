import React, { useEffect, useMemo, useState } from 'react';
import { AlertOctagon, Loader2, OctagonX, X } from 'lucide-react';
import { api } from '../api/client';
import type { RuleWithStats } from '../api/types';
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
        `Emergency Proxy-All Complete (v${res.ruleset_version})`,
        `Switched ${res.paused_count} active rule${res.paused_count === 1 ? '' : 's'} (${res.live_paused} live, ${res.shadow_paused} shadow) to Proxy mode. All proxies now bypass cache.`,
      );
      onPaused();
      onClose();
    } catch (err) {
      notify(
        'error',
        'Emergency proxy-all failed',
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
                Emergency Proxy All Rules
              </h2>
              <p className="text-[11px] text-rose-700/85 dark:text-rose-200/80">
                Immediate cache kill-switch synced to all connected proxies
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
            This will immediately transition{' '}
            <strong className="font-mono">{totalToPause}</strong> active{' '}
            {totalToPause === 1 ? 'rule' : 'rules'} (
            <strong className="font-mono">{liveToPause} live</strong>,{' '}
            <strong className="font-mono">{shadowToPause} shadow</strong>) to{' '}
            <strong className="font-mono">proxy</strong>. Proxies will bypass
            cache and forward all traffic directly to upstream services until
            rules are individually re-enabled.
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              Scope
            </label>
            <select
              value={serviceId}
              onChange={(e) => setServiceId(e.target.value)}
              className="input-field w-full"
            >
              <option value="">All services ({rules.filter((r) => r.rule.phase !== 'paused').length} active rules)</option>
              {activeServices.map((svc) => (
                <option key={svc} value={svc}>
                  {svc} ({rules.filter((r) => r.rule.phase !== 'paused' && r.rule.service_id === svc).length} active)
                </option>
              ))}
            </select>
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-slate-700 dark:text-slate-300">
              Incident / Audit Reason
            </label>
            <input
              type="text"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder="e.g. upstream_bad_deploy, incident_42"
              className="input-field w-full font-mono"
            />
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
            <button type="button" onClick={onClose} className="btn-secondary">
              Cancel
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
              Proxy {totalToPause} Active {totalToPause === 1 ? 'Rule' : 'Rules'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
