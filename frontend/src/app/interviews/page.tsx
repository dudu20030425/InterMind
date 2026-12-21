'use client';

import Link from 'next/link';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowRight,
  BriefcaseBusiness,
  CalendarDays,
  ChevronLeft,
  ChevronRight,
  Clock3,
  RefreshCw,
} from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import { EmptyState, ErrorState, LoadingState, PageHeader, ScoreRing, StatusPill } from '@/components/ui';
import { interviewApi } from '@/lib/api';
import { formatDateTime, formatDuration, interviewStatus } from '@/lib/format';
import type { InterviewRecord } from '@/lib/types';

const PAGE_SIZE = 8;

const statusTone = (record: InterviewRecord) => {
  const label = interviewStatus(record);
  if (label.includes('失败')) return 'bad' as const;
  if (label.includes('生成')) return 'warn' as const;
  if (label.includes('进行')) return 'clay' as const;
  if (label.includes('完成')) return 'good' as const;
  return 'neutral' as const;
};

export default function InterviewHistoryPage() {
  const [records, setRecords] = useState<InterviewRecord[]>([]);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(
    async (targetPage = page, signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const response = await interviewApi.records(targetPage, PAGE_SIZE, signal);
        if (signal?.aborted) return;
        setRecords(response.records || []);
        setTotal(response.total || 0);
      } catch (caught) {
        if (!signal?.aborted) {
          setError(caught instanceof Error ? caught.message : '面试记录加载失败');
        }
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [page]
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(page, controller.signal);
    return () => controller.abort();
  }, [load, page]);

  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const summary = useMemo(() => {
    const completed = records.filter(
      (record) => (record.status || '').toLowerCase() === 'completed'
    ).length;
    const scores = records
      .map((record) => record.score)
      .filter((score): score is number => typeof score === 'number' && Number.isFinite(score));
    const average = scores.length
      ? scores.reduce((sum, score) => sum + score, 0) / scores.length
      : null;
    return { completed, average };
  }, [records]);

  return (
    <AppShell>
      <PageHeader
        eyebrow="Interview archive"
        title="面试复盘"
        description="回看每一场面试的真实综合评分、多维度评价、逐题问答、改进建议与事实核验信息。"
        action={
          <button
            type="button"
            className="btn btn-secondary"
            disabled={loading}
            onClick={() => void load(page)}
          >
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            刷新记录
          </button>
        }
      />

      <section className="mb-7 grid gap-4 sm:grid-cols-3">
        <div className="panel-flat p-5">
          <span className="text-xs text-muted">历史面试总数</span>
          <strong className="mt-4 block font-times text-3xl font-semibold text-ink">
            {total}
          </strong>
        </div>
        <div className="panel-flat p-5">
          <span className="text-xs text-muted">本页已完成</span>
          <strong className="mt-4 block font-times text-3xl font-semibold text-ink">
            {summary.completed}
          </strong>
        </div>
        <div className="panel-flat p-5">
          <span className="text-xs text-muted">本页平均评分</span>
          <strong className="mt-4 block font-times text-3xl font-semibold text-ink">
            {summary.average === null ? '—' : summary.average.toFixed(0)}
          </strong>
        </div>
      </section>

      {error ? (
        <ErrorState message={error} onRetry={() => void load(page)} />
      ) : loading && records.length === 0 ? (
        <LoadingState label="正在读取历史面试记录…" />
      ) : records.length === 0 ? (
        <EmptyState
          title="还没有历史面试"
          description="完成第一场校招综合面试后，这里会按时间展示岗位、难度、状态与评分，并可进入完整复盘报告。"
          actionLabel="开始一场面试"
          actionHref="/interview/new"
        />
      ) : (
        <div className="space-y-4">
          {records.map((record) => {
            const status = interviewStatus(record);
            return (
              <article
                key={record.id}
                className="panel group overflow-hidden transition hover:border-clay/30"
              >
                <Link
                  href={`/interviews/${record.id}`}
                  className="flex flex-col gap-5 p-5 sm:p-6 lg:flex-row lg:items-center"
                >
                  <div className="flex min-w-0 flex-1 items-start gap-4">
                    {typeof record.score === 'number' ? (
                      <ScoreRing score={record.score} size={90} label="评分" />
                    ) : (
                      <span className="flex h-[90px] w-[90px] shrink-0 items-center justify-center rounded-full border border-line bg-paper/45 font-times text-sm text-muted">
                        #{record.id}
                      </span>
                    )}
                    <div className="min-w-0 self-center">
                      <div className="flex flex-wrap items-center gap-2">
                        <h2 className="truncate font-serif text-lg font-semibold text-ink sm:text-xl">
                          {record.position_name || '校招综合面试'}
                        </h2>
                        <StatusPill tone={statusTone(record)}>{status}</StatusPill>
                      </div>
                      <p className="mt-2 text-sm text-muted">
                        {record.company_name || '未指定公司'} · {record.difficulty || '难度未设置'}
                      </p>
                      <div className="mt-3 flex flex-wrap gap-x-5 gap-y-2 text-xs text-muted">
                        <span className="flex items-center gap-1.5">
                          <CalendarDays className="h-3.5 w-3.5" />
                          {formatDateTime(record.created_at)}
                        </span>
                        <span className="flex items-center gap-1.5">
                          <Clock3 className="h-3.5 w-3.5" />
                          {formatDuration(record.duration)}
                        </span>
                        <span className="flex items-center gap-1.5">
                          <BriefcaseBusiness className="h-3.5 w-3.5" />
                          记录 #{record.id}
                        </span>
                      </div>
                    </div>
                  </div>
                  <div className="flex items-center justify-between gap-4 border-t border-line pt-4 lg:border-0 lg:pt-0">
                    <span className="text-xs text-muted">
                      {typeof record.answered_questions === 'number'
                        ? `已回答 ${record.answered_questions} 题`
                        : record.report
                          ? '报告已就绪'
                          : '进入查看详情'}
                    </span>
                    <span className="btn btn-secondary shrink-0">
                      查看复盘
                      <ArrowRight className="h-4 w-4 transition group-hover:translate-x-0.5" />
                    </span>
                  </div>
                </Link>
              </article>
            );
          })}

          {pageCount > 1 ? (
            <nav className="flex items-center justify-between gap-3 pt-4" aria-label="分页">
              <button
                type="button"
                className="btn btn-secondary"
                disabled={page <= 1 || loading}
                onClick={() => setPage((current) => Math.max(1, current - 1))}
              >
                <ChevronLeft className="h-4 w-4" />
                上一页
              </button>
              <span className="text-sm text-muted">
                第 <strong className="font-times text-ink">{page}</strong> / {pageCount} 页
              </span>
              <button
                type="button"
                className="btn btn-secondary"
                disabled={page >= pageCount || loading}
                onClick={() => setPage((current) => Math.min(pageCount, current + 1))}
              >
                下一页
                <ChevronRight className="h-4 w-4" />
              </button>
            </nav>
          ) : null}
        </div>
      )}
    </AppShell>
  );
}

