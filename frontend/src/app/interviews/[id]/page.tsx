'use client';

import Link from 'next/link';
import { useParams } from 'next/navigation';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  BookOpenText,
  CheckCircle2,
  ChevronDown,
  CircleAlert,
  Code2,
  FileCheck2,
  Lightbulb,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Target,
} from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import {
  EmptyState,
  ErrorState,
  LoadingState,
  ScoreRing,
  StatusPill,
} from '@/components/ui';
import { interviewApi } from '@/lib/api';
import { formatDateTime, formatDuration, interviewStatus } from '@/lib/format';
import {
  correctionStatusLabel,
  extractProjectReport,
  normalizeEvaluation,
  projectMethodLabel,
  type ProjectReport,
} from '@/lib/report';
import type {
  AnswerRecord,
  EvaluationDimension,
  InterviewEvaluation,
  InterviewRecord,
} from '@/lib/types';

interface ReportBundle {
  record: InterviewRecord | null;
  evaluation: (InterviewEvaluation & { report_id: number; score: number }) | null;
  answers: AnswerRecord[];
  evaluationError: string | null;
  answersError: string | null;
}

const EMPTY_BUNDLE: ReportBundle = {
  record: null,
  evaluation: null,
  answers: [],
  evaluationError: null,
  answersError: null,
};

function RadarChart({ dimensions }: { dimensions: EvaluationDimension[] }) {
  const count = dimensions.length;
  const size = 320;
  const center = size / 2;
  const radius = 112;
  if (count < 3) return null;

  const point = (index: number, ratio: number) => {
    const angle = (Math.PI * 2 * index) / count - Math.PI / 2;
    return [
      center + Math.cos(angle) * radius * ratio,
      center + Math.sin(angle) * radius * ratio,
    ];
  };
  const polygon = (ratio: number) =>
    dimensions.map((_, index) => point(index, ratio).join(',')).join(' ');
  const values = dimensions
    .map((dimension, index) =>
      point(index, Math.max(0, Math.min(100, dimension.score)) / 100).join(',')
    )
    .join(' ');

  return (
    <svg
      viewBox={`0 0 ${size} ${size}`}
      className="h-auto w-full max-w-[340px]"
      role="img"
      aria-label="多维度能力雷达图"
    >
      {[0.25, 0.5, 0.75, 1].map((ratio) => (
        <polygon
          key={ratio}
          points={polygon(ratio)}
          fill="none"
          stroke="rgb(var(--line))"
          strokeWidth="1"
        />
      ))}
      {dimensions.map((_, index) => {
        const [x, y] = point(index, 1);
        return (
          <line
            key={index}
            x1={center}
            y1={center}
            x2={x}
            y2={y}
            stroke="rgb(var(--line))"
            strokeWidth="1"
          />
        );
      })}
      <polygon
        points={values}
        fill="rgb(var(--clay) / 0.18)"
        stroke="rgb(var(--clay))"
        strokeWidth="2.5"
        strokeLinejoin="round"
      />
      {dimensions.map((dimension, index) => {
        const [x, y] = point(index, 1.19);
        return (
          <text
            key={dimension.dimension_name}
            x={x}
            y={y}
            textAnchor="middle"
            dominantBaseline="middle"
            fill="rgb(var(--muted))"
            fontSize="11"
          >
            {dimension.dimension_name.slice(0, 8)}
          </text>
        );
      })}
    </svg>
  );
}

function collectText(records: AnswerRecord[], field: keyof NonNullable<AnswerRecord['comment']>) {
  const seen = new Set<string>();
  return records
    .map((record) => {
      const value = record.comment?.[field];
      return typeof value === 'string' ? value.trim() : '';
    })
    .filter((value) => {
      if (!value || seen.has(value)) return false;
      seen.add(value);
      return true;
    });
}

function FactVerification({ report }: { report: ProjectReport }) {
  return (
    <section className="panel p-6 sm:p-8">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div>
          <p className="eyebrow mb-1">Fact verification</p>
          <h2 className="flex items-center gap-2 font-serif text-2xl font-semibold text-ink">
            <ShieldCheck className="h-5 w-5 text-clay" />
            事实核验与源码证据
          </h2>
          <p className="mt-2 text-sm leading-7 text-muted">
            仅展示已确认的项目事实错误，并标明纠错状态与可公开的核验证据。
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {report.projectId ? (
            <StatusPill>
              项目 {report.projectId} · 版本 {report.versionId}
            </StatusPill>
          ) : null}
        </div>
      </div>

      {report.facts.length === 0 ? (
        <div className="mt-6 rounded-[22px] border border-dashed border-line p-6 text-center text-sm text-muted">
          未发现已确认的事实错误。
        </div>
      ) : (
        <div className="mt-6 space-y-4">
          {report.facts.map((fact, index) => {
            return (
              <article
                key={`${fact.questionIndex || 'all'}-${fact.factIndex}-${index}`}
                className="rounded-[22px] border border-line bg-paper/35 p-5"
              >
                <div className="flex flex-wrap items-center gap-2">
                  {fact.questionIndex !== null ? (
                    <StatusPill>第 {fact.questionIndex} 题</StatusPill>
                  ) : null}
                  <StatusPill tone="bad">确认错误</StatusPill>
                  {fact.severity ? <StatusPill>等级 {fact.severity}</StatusPill> : null}
                  {fact.errorStatus ? (
                    <StatusPill>
                      纠错状态：{correctionStatusLabel(fact.errorStatus)}
                    </StatusPill>
                  ) : null}
                  {fact.methods.map((method, methodIndex) => (
                    <StatusPill key={`${method.method}-${methodIndex}`}>
                      {projectMethodLabel(method.method)}
                      {method.coverage ? ` · ${method.coverage}` : ''}
                    </StatusPill>
                  ))}
                </div>
                <p className="mt-3 font-medium leading-7 text-ink">{fact.claim || '未提供结论描述'}</p>
                {fact.quote && fact.quote !== fact.claim ? (
                  <p className="mt-2 text-sm leading-7 text-muted">
                    原始回答：{fact.quote}
                  </p>
                ) : null}
                {fact.reason ? (
                  <p className="mt-3 text-sm leading-7 text-rose-700">错误原因：{fact.reason}</p>
                ) : null}
                {fact.correction ? (
                  <p className="mt-3 rounded-2xl bg-sage/10 px-4 py-3 text-sm leading-7 text-sage">
                    源码支持的正确结论：{fact.correction}
                  </p>
                ) : null}
                {fact.derivation.length ? (
                  <p className="mt-3 text-xs leading-6 text-muted">
                    规则依据：{fact.derivation.join('；')}
                  </p>
                ) : null}
                {fact.evidence.length ? (
                  <div className="mt-4 space-y-3">
                    {fact.evidence.map((evidence, evidenceIndex) => (
                      <div
                        key={`${evidence.citationId}-${evidenceIndex}`}
                        className="rounded-2xl border border-line bg-panel p-4"
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <StatusPill
                            tone={
                              evidence.domain === 'private_project' ? 'clay' : 'neutral'
                            }
                          >
                            {evidence.domain === 'private_project'
                              ? 'Private Code RAG'
                              : 'Public Rule / RAG'}
                          </StatusPill>
                          {evidence.path ? (
                            <code className="break-all font-times text-xs text-ink">
                              {evidence.path}
                              {evidence.startLine
                                ? `:${evidence.startLine}-${
                                    evidence.endLine || evidence.startLine
                                  }`
                                : ''}
                            </code>
                          ) : null}
                        </div>
                        {evidence.quote ? (
                          <pre className="mt-3 max-h-56 overflow-auto whitespace-pre-wrap break-words font-times text-xs leading-6 text-muted">
                            {evidence.quote}
                          </pre>
                        ) : null}
                      </div>
                    ))}
                  </div>
                ) : null}
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}

export default function InterviewReportPage() {
  const params = useParams<{ id: string }>();
  const id = Number(params.id);
  const validId = Number.isSafeInteger(id) && id > 0;
  const [bundle, setBundle] = useState<ReportBundle>(EMPTY_BUNDLE);
  const [loading, setLoading] = useState(true);
  const [pageError, setPageError] = useState<string | null>(null);
  const [polling, setPolling] = useState(false);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());

  const load = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      if (!validId) return;
      if (!silent) setLoading(true);
      else setPolling(true);
      if (!silent) setPageError(null);
      try {
        const listResponse = await interviewApi.records(1, 1000, signal);
        if (signal?.aborted) return;
        const record =
          (listResponse.records || []).find((item) => Number(item.id) === id) || null;
        if (!record) {
          setBundle({ ...EMPTY_BUNDLE, record: null });
          setPageError('没有找到该面试记录，或当前账号无权查看。');
          return;
        }

        const status = (record.status || '').toLowerCase();
        const shouldLoadReport = status === 'completed';
        if (!shouldLoadReport) {
          setBundle({ ...EMPTY_BUNDLE, record });
          return;
        }

        const [evaluationResult, answersResult] = await Promise.allSettled([
          interviewApi.evaluation(id, signal),
          interviewApi.answers(id, signal),
        ]);
        if (signal?.aborted) return;

        let evaluation: ReportBundle['evaluation'] = null;
        let evaluationError: string | null = null;
        if (evaluationResult.status === 'fulfilled') {
          try {
            evaluation = normalizeEvaluation(id, evaluationResult.value);
          } catch (caught) {
            evaluationError =
              caught instanceof Error ? caught.message : '评价数据格式无效';
          }
        } else {
          evaluationError =
            evaluationResult.reason instanceof Error
              ? evaluationResult.reason.message
              : '评价数据暂不可用';
        }

        let answers: AnswerRecord[] = [];
        let answersError: string | null = null;
        if (answersResult.status === 'fulfilled') {
          answers = Array.isArray(answersResult.value.records)
            ? answersResult.value.records
            : [];
        } else {
          answersError =
            answersResult.reason instanceof Error
              ? answersResult.reason.message
              : '逐题记录暂不可用';
        }
        setBundle({ record, evaluation, answers, evaluationError, answersError });
        setPageError(null);
      } catch (caught) {
        if (!signal?.aborted) {
          const message = caught instanceof Error ? caught.message : '报告加载失败';
          if (silent) setBundle((current) => ({ ...current, evaluationError: message }));
          else setPageError(message);
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
          setPolling(false);
        }
      }
    },
    [id, validId]
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const isGenerating =
    bundle.record?.status?.toLowerCase() === 'completed' &&
    !bundle.evaluation &&
    !bundle.answers.length &&
    !bundle.record.report;

  useEffect(() => {
    if (!isGenerating) return;
    const timer = window.setInterval(() => void load(undefined, true), 5000);
    return () => window.clearInterval(timer);
  }, [isGenerating, load]);

  const projectReport = useMemo(
    () => extractProjectReport(bundle.answers),
    [bundle.answers]
  );
  const strengths = useMemo(() => collectText(bundle.answers, 'strengths'), [bundle.answers]);
  const weaknesses = useMemo(() => collectText(bundle.answers, 'weaknesses'), [bundle.answers]);
  const suggestions = useMemo(() => collectText(bundle.answers, 'suggestion'), [bundle.answers]);

  const toggle = (order: number) => {
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(order)) next.delete(order);
      else next.add(order);
      return next;
    });
  };

  if (loading) {
    return (
      <AppShell>
        <LoadingState label="正在读取面试记录、综合评估与逐题报告…" />
      </AppShell>
    );
  }

  if (pageError || !bundle.record) {
    return (
      <AppShell>
        <Link href="/interviews" className="btn btn-ghost mb-6 -ml-3">
          <ArrowLeft className="h-4 w-4" />
          返回面试复盘
        </Link>
        <ErrorState
          message={pageError || '未找到面试记录'}
          onRetry={() => void load()}
        />
      </AppShell>
    );
  }

  const record = bundle.record;
  const isCompleted = (record.status || '').toLowerCase() === 'completed';
  const isFailed = (record.status || '').toLowerCase() === 'failed';

  return (
    <AppShell>
      <div className="mb-7 flex flex-col gap-5 sm:flex-row sm:items-start sm:justify-between">
        <div>
          <Link href="/interviews" className="btn btn-ghost mb-5 -ml-3">
            <ArrowLeft className="h-4 w-4" />
            返回面试复盘
          </Link>
          <p className="eyebrow mb-2">Interview report · #{record.id}</p>
          <h1 className="font-serif text-3xl font-semibold tracking-tight text-ink md:text-4xl">
            {record.position_name || '校招综合面试'}
          </h1>
          <div className="mt-4 flex flex-wrap items-center gap-x-5 gap-y-2 text-sm text-muted">
            <span>{record.company_name || '未指定公司'}</span>
            <span>难度 {record.difficulty || '未设置'}</span>
            <span>{formatDateTime(record.created_at)}</span>
            <span>用时 {formatDuration(record.duration)}</span>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={
              isFailed
                ? 'bad'
                : isGenerating
                  ? 'warn'
                  : isCompleted
                    ? 'good'
                    : 'clay'
            }
          >
            {isGenerating ? '报告生成中' : interviewStatus(record)}
          </StatusPill>
          <button
            type="button"
            className="btn btn-secondary"
            disabled={polling}
            onClick={() => void load(undefined, true)}
          >
            <RefreshCw className={`h-4 w-4 ${polling ? 'animate-spin' : ''}`} />
            刷新
          </button>
        </div>
      </div>

      {isGenerating ? (
        <section className="panel mb-7 p-8 text-center">
          <RefreshCw className="mx-auto mb-4 h-7 w-7 animate-spin text-clay" />
          <h2 className="font-serif text-2xl font-semibold text-ink">报告正在生成</h2>
          <p className="mx-auto mt-3 max-w-xl text-sm leading-7 text-muted">
            面试已完成，但综合评估或逐题结果仍在生成。本页每 5 秒自动更新，不需要刷新浏览器。
          </p>
        </section>
      ) : !isCompleted ? (
        <EmptyState
          title={isFailed ? '本次面试未能正常完成' : '本次面试尚未结束'}
          description={
            isFailed
              ? '本次面试未能正常完成，因此没有生成可用报告。可以重新发起一场新面试。'
              : '报告会在面试正式结束后出现。'
          }
          actionLabel="发起新面试"
          actionHref="/interview/new"
        />
      ) : (
        <div className="space-y-7">
          {bundle.evaluation ? (
            <>
              <section className="panel grid gap-8 p-6 sm:p-8 lg:grid-cols-[auto_1fr] lg:items-center">
                <div className="flex flex-col items-center gap-4">
                  <ScoreRing score={bundle.evaluation.score} size={184} />
                  <StatusPill tone="clay">
                    <Sparkles className="mr-1 h-3 w-3" />
                    综合评估
                  </StatusPill>
                </div>
                <div>
                  <p className="eyebrow mb-2">Overall assessment</p>
                  <h2 className="font-serif text-2xl font-semibold text-ink">综合点评</h2>
                  <p className="mt-4 whitespace-pre-wrap text-base leading-8 text-muted">
                    {bundle.evaluation.comment || '本次评估暂无文字综合点评。'}
                  </p>
                  <div className="mt-6 flex flex-wrap gap-2">
                    <StatusPill>共 {bundle.answers.length} 道逐题记录</StatusPill>
                    <StatusPill>
                      {bundle.evaluation.dimensions.length} 个能力维度
                    </StatusPill>
                    {projectReport ? (
                      <StatusPill tone={projectReport.facts.length ? 'clay' : 'neutral'}>
                        {projectReport.facts.length} 条事实核验
                      </StatusPill>
                    ) : null}
                  </div>
                </div>
              </section>

              <section className="grid gap-6 xl:grid-cols-[0.75fr_1.25fr]">
                <div className="panel flex flex-col items-center p-6 sm:p-8">
                  <p className="eyebrow self-start">Capability profile</p>
                  <h2 className="mt-1 self-start font-serif text-2xl font-semibold text-ink">
                    能力画像
                  </h2>
                  <div className="mt-5 flex w-full justify-center">
                    {bundle.evaluation.dimensions.length >= 3 ? (
                      <RadarChart dimensions={bundle.evaluation.dimensions} />
                    ) : bundle.evaluation.dimensions.length ? (
                      <div className="w-full space-y-6 py-8">
                        {bundle.evaluation.dimensions.map((dimension) => (
                          <div key={dimension.dimension_name}>
                            <div className="mb-2 flex justify-between text-sm">
                              <span className="text-ink">{dimension.dimension_name}</span>
                              <strong className="font-times">{dimension.score}</strong>
                            </div>
                            <div className="h-2 overflow-hidden rounded-full bg-clay-soft">
                              <div
                                className="h-full rounded-full bg-clay"
                                style={{ width: `${dimension.score}%` }}
                              />
                            </div>
                          </div>
                        ))}
                      </div>
                    ) : (
                      <p className="py-16 text-sm text-muted">本次评估暂无维度评分。</p>
                    )}
                  </div>
                </div>

                <div className="panel p-6 sm:p-8">
                  <p className="eyebrow mb-1">Dimensions</p>
                  <h2 className="font-serif text-2xl font-semibold text-ink">多维度能力评分</h2>
                  {bundle.evaluation.dimensions.length === 0 ? (
                    <p className="mt-6 text-sm leading-7 text-muted">
                      本次评估响应没有包含维度明细。
                    </p>
                  ) : (
                    <div className="mt-6 grid gap-4 md:grid-cols-2">
                      {bundle.evaluation.dimensions.map((dimension, index) => (
                        <article
                          key={`${dimension.dimension_name}-${index}`}
                          className="rounded-[22px] border border-line bg-paper/35 p-5"
                        >
                          <div className="flex items-start justify-between gap-4">
                            <h3 className="font-medium text-ink">{dimension.dimension_name}</h3>
                            <strong className="font-times text-2xl text-clay">
                              {dimension.score}
                            </strong>
                          </div>
                          <div className="mt-4 h-1.5 overflow-hidden rounded-full bg-clay-soft">
                            <div
                              className="h-full rounded-full bg-clay"
                              style={{
                                width: `${Math.max(0, Math.min(100, dimension.score))}%`,
                              }}
                            />
                          </div>
                          <p className="mt-4 text-sm leading-7 text-muted">
                            {dimension.evaluation || '未返回该维度的文字说明。'}
                          </p>
                        </article>
                      ))}
                    </div>
                  )}
                </div>
              </section>
            </>
          ) : (
            <ErrorState
              message={bundle.evaluationError || '综合评估暂不可用'}
              onRetry={() => void load(undefined, true)}
            />
          )}

          {strengths.length || weaknesses.length || suggestions.length ? (
            <section className="grid gap-5 lg:grid-cols-3">
              {[
                {
                  title: '优势',
                  icon: CheckCircle2,
                  items: strengths,
                  tone: 'text-sage',
                },
                {
                  title: '待改进',
                  icon: Target,
                  items: weaknesses,
                  tone: 'text-clay',
                },
                {
                  title: '改进建议',
                  icon: Lightbulb,
                  items: suggestions,
                  tone: 'text-amber-700 dark:text-amber-300',
                },
              ].map((group) => {
                const Icon = group.icon;
                return (
                  <article key={group.title} className="panel p-6">
                    <h2 className="flex items-center gap-2 font-serif text-xl font-semibold text-ink">
                      <Icon className={`h-5 w-5 ${group.tone}`} />
                      {group.title}
                    </h2>
                    <p className="mt-1 text-[11px] text-muted">来自逐题评价结果</p>
                    {group.items.length ? (
                      <ul className="mt-4 space-y-3">
                        {group.items.slice(0, 5).map((item, index) => (
                          <li
                            key={`${item}-${index}`}
                            className="flex gap-2.5 text-sm leading-7 text-muted"
                          >
                            <span className={`mt-2 h-1.5 w-1.5 shrink-0 rounded-full bg-current ${group.tone}`} />
                            <span>{item}</span>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="mt-4 text-sm text-muted">本次接口未返回这一项。</p>
                    )}
                  </article>
                );
              })}
            </section>
          ) : null}

          {projectReport ? <FactVerification report={projectReport} /> : null}

          <section className="panel overflow-hidden">
            <div className="flex flex-col gap-3 border-b border-line px-6 py-6 sm:flex-row sm:items-end sm:justify-between sm:px-8">
              <div>
                <p className="eyebrow mb-1">Question review</p>
                <h2 className="font-serif text-2xl font-semibold text-ink">逐题问题与评价</h2>
                <p className="mt-2 text-sm text-muted">
                  展开每道题可查看原始问答、评分、关键点、优势不足、参考建议与思考过程。
                </p>
              </div>
              {bundle.answers.length ? (
                <StatusPill tone="good">已加载 {bundle.answers.length} 题</StatusPill>
              ) : null}
            </div>

            {bundle.answersError && !bundle.answers.length ? (
              <div className="p-6 sm:p-8">
                <ErrorState
                  message={bundle.answersError}
                  onRetry={() => void load(undefined, true)}
                />
              </div>
            ) : bundle.answers.length === 0 ? (
              <div className="p-6 sm:p-8">
                <EmptyState
                  title="没有可用的逐题评价"
                  description="本次面试暂无可展示的逐题记录；系统不会使用示例题或虚构评价填充。"
                />
              </div>
            ) : (
              <div className="divide-y divide-line">
                {bundle.answers.map((item) => {
                  const isOpen = expanded.has(item.order);
                  const comment = item.comment;
                  return (
                    <article key={item.order} className="px-5 py-5 sm:px-8">
                      <button
                        type="button"
                        className="flex w-full items-start gap-4 text-left"
                        aria-expanded={isOpen}
                        onClick={() => toggle(item.order)}
                      >
                        <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-clay-soft font-times text-sm font-bold text-clay">
                          {item.order}
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="block text-base font-medium leading-7 text-ink">
                            {item.content}
                          </span>
                          <span className="mt-2 flex flex-wrap items-center gap-2">
                            {comment ? (
                              <StatusPill
                                tone={
                                  comment.score >= 80
                                    ? 'good'
                                    : comment.score < 60
                                      ? 'bad'
                                      : 'warn'
                                }
                              >
                                得分 {comment.score}
                              </StatusPill>
                            ) : (
                              <StatusPill>暂无评分</StatusPill>
                            )}
                            {comment?.difficulty ? (
                              <StatusPill>难度 {comment.difficulty}</StatusPill>
                            ) : null}
                          </span>
                        </span>
                        <ChevronDown
                          className={`mt-2 h-5 w-5 shrink-0 text-muted transition ${
                            isOpen ? 'rotate-180' : ''
                          }`}
                        />
                      </button>

                      {isOpen ? (
                        <div className="mt-6 space-y-5 pl-0 sm:pl-14">
                          {Array.isArray(item.message) && item.message.length ? (
                            <div className="space-y-4">
                              {item.message.map((message, index) => (
                                <div
                                  key={index}
                                  className="overflow-hidden rounded-[22px] border border-line"
                                >
                                  <div className="bg-paper/45 px-4 py-3">
                                    <span className="text-[11px] font-medium uppercase tracking-wider text-clay">
                                      面试官提问
                                    </span>
                                    <p className="mt-1.5 text-sm leading-7 text-ink">
                                      {message.question}
                                    </p>
                                  </div>
                                  <div className="bg-panel px-4 py-3">
                                    <span className="text-[11px] font-medium uppercase tracking-wider text-muted">
                                      你的回答
                                    </span>
                                    <p className="mt-1.5 whitespace-pre-wrap text-sm leading-7 text-muted">
                                      {message.answer || '未保存回答文本'}
                                    </p>
                                  </div>
                                </div>
                              ))}
                            </div>
                          ) : (
                            <p className="rounded-2xl bg-paper/45 px-4 py-3 text-sm text-muted">
                              本次面试未保留该题的问答消息列表。
                            </p>
                          )}

                          {comment ? (
                            <>
                              <div className="grid gap-4 md:grid-cols-2">
                                {[
                                  ['关键点', comment.key_points],
                                  ['知识点', comment.know_points],
                                  ['优势', comment.strengths],
                                  ['不足', comment.weaknesses],
                                  ['改进建议', comment.suggestion],
                                  ['思考过程', comment.thinking],
                                ].map(([label, value]) =>
                                  value ? (
                                    <div
                                      key={label}
                                      className="rounded-[20px] border border-line bg-paper/30 p-4"
                                    >
                                      <h3 className="flex items-center gap-2 text-xs font-medium text-clay">
                                        {label === '关键点' ? (
                                          <BookOpenText className="h-3.5 w-3.5" />
                                        ) : null}
                                        {label}
                                      </h3>
                                      <p className="mt-2 whitespace-pre-wrap text-sm leading-7 text-muted">
                                        {value}
                                      </p>
                                    </div>
                                  ) : null
                                )}
                              </div>
                              {comment.reference ? (
                                <div className="rounded-[22px] border border-sage/20 bg-sage/5 p-5">
                                  <h3 className="flex items-center gap-2 text-sm font-medium text-sage">
                                    <FileCheck2 className="h-4 w-4" />
                                    参考答案
                                  </h3>
                                  <p className="mt-3 whitespace-pre-wrap text-sm leading-7 text-muted">
                                    {comment.reference}
                                  </p>
                                </div>
                              ) : null}
                            </>
                          ) : (
                            <p className="flex items-start gap-2 rounded-2xl bg-amber-500/5 px-4 py-3 text-sm text-amber-800 dark:text-amber-200">
                              <CircleAlert className="mt-1 h-4 w-4 shrink-0" />
                            本题暂无评价信息。
                          </p>
                          )}
                        </div>
                      ) : null}
                    </article>
                  );
                })}
              </div>
            )}
          </section>

          {record.report ? (
            <details className="panel overflow-hidden">
              <summary className="flex cursor-pointer list-none items-center justify-between gap-4 px-6 py-5 sm:px-8">
                <span>
                  <span className="eyebrow mb-1 block">Stored report</span>
                  <strong className="font-serif text-xl font-semibold text-ink">
                    完整报告原文
                  </strong>
                </span>
                <ChevronDown className="h-5 w-5 text-muted" />
              </summary>
              <div className="border-t border-line px-6 py-6 sm:px-8">
                <pre className="max-h-[520px] overflow-auto whitespace-pre-wrap break-words font-serif text-sm leading-8 text-muted">
                  {record.report}
                </pre>
              </div>
            </details>
          ) : null}
        </div>
      )}
    </AppShell>
  );
}

