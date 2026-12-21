'use client';

import Link from 'next/link';
import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowRight,
  BriefcaseBusiness,
  Check,
  ChevronRight,
  CircleAlert,
  Clock3,
  FileText,
  FolderCode,
  Gauge,
  Plus,
  Sparkles,
} from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import { useAuth } from '@/components/providers';
import { EmptyState, ErrorState, LoadingState, PageHeader, ScoreRing, StatusPill } from '@/components/ui';
import { interviewApi, modelApi, projectApi, resumeApi } from '@/lib/api';
import {
  formatDateTime,
  formatDuration,
  interviewStatus,
} from '@/lib/format';
import { normalizeEvaluation } from '@/lib/report';
import type {
  InterviewEvaluation,
  InterviewRecord,
  ProjectDTO,
  ProjectVersionDTO,
  ResumeInfo,
} from '@/lib/types';

interface DashboardData {
  resumes: ResumeInfo[];
  projects: Array<{ project: ProjectDTO; versions: ProjectVersionDTO[] }>;
  records: InterviewRecord[];
  totalRecords: number;
  modelConfigured: boolean;
  latestEvaluation: InterviewEvaluation | null;
}

const EMPTY_DATA: DashboardData = {
  resumes: [],
  projects: [],
  records: [],
  totalRecords: 0,
  modelConfigured: false,
  latestEvaluation: null,
};

export default function DashboardPage() {
  const { user } = useAuth();
  const [data, setData] = useState<DashboardData>(EMPTY_DATA);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError(null);
    try {
      const [resumeResult, projectResult, recordResult, modelResult] = await Promise.allSettled([
        resumeApi.list(signal),
        projectApi.list(signal),
        interviewApi.records(1, 100, signal),
        modelApi.check(signal),
      ]);
      if (signal?.aborted) return;

      const failures: string[] = [];
      const resumes =
        resumeResult.status === 'fulfilled' ? resumeResult.value.resumes || [] : [];
      if (resumeResult.status === 'rejected') failures.push('简历');

      const projects =
        projectResult.status === 'fulfilled' ? projectResult.value.projects || [] : [];
      if (projectResult.status === 'rejected') failures.push('源码项目');

      const projectRows = await Promise.all(
        projects.map(async (project) => {
          try {
            const result = await projectApi.versions(project.project_id, signal);
            return { project, versions: result.versions || [] };
          } catch {
            return { project, versions: [] };
          }
        })
      );
      if (signal?.aborted) return;

      const records =
        recordResult.status === 'fulfilled' ? recordResult.value.records || [] : [];
      const totalRecords =
        recordResult.status === 'fulfilled' ? recordResult.value.total || records.length : 0;
      if (recordResult.status === 'rejected') failures.push('面试记录');

      const modelConfigured =
        modelResult.status === 'fulfilled' ? Boolean(modelResult.value.configured) : false;
      if (modelResult.status === 'rejected') failures.push('模型配置');

      const latest = [...records]
        .filter((item) => (item.status || '').toLowerCase() === 'completed')
        .sort((a, b) => b.id - a.id)[0];
      let latestEvaluation: InterviewEvaluation | null = null;
      if (latest) {
        try {
          latestEvaluation = normalizeEvaluation(
            latest.id,
            await interviewApi.evaluation(latest.id, signal)
          );
        } catch {
          latestEvaluation =
            typeof latest.score === 'number'
              ? { report_id: latest.id, score: latest.score, comment: '', dimensions: [] }
              : null;
        }
      }

      setData({
        resumes,
        projects: projectRows,
        records,
        totalRecords,
        modelConfigured,
        latestEvaluation,
      });
      if (failures.length) {
        setError(`部分数据暂未加载：${failures.join('、')}。其余内容仍可正常使用。`);
      }
    } catch (caught) {
      if (!signal?.aborted) {
        setError(caught instanceof Error ? caught.message : '工作台数据加载失败');
      }
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const stats = useMemo(() => {
    const completed = data.records.filter(
      (record) => (record.status || '').toLowerCase() === 'completed'
    ).length;
    const readyProjects = data.projects.filter((row) =>
      row.versions.some((version) => version.version_status === 'READY')
    ).length;
    const defaultResume = data.resumes.find((resume) => resume.is_default === 1);
    const availableScores = data.records
      .map((record) => record.score)
      .filter((score): score is number => typeof score === 'number' && Number.isFinite(score));
    const averageScore = availableScores.length
      ? availableScores.reduce((sum, score) => sum + score, 0) / availableScores.length
      : null;
    return { completed, readyProjects, defaultResume, averageScore };
  }, [data]);

  const recentRecords = data.records.slice(0, 5);

  return (
    <AppShell>
      <PageHeader
        eyebrow="Workspace"
        title={`欢迎回来，${user?.username || '同学'}`}
        description="从现有资料继续练习，或快速开始一场新的校招综合面试。"
        action={
          <Link href="/interview/new" className="btn btn-primary">
            <Plus className="h-4 w-4" />
            新建面试
          </Link>
        }
      />

      {error ? (
        <div className="mb-6">
          <ErrorState message={error} onRetry={() => void load()} />
        </div>
      ) : null}

      {loading ? (
        <LoadingState label="正在汇总你的面试资料与历史表现…" />
      ) : (
        <div className="space-y-7">
          <section className="grid gap-6 xl:grid-cols-[1.45fr_0.85fr]">
            <div className="panel relative min-h-[318px] overflow-hidden p-7 sm:p-9">
              <div className="surface-grid pointer-events-none absolute inset-y-0 right-0 hidden w-[43%] opacity-45 lg:block" />
              <div className="relative z-10 flex h-full flex-col justify-between gap-8">
                <div className="max-w-xl">
                  <p className="eyebrow mb-4">Next interview</p>
                  <h2 className="font-serif text-3xl font-semibold leading-tight text-ink sm:text-4xl">
                    准备好一次真实、
                    <br />
                    有上下文追问的面试。
                  </h2>
                  <p className="mt-4 max-w-lg text-sm leading-7 text-muted">
                    你可以只选择简历或源码项目，也可以加入岗位 JD。系统会自动组织面试上下文。
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-3">
                  <Link href="/interview/new" className="btn btn-primary min-h-12 px-6">
                    创建模拟面试
                    <ArrowRight className="h-4 w-4" />
                  </Link>
                  <Link href="/profile" className="btn btn-secondary min-h-12">
                    检查面试资料
                  </Link>
                </div>
              </div>
              <span className="writing-vertical absolute right-7 top-8 hidden font-times text-[11px] uppercase tracking-[0.34em] text-clay/55 lg:block">
                Think · Answer · Review
              </span>
            </div>

            <div className="panel p-6 sm:p-7">
              <div className="mb-6 flex items-center justify-between">
                <div>
                  <p className="eyebrow mb-1">Readiness</p>
                  <h2 className="font-serif text-xl font-semibold text-ink">面试准备状态</h2>
                </div>
                <span className="flex h-10 w-10 items-center justify-center rounded-full bg-clay-soft text-clay">
                  <Sparkles className="h-[18px] w-[18px]" />
                </span>
              </div>
              <div className="space-y-2.5">
                <Link href="/profile" className="status-row group">
                  <span className="flex items-center gap-3">
                    <FileText className="h-4 w-4 text-clay" />
                    <span>
                      <strong className="block text-sm font-medium text-ink">简历</strong>
                      <small className="block text-xs text-muted">
                        {data.resumes.length
                          ? `${data.resumes.length} 份可用${
                              stats.defaultResume ? `，默认：${stats.defaultResume.file_name}` : ''
                            }`
                          : '尚未上传'}
                      </small>
                    </span>
                  </span>
                  <ChevronRight className="h-4 w-4 text-muted transition group-hover:translate-x-0.5 group-hover:text-clay" />
                </Link>
                <Link href="/profile#projects" className="status-row group">
                  <span className="flex items-center gap-3">
                    <FolderCode className="h-4 w-4 text-clay" />
                    <span>
                      <strong className="block text-sm font-medium text-ink">源码项目</strong>
                      <small className="block text-xs text-muted">
                        {stats.readyProjects
                          ? `${stats.readyProjects} 个项目含 READY 版本`
                          : data.projects.length
                            ? '项目尚在解析或索引'
                            : '尚未上传 ZIP 项目'}
                      </small>
                    </span>
                  </span>
                  <ChevronRight className="h-4 w-4 text-muted transition group-hover:translate-x-0.5 group-hover:text-clay" />
                </Link>
                <Link href="/settings#models" className="status-row group">
                  <span className="flex items-center gap-3">
                    {data.modelConfigured ? (
                      <Check className="h-4 w-4 text-sage" />
                    ) : (
                      <CircleAlert className="h-4 w-4 text-danger" />
                    )}
                    <span>
                      <strong className="block text-sm font-medium text-ink">面试模型</strong>
                      <small className="block text-xs text-muted">
                        {data.modelConfigured ? '默认模型已配置并启用' : '尚未启用默认模型'}
                      </small>
                    </span>
                  </span>
                  <ChevronRight className="h-4 w-4 text-muted transition group-hover:translate-x-0.5 group-hover:text-clay" />
                </Link>
              </div>
            </div>
          </section>

          <section className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {[
              {
                label: '历史面试',
                value: data.totalRecords,
                note: '来自历史面试记录',
                icon: BriefcaseBusiness,
              },
              {
                label: '已完成',
                value: stats.completed,
                note: '可查看复盘报告',
                icon: Check,
              },
              {
                label: '平均分',
                value: stats.averageScore === null ? '—' : stats.averageScore.toFixed(0),
                note: stats.averageScore === null ? '暂无评分数据' : '按返回评分计算',
                icon: Gauge,
              },
              {
                label: '最近时长',
                value: data.records[0]?.duration
                  ? formatDuration(data.records[0].duration)
                  : '—',
                note: data.records[0] ? '最近一次面试' : '暂无面试记录',
                icon: Clock3,
              },
            ].map((item) => {
              const Icon = item.icon;
              return (
                <div key={item.label} className="panel-flat p-5">
                  <div className="mb-5 flex items-center justify-between">
                    <span className="text-xs text-muted">{item.label}</span>
                    <Icon className="h-4 w-4 text-clay" />
                  </div>
                  <strong className="block truncate font-times text-3xl font-semibold text-ink">
                    {item.value}
                  </strong>
                  <span className="mt-1.5 block text-[11px] text-muted">{item.note}</span>
                </div>
              );
            })}
          </section>

          <section className="grid gap-6 xl:grid-cols-[1.25fr_0.75fr]">
            <div className="panel overflow-hidden">
              <div className="flex items-center justify-between border-b border-line px-6 py-5 sm:px-7">
                <div>
                  <p className="eyebrow mb-1">Recent interviews</p>
                  <h2 className="font-serif text-xl font-semibold text-ink">最近面试</h2>
                </div>
                <Link href="/interviews" className="btn btn-ghost">
                  全部记录
                  <ArrowRight className="h-4 w-4" />
                </Link>
              </div>

              {recentRecords.length === 0 ? (
                <div className="p-6 sm:p-7">
                  <EmptyState
                    title="还没有面试记录"
                    description="完成第一场校招综合面试后，这里会出现时间、岗位、状态与复盘入口。"
                    actionLabel="开始第一场面试"
                    actionHref="/interview/new"
                  />
                </div>
              ) : (
                <div className="divide-y divide-line">
                  {recentRecords.map((record) => (
                    <Link
                      key={record.id}
                      href={`/interviews/${record.id}`}
                      className="group flex items-center gap-4 px-6 py-4 transition hover:bg-clay-soft/35 sm:px-7"
                    >
                      <span className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-clay-soft/70 font-times text-sm font-bold text-clay">
                        #{record.id}
                      </span>
                      <span className="min-w-0 flex-1">
                        <strong className="block truncate text-sm font-medium text-ink">
                          {record.position_name || record.company_name || '校招综合面试'}
                        </strong>
                        <small className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted">
                          <span>{formatDateTime(record.created_at)}</span>
                          <span>{record.difficulty || '难度未设置'}</span>
                        </small>
                      </span>
                      <span className="hidden sm:block">
                        <StatusPill
                          tone={
                            interviewStatus(record).includes('进行')
                              ? 'clay'
                              : interviewStatus(record).includes('生成')
                                ? 'warn'
                                : interviewStatus(record).includes('失败')
                                  ? 'bad'
                                  : 'good'
                          }
                        >
                          {interviewStatus(record)}
                        </StatusPill>
                      </span>
                      <ChevronRight className="h-4 w-4 text-muted transition group-hover:translate-x-0.5 group-hover:text-clay" />
                    </Link>
                  ))}
                </div>
              )}
            </div>

            <div className="panel p-6 sm:p-7">
              <p className="eyebrow mb-1">Latest performance</p>
              <h2 className="font-serif text-xl font-semibold text-ink">最近面试表现</h2>
              {!data.latestEvaluation ? (
                <div className="mt-6 rounded-[22px] border border-dashed border-line p-6 text-center">
                  <Gauge className="mx-auto mb-3 h-6 w-6 text-clay/65" />
                  <p className="text-sm text-ink">暂无可展示的评估</p>
                  <p className="mt-2 text-xs leading-6 text-muted">
                    完成至少一道题并生成报告后，这里会显示真实评分与维度。
                  </p>
                </div>
              ) : (
                <div className="mt-6">
                  <div className="flex items-center justify-center py-2">
                    <ScoreRing score={data.latestEvaluation.score ?? 0} size={144} />
                  </div>
                  <div className="mt-6 space-y-4">
                    {data.latestEvaluation.dimensions.slice(0, 4).map((dimension) => (
                      <div key={dimension.dimension_name}>
                        <div className="mb-1.5 flex justify-between gap-3 text-xs">
                          <span className="truncate text-muted">{dimension.dimension_name}</span>
                          <span className="font-times font-semibold text-ink">
                            {dimension.score}
                          </span>
                        </div>
                        <div className="h-1.5 overflow-hidden rounded-full bg-clay-soft">
                          <div
                            className="h-full rounded-full bg-clay"
                            style={{ width: `${Math.max(0, Math.min(100, dimension.score))}%` }}
                          />
                        </div>
                      </div>
                    ))}
                    {data.latestEvaluation.dimensions.length === 0 ? (
                      <p className="text-center text-xs text-muted">本次评估未返回维度明细</p>
                    ) : null}
                  </div>
                </div>
              )}
            </div>
          </section>
        </div>
      )}
    </AppShell>
  );
}

