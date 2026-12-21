'use client';

import Link from 'next/link';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowRight,
  CheckCircle2,
  Clock3,
  Code2,
  FolderCode,
  History,
  Plus,
  RefreshCw,
  Upload,
  X,
} from 'lucide-react';
import { useToast } from '@/components/providers';
import { EmptyState, ErrorState, LoadingState, StatusPill } from '@/components/ui';
import { projectApi } from '@/lib/api';
import { formatDateTime, statusLabel } from '@/lib/format';
import { createRequestKey, validateProjectZip } from '@/lib/interview';
import type {
  ProjectDTO,
  ProjectSubmissionResult,
  ProjectVersionDetail,
  ProjectVersionDTO,
} from '@/lib/types';

interface ProjectRow {
  project: ProjectDTO;
  versions: Array<{ version: ProjectVersionDTO; detail: ProjectVersionDetail | null }>;
}

interface UploadDialogState {
  mode: 'project' | 'version';
  project?: ProjectDTO;
}

const versionTone = (status: string): 'good' | 'warn' | 'bad' | 'neutral' => {
  if (status === 'READY') return 'good';
  if (status === 'FAILED') return 'bad';
  if (status === 'PENDING' || status === 'PROCESSING') return 'warn';
  return 'neutral';
};

const jobTone = (status: string): 'good' | 'warn' | 'bad' | 'neutral' => {
  if (status === 'SUCCEEDED') return 'good';
  if (status === 'FAILED') return 'bad';
  if (status === 'PENDING' || status === 'RUNNING') return 'warn';
  return 'neutral';
};

function ProjectUploadDialog({
  state,
  onClose,
  onSubmitted,
}: {
  state: UploadDialogState;
  onClose: () => void;
  onSubmitted: (result: ProjectSubmissionResult) => void;
}) {
  const toast = useToast();
  const [name, setName] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [consent, setConsent] = useState(false);
  const [requestKey, setRequestKey] = useState(createRequestKey);
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const changeName = (value: string) => {
    setName(value);
    setRequestKey(createRequestKey());
  };

  const changeFile = (next: File | null) => {
    setFile(next);
    setRequestKey(createRequestKey());
  };

  const submit = async () => {
    if (submitting) return;
    setFormError(null);
    const zipError = validateProjectZip(file);
    if (zipError) {
      setFormError(zipError);
      return;
    }
    const trimmed = name.trim();
    if (state.mode === 'project' && (!trimmed || Array.from(trimmed).length > 255)) {
      setFormError('请输入 1 至 255 个字符的项目名称');
      return;
    }
    setSubmitting(true);
    try {
      const result =
        state.mode === 'project'
          ? await projectApi.create(file!, trimmed, requestKey, consent)
          : await projectApi.createVersion(
              state.project!.project_id,
              file!,
              requestKey,
              consent
            );
      toast.success(
        result.reused ? '已复用同一提交结果' : '项目已提交解析与源码索引'
      );
      onSubmitted(result);
    } catch (caught) {
      setFormError(caught instanceof Error ? caught.message : '项目上传失败，请重试');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-[80] flex items-center justify-center bg-black/45 p-4 backdrop-blur-sm"
      role="presentation"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !submitting) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="project-dialog-title"
        className="max-h-[90vh] w-full max-w-xl overflow-y-auto rounded-[28px] border border-line bg-panel p-6 shadow-float sm:p-8"
      >
        <div className="flex items-start justify-between gap-4">
          <div>
            <p className="eyebrow mb-1">
              {state.mode === 'project' ? 'New project' : 'New version'}
            </p>
            <h2 id="project-dialog-title" className="font-serif text-2xl font-semibold text-ink">
              {state.mode === 'project'
                ? '上传源码项目'
                : `为“${state.project?.name}”上传新版本`}
            </h2>
          </div>
          <button
            type="button"
            className="icon-button"
            aria-label="关闭上传窗口"
            disabled={submitting}
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="mt-6 space-y-5">
          {state.mode === 'project' ? (
            <label className="block">
              <span className="mb-2 block text-sm font-medium text-ink">
                项目名称 <span className="text-clay">*</span>
              </span>
              <input
                className="input"
                value={name}
                maxLength={255}
                disabled={submitting}
                placeholder="例如：城市热岛监测平台"
                onChange={(event) => changeName(event.target.value)}
              />
              <span className="mt-2 block text-xs text-muted">
                名称用于展示；系统仍以独立 project_id 区分同名项目。
              </span>
            </label>
          ) : (
            <div className="rounded-2xl border border-line bg-paper/50 px-4 py-3 text-xs text-muted">
              目标项目：{state.project?.name} · project_id{' '}
              <strong className="font-times text-ink">{state.project?.project_id}</strong>
            </div>
          )}

          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">
              项目源码 ZIP <span className="text-clay">*</span>
            </span>
            <span className="relative flex min-h-36 cursor-pointer flex-col items-center justify-center rounded-[22px] border border-dashed border-line bg-paper/40 px-5 text-center transition hover:border-clay/45 hover:bg-clay-soft/25">
              <Upload className="mb-3 h-7 w-7 text-clay" />
              <strong className="text-sm font-medium text-ink">
                {file ? file.name : '点击选择一个 ZIP 文件'}
              </strong>
              <span className="mt-1 text-xs text-muted">
                {file
                  ? `${(file.size / 1024 / 1024).toFixed(2)} MiB · 提交后由系统解析`
                  : '仅支持 .zip，文件不超过 20 MiB'}
              </span>
              <input
                className="sr-only"
                type="file"
                accept=".zip,application/zip"
                disabled={submitting}
                onChange={(event) => changeFile(event.target.files?.[0] || null)}
              />
            </span>
          </label>

          <label className="flex items-start gap-3 rounded-2xl border border-line bg-paper/35 p-4 text-sm leading-6 text-muted">
            <input
              className="mt-1 h-4 w-4 accent-[rgb(var(--clay))]"
              type="checkbox"
              checked={consent}
              disabled={submitting}
              onChange={(event) => {
                setConsent(event.target.checked);
                setRequestKey(createRequestKey());
              }}
            />
            <span>
              我允许系统在必要的事实核验中向已配置模型发送与问题相关的源码片段。不勾选时仍可提交，具体可用性由项目索引策略决定。
            </span>
          </label>

          {formError ? (
            <p
              role="alert"
              className="rounded-2xl border border-danger/25 bg-danger/5 px-4 py-3 text-sm leading-6 text-danger"
            >
              {formError}
            </p>
          ) : null}

          <div className="flex justify-end gap-3 pt-2">
            <button
              type="button"
              className="btn btn-secondary"
              disabled={submitting}
              onClick={onClose}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={submitting}
              onClick={() => void submit()}
            >
              {submitting ? '正在提交…' : '提交并开始解析'}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

export function ProjectSection() {
  const toast = useToast();
  const [rows, setRows] = useState<ProjectRow[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [dialog, setDialog] = useState<UploadDialogState | null>(null);
  const [lastSubmitted, setLastSubmitted] = useState<ProjectSubmissionResult | null>(null);
  const loadingRef = useRef(false);

  const load = useCallback(async (signal?: AbortSignal, silent = false) => {
    if (loadingRef.current) return;
    loadingRef.current = true;
    if (!silent) setLoading(true);
    if (!silent) setError(null);
    try {
      const response = await projectApi.list(signal);
      const projects = response.projects || [];
      const nextRows = await Promise.all(
        projects.map(async (project): Promise<ProjectRow> => {
          try {
            const versionResponse = await projectApi.versions(project.project_id, signal);
            const versions = await Promise.all(
              (versionResponse.versions || []).map(async (version) => {
                try {
                  const detail = await projectApi.detail(
                    project.project_id,
                    version.version_id,
                    signal
                  );
                  return { version, detail };
                } catch {
                  return { version, detail: null };
                }
              })
            );
            return { project, versions };
          } catch {
            return { project, versions: [] };
          }
        })
      );
      if (!signal?.aborted) setRows(nextRows);
    } catch (caught) {
      if (!signal?.aborted) {
        setError(caught instanceof Error ? caught.message : '项目列表加载失败');
      }
    } finally {
      loadingRef.current = false;
      if (!signal?.aborted && !silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const hasPending = useMemo(
    () =>
      rows.some((row) =>
        row.versions.some(
          ({ version, detail }) =>
            ['PENDING', 'PROCESSING'].includes(version.version_status) ||
            ['PENDING', 'RUNNING'].includes(detail?.job.status || '')
        )
      ),
    [rows]
  );

  useEffect(() => {
    if (!hasPending) return;
    const timer = window.setInterval(() => void load(undefined, true), 5000);
    return () => window.clearInterval(timer);
  }, [hasPending, load]);

  const onSubmitted = (result: ProjectSubmissionResult) => {
    setLastSubmitted(result);
    setDialog(null);
    void load(undefined, true);
  };

  const readyVersionCount = rows.reduce(
    (total, row) =>
      total +
      row.versions.filter(
        ({ version, detail }) =>
          version.version_status === 'READY' && detail?.job.status === 'SUCCEEDED'
      ).length,
    0
  );

  return (
    <section id="projects" className="panel overflow-hidden">
      <div className="flex flex-col gap-5 border-b border-line px-6 py-6 sm:flex-row sm:items-center sm:justify-between sm:px-8">
        <div className="flex items-start gap-4">
          <span className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-clay-soft text-clay">
            <FolderCode className="h-5 w-5" />
          </span>
          <div>
            <p className="eyebrow mb-1">Source projects</p>
            <h2 className="font-serif text-2xl font-semibold text-ink">源码项目管理</h2>
            <p className="mt-1 text-sm leading-6 text-muted">
              上传 ZIP 后由系统完成项目解析、版本管理与 CodeRAG 索引；仅完整就绪的版本可用于面试。
            </p>
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => void load()}
            disabled={loading}
          >
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => setDialog({ mode: 'project' })}
          >
            <Plus className="h-4 w-4" />
            上传项目
          </button>
        </div>
      </div>

      <div className="p-6 sm:p-8">
        {lastSubmitted ? (
          <div className="mb-6 rounded-[22px] border border-sage/25 bg-sage/5 p-4 text-sm">
            <div className="flex items-start gap-3">
              <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-sage" />
              <div className="min-w-0 flex-1">
                <strong className="block text-ink">项目提交已受理</strong>
                <p className="mt-1 break-all text-xs leading-6 text-muted">
                  project_id <span className="font-times text-ink">{lastSubmitted.project_id}</span>
                  {' · '}version_id{' '}
                  <span className="font-times text-ink">{lastSubmitted.version_id}</span>
                  {' · '}job_id <span className="font-times text-ink">{lastSubmitted.job_id}</span>
                </p>
              </div>
              <button
                type="button"
                className="text-muted hover:text-ink"
                aria-label="关闭提交结果"
                onClick={() => setLastSubmitted(null)}
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>
        ) : null}

        {error ? (
          <ErrorState message={error} onRetry={() => void load()} />
        ) : loading && rows.length === 0 ? (
          <LoadingState label="正在读取项目、版本与索引状态…" />
        ) : rows.length === 0 ? (
          <EmptyState
            title="还没有源码项目"
            description="上传一个不超过 20 MiB 的 ZIP 项目包。解析和索引完成后，可将指定 READY 版本带入面试。"
          />
        ) : (
          <div className="space-y-5">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-muted">
              <span>共 {rows.length} 个项目</span>
              <span>{readyVersionCount} 个版本可用于面试</span>
              {hasPending ? (
                <span className="flex items-center gap-1.5 text-clay">
                  <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                  正在自动刷新解析与索引状态
                </span>
              ) : null}
            </div>

            {rows.map(({ project, versions }) => (
              <article key={project.project_id} className="overflow-hidden rounded-[24px] border border-line">
                <div className="flex flex-col gap-4 bg-paper/45 px-5 py-5 sm:flex-row sm:items-center sm:justify-between">
                  <div className="flex min-w-0 items-start gap-4">
                    <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-panel text-clay shadow-sm">
                      <Code2 className="h-[18px] w-[18px]" />
                    </span>
                    <div className="min-w-0">
                      <h3 className="truncate font-medium text-ink">{project.name}</h3>
                      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-muted">
                        <span>
                          project_id{' '}
                          <strong className="font-times text-ink">{project.project_id}</strong>
                        </span>
                        <span>更新于 {formatDateTime(project.updated_at)}</span>
                        {project.active_version_id ? (
                          <span>
                            活动版本{' '}
                            <strong className="font-times text-ink">
                              {project.active_version_id}
                            </strong>
                          </span>
                        ) : null}
                      </div>
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-secondary shrink-0"
                    onClick={() => setDialog({ mode: 'version', project })}
                  >
                    <Upload className="h-4 w-4" />
                    上传新版本
                  </button>
                </div>

                <div className="divide-y divide-line bg-panel">
                  {versions.length === 0 ? (
                    <p className="px-5 py-6 text-center text-sm text-muted">
                      未返回项目版本，请刷新后重试。
                    </p>
                  ) : (
                    versions.map(({ version, detail }) => {
                      const job = detail?.job;
                      const canInterview =
                        version.version_status === 'READY' && job?.status === 'SUCCEEDED';
                      return (
                        <div
                          key={version.version_id}
                          className="flex flex-col gap-4 px-5 py-4 lg:flex-row lg:items-center lg:justify-between"
                        >
                          <div className="flex min-w-0 items-start gap-4">
                            <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-clay-soft/70 text-clay">
                              <History className="h-4 w-4" />
                            </span>
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <strong className="text-sm font-medium text-ink">
                                  版本 {version.version_no}
                                </strong>
                                <StatusPill tone={versionTone(version.version_status)}>
                                  {statusLabel(version.version_status)}
                                </StatusPill>
                                {job ? (
                                  <StatusPill tone={jobTone(job.status)}>
                                    索引：{statusLabel(job.status)}
                                  </StatusPill>
                                ) : (
                                  <StatusPill>索引状态未返回</StatusPill>
                                )}
                              </div>
                              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-muted">
                                <span>
                                  version_id{' '}
                                  <strong className="font-times text-ink">
                                    {version.version_id}
                                  </strong>
                                </span>
                                {job?.phase ? (
                                  <span>
                                    阶段{' '}
                                    <strong className="font-times text-ink">
                                      {job.phase}
                                    </strong>
                                  </span>
                                ) : null}
                                <span>创建于 {formatDateTime(version.created_at)}</span>
                                {detail?.stats ? (
                                  <span>
                                    {detail.stats.included_count} 个文件 ·{' '}
                                    {detail.stats.included_bytes} bytes
                                  </span>
                                ) : null}
                              </div>
                              {job?.failure_code ? (
                                <p className="mt-2 text-xs text-danger">
                                  失败代码：{job.failure_code}
                                </p>
                              ) : null}
                            </div>
                          </div>

                          {canInterview ? (
                            <Link
                              href={`/interview/new?projectId=${encodeURIComponent(
                                project.project_id
                              )}&versionId=${encodeURIComponent(version.version_id)}`}
                              className="btn btn-secondary shrink-0"
                            >
                              用于面试
                              <ArrowRight className="h-4 w-4" />
                            </Link>
                          ) : (
                            <span className="flex shrink-0 items-center gap-1.5 text-xs text-muted">
                              {['PENDING', 'PROCESSING'].includes(version.version_status) ||
                              ['PENDING', 'RUNNING'].includes(job?.status || '') ? (
                                <Clock3 className="h-4 w-4" />
                              ) : null}
                              暂不可用于面试
                            </span>
                          )}
                        </div>
                      );
                    })
                  )}
                </div>
              </article>
            ))}
          </div>
        )}
      </div>

      {dialog ? (
        <ProjectUploadDialog
          state={dialog}
          onClose={() => setDialog(null)}
          onSubmitted={onSubmitted}
        />
      ) : null}
    </section>
  );
}

