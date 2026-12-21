'use client';

import Link from 'next/link';
import { AlertCircle, ArrowRight, LoaderCircle, RefreshCw } from 'lucide-react';
import type { ReactNode } from 'react';

export function PageHeader({
  eyebrow,
  title,
  description,
  action,
}: {
  eyebrow?: string;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <header className="mb-8 flex flex-col gap-5 sm:flex-row sm:items-end sm:justify-between">
      <div>
        {eyebrow ? (
          <p className="mb-2 font-times text-xs uppercase tracking-[0.24em] text-clay">
            {eyebrow}
          </p>
        ) : null}
        <h1 className="font-serif text-3xl font-semibold tracking-tight text-ink md:text-4xl">
          {title}
        </h1>
        {description ? (
          <p className="mt-3 max-w-2xl text-sm leading-7 text-muted">{description}</p>
        ) : null}
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </header>
  );
}

export function LoadingState({ label = '正在读取数据…' }: { label?: string }) {
  return (
    <div className="flex min-h-52 flex-col items-center justify-center gap-3 rounded-[28px] border border-line bg-panel/70 p-8 text-muted">
      <LoaderCircle className="h-6 w-6 animate-spin text-clay" />
      <p className="text-sm">{label}</p>
    </div>
  );
}

export function EmptyState({
  title,
  description,
  actionLabel,
  actionHref,
  children,
}: {
  title: string;
  description: string;
  actionLabel?: string;
  actionHref?: string;
  children?: ReactNode;
}) {
  return (
    <div className="rounded-[28px] border border-dashed border-line bg-panel/55 px-6 py-12 text-center">
      <div className="mx-auto mb-5 h-px w-12 bg-clay" />
      <h2 className="font-serif text-xl font-semibold text-ink">{title}</h2>
      <p className="mx-auto mt-2 max-w-lg text-sm leading-7 text-muted">{description}</p>
      {actionLabel && actionHref ? (
        <Link href={actionHref} className="btn btn-primary mt-6">
          {actionLabel}
          <ArrowRight className="h-4 w-4" />
        </Link>
      ) : null}
      {children ? <div className="mt-6">{children}</div> : null}
    </div>
  );
}

export function ErrorState({
  message,
  onRetry,
}: {
  message: string;
  onRetry?: () => void;
}) {
  return (
    <div
      role="alert"
      className="flex flex-col items-start gap-4 rounded-[24px] border border-danger/25 bg-danger/5 p-6 sm:flex-row sm:items-center sm:justify-between"
    >
      <div className="flex items-start gap-3 text-danger">
        <AlertCircle className="mt-0.5 h-5 w-5 shrink-0" />
        <p className="text-sm leading-7">{message}</p>
      </div>
      {onRetry ? (
        <button type="button" className="btn btn-secondary shrink-0" onClick={onRetry}>
          <RefreshCw className="h-4 w-4" />
          重试
        </button>
      ) : null}
    </div>
  );
}

export function StatusPill({
  children,
  tone = 'neutral',
}: {
  children: ReactNode;
  tone?: 'neutral' | 'good' | 'warn' | 'bad' | 'clay';
}) {
  const tones = {
    neutral: 'border-line bg-clay-soft/50 text-muted',
    good: 'border-sage/25 bg-sage/10 text-sage',
    warn: 'border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-300',
    bad: 'border-danger/25 bg-danger/10 text-danger',
    clay: 'border-clay/25 bg-clay/10 text-clay',
  };
  return (
    <span
      className={`inline-flex items-center rounded-full border px-2.5 py-1 text-xs font-medium ${tones[tone]}`}
    >
      {children}
    </span>
  );
}

export function ScoreRing({
  score,
  size = 132,
  label,
}: {
  score: number;
  size?: number;
  label?: string;
}) {
  const safe = Math.max(0, Math.min(100, Number.isFinite(score) ? score : 0));
  const radius = 46;
  const circumference = 2 * Math.PI * radius;
  const dash = circumference * (safe / 100);
  return (
    <div
      className="relative inline-flex shrink-0 items-center justify-center"
      style={{ width: size, height: size }}
      aria-label={`${label || '评分'} ${safe.toFixed(0)} 分`}
    >
      <svg viewBox="0 0 120 120" className="h-full w-full -rotate-90">
        <circle
          cx="60"
          cy="60"
          r={radius}
          fill="none"
          stroke="rgb(var(--line))"
          strokeWidth="8"
        />
        <circle
          cx="60"
          cy="60"
          r={radius}
          fill="none"
          stroke="rgb(var(--clay))"
          strokeWidth="8"
          strokeLinecap="round"
          strokeDasharray={`${dash} ${circumference - dash}`}
        />
      </svg>
      <div className="absolute text-center">
        <strong className="block font-times text-3xl font-bold text-ink">{safe.toFixed(0)}</strong>
        <span className="text-[11px] text-muted">{label || '综合评分'}</span>
      </div>
    </div>
  );
}

export function Field({
  label,
  hint,
  error,
  children,
  required,
}: {
  label: string;
  hint?: string;
  error?: string | null;
  children: ReactNode;
  required?: boolean;
}) {
  return (
    <label className="block">
      <span className="mb-2 flex items-baseline justify-between gap-3 text-sm font-medium text-ink">
        <span>
          {label}
          {required ? <span className="ml-1 text-clay">*</span> : null}
        </span>
        {hint ? <span className="text-xs font-normal text-muted">{hint}</span> : null}
      </span>
      {children}
      {error ? <span className="mt-1.5 block text-xs text-danger">{error}</span> : null}
    </label>
  );
}

