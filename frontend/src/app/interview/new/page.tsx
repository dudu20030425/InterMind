'use client';

import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import {
  FormEvent,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  ArrowRight,
  BriefcaseBusiness,
  Check,
  CircleAlert,
  FileText,
  FolderCode,
  Gauge,
  RotateCcw,
  Server,
} from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import { useAuth, useToast } from '@/components/providers';
import { EmptyState, ErrorState, LoadingState, PageHeader, StatusPill } from '@/components/ui';
import { modelApi, projectApi, resumeApi } from '@/lib/api';
import { difficultyLabel } from '@/lib/format';
import {
  buildInterviewRequest,
  defaultResume,
  isReadyProjectVersion,
  validateInterviewDraft,
  type InterviewConfigDraft,
} from '@/lib/interview';
import { createAttemptId, saveLiveAttempt } from '@/lib/liveAttempt';
import type {
  ProjectDTO,
  ProjectVersionDetail,
  ProjectVersionDTO,
  ResumeInfo,
  UserModelItem,
} from '@/lib/types';

interface ReadyVersion {
  project: ProjectDTO;
  version: ProjectVersionDTO;
  detail: ProjectVersionDetail;
}

function NewInterviewContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { user } = useAuth();
  const toast = useToast();
  const queryProjectId = searchParams.get('projectId') || '';
  const queryVersionId = searchParams.get('versionId') || '';

  const [resumes, setResumes] = useState<ResumeInfo[]>([]);
  const [readyVersions, setReadyVersions] = useState<ReadyVersion[]>([]);
  const [models, setModels] = useState<UserModelItem[]>([]);
  const [configured, setConfigured] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [modelBusy, setModelBusy] = useState(false);
  const [starting, setStarting] = useState(false);
  const initialized = useRef(false);
  const startingRef = useRef(false);

  const [draft, setDraft] = useState<InterviewConfigDraft>({
    difficulty: '简单',
    positionName: '后端开发工程师',
    companyName: '',
    jobDescription: '',
  });

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setLoadError(null);
    try {
      const [resumeResponse, projectResponse, modelResponse, checkResponse] =
        await Promise.all([
          resumeApi.list(signal),
          projectApi.list(signal),
          modelApi.list(signal),
          modelApi.check(signal),
        ]);
      if (signal?.aborted) return;

      const readyRows: ReadyVersion[] = [];
      await Promise.all(
        (projectResponse.projects || []).map(async (project) => {
          try {
            const versionResponse = await projectApi.versions(project.project_id, signal);
            const versions = (versionResponse.versions || []).filter(
              (version) => version.version_status === 'READY'
            );
            await Promise.all(
              versions.map(async (version) => {
                try {
                  const detail = await projectApi.detail(
                    project.project_id,
                    version.version_id,
                    signal
                  );
                  if (isReadyProjectVersion(detail, project.project_id, version.version_id)) {
                    readyRows.push({ project, version, detail });
                  }
                } catch {
                  // A missing/stale version is never selectable.
                }
              })
            );
          } catch {
            // Keep other projects available if one version list fails.
          }
        })
      );
      if (signal?.aborted) return;

      readyRows.sort((a, b) =>
        `${a.project.name}-${a.version.version_no}`.localeCompare(
          `${b.project.name}-${b.version.version_no}`,
          'zh-CN'
        )
      );
      const resumeRows = resumeResponse.resumes || [];
      const modelRows = modelResponse.list || [];
      setResumes(resumeRows);
      setReadyVersions(readyRows);
      setModels(modelRows);
      setConfigured(Boolean(checkResponse.configured));

      if (!initialized.current) {
        initialized.current = true;
        const selectedResume = defaultResume(resumeRows);
        const matchingProject = readyRows.find(
          (row) =>
            row.project.project_id === queryProjectId &&
            row.version.version_id === queryVersionId
        );
        setDraft((current) => ({
          ...current,
          resumeId: selectedResume?.id,
          ...(matchingProject
            ? {
                projectId: matchingProject.project.project_id,
                versionId: matchingProject.version.version_id,
              }
            : {}),
        }));
      }
    } catch (caught) {
      if (!signal?.aborted) {
        setLoadError(caught instanceof Error ? caught.message : '面试配置加载失败');
      }
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [queryProjectId, queryVersionId]);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const defaultModel = useMemo(
    () => models.find((model) => model.is_default === 1) || null,
    [models]
  );
  const selectedProject = useMemo(
    () => readyVersions.find((row) => row.project.project_id === draft.projectId) || null,
    [draft.projectId, readyVersions]
  );
  const selectedVersion = useMemo(
    () =>
      readyVersions.find(
        (row) =>
          row.project.project_id === draft.projectId &&
          row.version.version_id === draft.versionId
      ) || null,
    [draft.projectId, draft.versionId, readyVersions]
  );
  const selectedResume = useMemo(
    () => resumes.find((resume) => resume.id === draft.resumeId) || null,
    [draft.resumeId, resumes]
  );

  const projectChoices = useMemo(() => {
    const map = new Map<string, ProjectDTO>();
    readyVersions.forEach((row) => map.set(row.project.project_id, row.project));
    return [...map.values()];
  }, [readyVersions]);

  const versionChoices = useMemo(
    () =>
      readyVersions.filter((row) => row.project.project_id === draft.projectId),
    [draft.projectId, readyVersions]
  );

  const selectModel = async (modelId: number) => {
    if (modelBusy || modelId === defaultModel?.id) return;
    setModelBusy(true);
    try {
      const detail = await modelApi.detail(modelId);
      await modelApi.update(modelId, {
        name: detail.name,
        model_key: detail.model_key,
        protocol: detail.protocol,
        base_url: detail.base_url,
        provider_name: detail.provider_name,
        default_params: detail.default_params || '{}',
        config_json: detail.config_json || '{}',
        scope: detail.scope || 7,
        status: 1,
        is_default: 1,
        ...(detail.meta_id ? { meta_id: detail.meta_id } : {}),
      });
      const nextModels = await modelApi.list();
      setModels(nextModels.list || []);
      setConfigured(true);
      toast.success('已切换本次账号的默认面试模型');
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '默认模型切换失败');
    } finally {
      setModelBusy(false);
    }
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (startingRef.current || starting) return;
    const validation = validateInterviewDraft(draft);
    if (validation) {
      toast.error(validation);
      return;
    }
    if (!configured || !defaultModel) {
      toast.error('请先配置并启用默认面试模型');
      return;
    }

    setStarting(true);
    startingRef.current = true;
    try {
      const request = buildInterviewRequest(draft);
      if (request.project_id && request.version_id) {
        const latest = await projectApi.detail(request.project_id, request.version_id);
        if (!isReadyProjectVersion(latest, request.project_id, request.version_id)) {
          toast.error('所选项目版本已不再就绪，请重新选择');
          await load();
          return;
        }
      }

      const id = createAttemptId();
      saveLiveAttempt({
        id,
        phase: 'prepared',
        userId: user!.id,
        createdAt: Date.now(),
        request,
        display: {
          resumeName: selectedResume?.file_name,
          projectName: selectedProject?.project.name,
          versionNo: selectedVersion?.version.version_no,
        },
      });
      router.push(`/interview/session/live?attempt=${encodeURIComponent(id)}`);
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '无法创建面试，请检查配置');
    } finally {
      startingRef.current = false;
      setStarting(false);
    }
  };

  const reset = () => {
    const resume = defaultResume(resumes);
    setDraft({
      resumeId: resume?.id,
      difficulty: '简单',
      positionName: '后端开发工程师',
      companyName: '',
      jobDescription: '',
    });
  };

  return (
    <AppShell>
      <PageHeader
        eyebrow="Campus interview"
        title="配置模拟面试"
        description="仅保留校招综合面试。简历与源码项目至少选择一项；JD 可选，存在时将作为智能 Agent 规划的重要岗位依据。"
        action={
          <Link href="/profile" className="btn btn-secondary">
            管理面试资料
          </Link>
        }
      />

      {loading ? (
        <LoadingState label="正在读取简历、可用项目版本与模型配置…" />
      ) : loadError ? (
        <ErrorState message={loadError} onRetry={() => void load()} />
      ) : resumes.length === 0 && readyVersions.length === 0 ? (
        <EmptyState
          title="还没有可用于面试的资料"
          description="至少上传一份简历，或上传一个源码 ZIP 并等待解析与索引进入 READY 状态。"
          actionLabel="前往个人资料"
          actionHref="/profile"
        />
      ) : (
        <form className="grid gap-7 xl:grid-cols-[1.3fr_0.7fr]" onSubmit={submit}>
          <div className="space-y-7">
            <section className="panel p-6 sm:p-8">
              <div className="mb-7">
                <p className="eyebrow mb-1">Interview context</p>
                <h2 className="font-serif text-2xl font-semibold text-ink">选择面试上下文</h2>
                <p className="mt-2 text-sm leading-7 text-muted">
                  系统会根据你选择的资料组织面试上下文，并保留项目版本与源码证据。
                </p>
              </div>

              <div className="grid gap-6 md:grid-cols-2">
                <label className="block">
                  <span className="mb-2 flex items-center justify-between gap-2 text-sm font-medium text-ink">
                    <span className="flex items-center gap-2">
                      <FileText className="h-4 w-4 text-clay" />
                      简历
                    </span>
                    <small className="font-normal text-muted">可选</small>
                  </span>
                  <select
                    className="select"
                    value={draft.resumeId || ''}
                    disabled={starting || resumes.length === 0}
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        resumeId: event.target.value ? Number(event.target.value) : undefined,
                      }))
                    }
                  >
                    <option value="">
                      {resumes.length ? '不使用简历' : '暂无简历'}
                    </option>
                    {resumes.map((resume) => (
                      <option key={resume.id} value={resume.id}>
                        {resume.file_name}
                        {resume.is_default === 1 ? '（默认）' : ''}
                      </option>
                    ))}
                  </select>
                  {resumes.length === 0 ? (
                    <Link
                      href="/profile#resumes"
                      className="mt-2 inline-block text-xs text-clay underline underline-offset-4"
                    >
                      去上传简历
                    </Link>
                  ) : null}
                </label>

                <label className="block">
                  <span className="mb-2 flex items-center justify-between gap-2 text-sm font-medium text-ink">
                    <span className="flex items-center gap-2">
                      <FolderCode className="h-4 w-4 text-clay" />
                      源码项目
                    </span>
                    <small className="font-normal text-muted">可选</small>
                  </span>
                  <select
                    className="select"
                    value={draft.projectId || ''}
                    disabled={starting || projectChoices.length === 0}
                    onChange={(event) => {
                      const projectId = event.target.value || undefined;
                      const firstVersion = readyVersions.find(
                        (row) => row.project.project_id === projectId
                      );
                      setDraft((current) => ({
                        ...current,
                        projectId,
                        versionId: firstVersion?.version.version_id,
                      }));
                    }}
                  >
                    <option value="">
                      {projectChoices.length ? '不使用源码项目' : '暂无 READY 项目'}
                    </option>
                    {projectChoices.map((project) => (
                      <option key={project.project_id} value={project.project_id}>
                        {project.name} · ID {project.project_id}
                      </option>
                    ))}
                  </select>
                  {projectChoices.length === 0 ? (
                    <Link
                      href="/profile#projects"
                      className="mt-2 inline-block text-xs text-clay underline underline-offset-4"
                    >
                      查看项目状态
                    </Link>
                  ) : null}
                </label>

                <label className="block md:col-span-2">
                  <span className="mb-2 flex items-center justify-between gap-2 text-sm font-medium text-ink">
                    <span>项目版本</span>
                    <small className="font-normal text-muted">
                      仅显示 READY 且索引成功的版本
                    </small>
                  </span>
                  <select
                    className="select"
                    value={draft.versionId || ''}
                    disabled={starting || !draft.projectId || versionChoices.length === 0}
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        versionId: event.target.value || undefined,
                      }))
                    }
                  >
                    <option value="">请选择项目版本</option>
                    {versionChoices.map((row) => (
                      <option
                        key={`${row.project.project_id}:${row.version.version_id}`}
                        value={row.version.version_id}
                      >
                        版本 {row.version.version_no} · version_id {row.version.version_id}
                      </option>
                    ))}
                  </select>
                  <span className="mt-2 block text-xs leading-6 text-muted">
                    请求会同时保留 project_id 与 version_id，系统会固定该版本并核验归属。
                  </span>
                </label>
              </div>
            </section>

            <section className="panel p-6 sm:p-8">
              <div className="mb-7">
                <p className="eyebrow mb-1">Role signals</p>
                <h2 className="font-serif text-2xl font-semibold text-ink">岗位与难度</h2>
              </div>

              <div className="grid gap-6 md:grid-cols-2">
                <label className="block">
                  <span className="mb-2 block text-sm font-medium text-ink">
                    岗位意向 <span className="text-clay">*</span>
                  </span>
                  <input
                    className="input"
                    value={draft.positionName}
                    maxLength={100}
                    disabled={starting}
                    placeholder="例如：Java 后端开发工程师"
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        positionName: event.target.value,
                      }))
                    }
                  />
                </label>
                <label className="block">
                  <span className="mb-2 block text-sm font-medium text-ink">
                    面试难度 <span className="text-clay">*</span>
                  </span>
                  <select
                    className="select"
                    value={draft.difficulty}
                    disabled={starting}
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        difficulty: event.target.value,
                      }))
                    }
                  >
                    {['简单', '中等', '复杂'].map((value) => (
                      <option key={value} value={value}>
                        {difficultyLabel(value)}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="block md:col-span-2">
                  <span className="mb-2 block text-sm font-medium text-ink">目标公司</span>
                  <input
                    className="input"
                    value={draft.companyName}
                    maxLength={100}
                    disabled={starting}
                    placeholder="可选，例如：某科技公司"
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        companyName: event.target.value,
                      }))
                    }
                  />
                </label>
                <label className="block md:col-span-2">
                  <span className="mb-2 flex items-center justify-between gap-3 text-sm font-medium text-ink">
                    <span>岗位 JD</span>
                    <small className="font-normal text-muted">
                      可选 · {new TextEncoder().encode(draft.jobDescription).length} / 8192 bytes
                    </small>
                  </span>
                  <textarea
                    className="textarea min-h-40"
                    value={draft.jobDescription}
                    disabled={starting}
                    placeholder="粘贴岗位职责、任职要求或校招说明。JD 会与简历、源码项目共同进入面试规划。"
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        jobDescription: event.target.value,
                      }))
                    }
                  />
                </label>
              </div>
            </section>
          </div>

          <aside className="space-y-5 xl:sticky xl:top-8 xl:self-start">
            <section className="panel p-6">
              <p className="eyebrow mb-1">Model</p>
              <h2 className="flex items-center gap-2 font-serif text-xl font-semibold text-ink">
                <Server className="h-5 w-5 text-clay" />
                面试模型
              </h2>
              {!configured || !defaultModel ? (
                <div className="mt-5 rounded-2xl border border-amber-500/25 bg-amber-500/5 p-4">
                  <p className="flex items-start gap-2 text-sm leading-6 text-amber-800 dark:text-amber-200">
                    <CircleAlert className="mt-1 h-4 w-4 shrink-0" />
                    当前账号尚无默认启用模型，请先完成模型配置再创建面试。
                  </p>
                  <Link href="/settings#models" className="btn btn-secondary mt-4 w-full">
                    前往模型设置
                  </Link>
                </div>
              ) : (
                <>
                  <select
                    className="select mt-5"
                    value={defaultModel.id}
                    disabled={modelBusy || starting}
                    onChange={(event) => void selectModel(Number(event.target.value))}
                  >
                    {models.map((model) => (
                      <option key={model.id} value={model.id}>
                        {model.name} · {model.model_key}
                      </option>
                    ))}
                  </select>
                  <p className="mt-2 text-xs leading-6 text-muted">
                    切换模型会更新账号的默认启用模型，后续面试将使用新的模型选择。
                  </p>
                </>
              )}
            </section>

            <section className="panel p-6">
              <p className="eyebrow mb-1">Summary</p>
              <h2 className="font-serif text-xl font-semibold text-ink">本次面试</h2>
              <div className="mt-5 space-y-4">
                <div className="flex items-start justify-between gap-4 text-sm">
                  <span className="text-muted">简历</span>
                  <span className="max-w-[65%] text-right text-ink">
                    {selectedResume?.file_name || '不使用'}
                  </span>
                </div>
                <div className="h-px bg-line" />
                <div className="flex items-start justify-between gap-4 text-sm">
                  <span className="text-muted">源码项目</span>
                  <span className="max-w-[65%] text-right text-ink">
                    {selectedVersion
                      ? `${selectedVersion.project.name} · v${selectedVersion.version.version_no}`
                      : selectedProject
                        ? '请选择版本'
                        : '不使用'}
                  </span>
                </div>
                <div className="h-px bg-line" />
                <div className="flex items-start justify-between gap-4 text-sm">
                  <span className="text-muted">岗位</span>
                  <span className="max-w-[65%] text-right text-ink">
                    {draft.positionName || '未填写'}
                  </span>
                </div>
                <div className="h-px bg-line" />
                <div className="flex items-start justify-between gap-4 text-sm">
                  <span className="text-muted">难度</span>
                  <StatusPill tone="clay">{draft.difficulty}</StatusPill>
                </div>
                <div className="h-px bg-line" />
                <div className="flex items-start justify-between gap-4 text-sm">
                  <span className="text-muted">JD</span>
                  <span className="text-ink">
                    {draft.jobDescription.trim() ? '已填写' : '未填写'}
                  </span>
                </div>
              </div>

              {draft.resumeId || draft.versionId ? (
                <p className="mt-5 flex items-start gap-2 rounded-2xl bg-sage/10 px-4 py-3 text-xs leading-6 text-sage">
                  <Check className="mt-1 h-4 w-4 shrink-0" />
                  输入满足“简历或项目至少一项”的业务规则。
                </p>
              ) : (
                <p className="mt-5 flex items-start gap-2 rounded-2xl bg-danger/5 px-4 py-3 text-xs leading-6 text-danger">
                  <CircleAlert className="mt-1 h-4 w-4 shrink-0" />
                  请至少选择一份简历或一个可用项目版本。
                </p>
              )}

              <button
                type="submit"
                className="btn btn-primary mt-6 min-h-12 w-full"
                disabled={
                  starting ||
                  modelBusy ||
                  !configured ||
                  !defaultModel ||
                  (!draft.resumeId && !draft.versionId)
                }
              >
                {starting ? '正在核验并启动…' : '开始校招综合面试'}
                {!starting ? <ArrowRight className="h-4 w-4" /> : null}
              </button>
              <button
                type="button"
                className="btn btn-ghost mt-2 w-full"
                disabled={starting}
                onClick={reset}
              >
                <RotateCcw className="h-4 w-4" />
                重置为默认值
              </button>
            </section>

            <div className="rounded-[22px] border border-line bg-panel/55 p-5 text-xs leading-6 text-muted">
              <strong className="mb-1 flex items-center gap-2 text-sm font-medium text-ink">
                <BriefcaseBusiness className="h-4 w-4 text-clay" />
                真实链路
              </strong>
              创建面试后将直接进入现有校招 SSE
              流程；答案评估、动态追问、事实核验和报告均由 InterMind 智能引擎完成。
            </div>
          </aside>
        </form>
      )}
    </AppShell>
  );
}

export default function NewInterviewPage() {
  return (
    <Suspense
      fallback={
        <AppShell>
          <LoadingState label="正在打开面试配置…" />
        </AppShell>
      }
    >
      <NewInterviewContent />
    </Suspense>
  );
}

