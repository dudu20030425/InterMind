'use client';

import Link from 'next/link';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Check,
  CircleAlert,
  FileText,
  RefreshCw,
  Star,
  Trash2,
  Upload,
} from 'lucide-react';
import { useConfirm, useToast } from '@/components/providers';
import { EmptyState, ErrorState, LoadingState, StatusPill } from '@/components/ui';
import { resumeApi } from '@/lib/api';
import { formatDateTime, formatFileSize } from '@/lib/format';
import { validateResumeFile } from '@/lib/interview';
import type { ResumeInfo } from '@/lib/types';

export function ResumeSection({ modelConfigured }: { modelConfigured: boolean }) {
  const toast = useToast();
  const confirm = useConfirm();
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [resumes, setResumes] = useState<ResumeInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [uploading, setUploading] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError(null);
    try {
      const response = await resumeApi.list(signal);
      if (!signal?.aborted) setResumes(response.resumes || []);
    } catch (caught) {
      if (!signal?.aborted) {
        setError(caught instanceof Error ? caught.message : '简历列表加载失败');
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

  const upload = async (file: File | undefined) => {
    if (!file) return;
    const fileError = validateResumeFile(file);
    if (fileError) {
      toast.error(fileError);
      return;
    }
    if (resumes.length >= 3) {
      toast.error('当前最多保留 3 份简历，请先删除一份旧简历');
      return;
    }
    if (!modelConfigured) {
      toast.error('请先在系统设置中配置并启用默认模型');
      return;
    }

    setUploading(true);
    try {
      await resumeApi.upload(file);
      toast.success('简历已上传并完成解析');
      await load();
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '简历上传失败');
    } finally {
      setUploading(false);
      if (inputRef.current) inputRef.current.value = '';
    }
  };

  const setDefault = async (id: number) => {
    setBusyId(id);
    try {
      await resumeApi.setDefault(id);
      toast.success('已设为默认简历');
      await load();
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '设置默认简历失败');
    } finally {
      setBusyId(null);
    }
  };

  const remove = async (resume: ResumeInfo) => {
    const accepted = await confirm({
      title: '删除这份简历？',
      detail: `“${resume.file_name}”将从你的简历库中删除，之后无法再用于面试或查看。此操作不可撤销。`,
      confirmLabel: '确认删除',
      danger: true,
    });
    if (!accepted) return;
    setBusyId(resume.id);
    try {
      await resumeApi.remove(resume.id);
      toast.success('简历已删除');
      await load();
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '简历删除失败');
    } finally {
      setBusyId(null);
    }
  };

  return (
    <section id="resumes" className="panel overflow-hidden">
      <div className="flex flex-col gap-5 border-b border-line px-6 py-6 sm:flex-row sm:items-center sm:justify-between sm:px-8">
        <div className="flex items-start gap-4">
          <span className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-clay-soft text-clay">
            <FileText className="h-5 w-5" />
          </span>
          <div>
            <p className="eyebrow mb-1">Résumé library</p>
            <h2 className="font-serif text-2xl font-semibold text-ink">简历管理</h2>
            <p className="mt-1 text-sm leading-6 text-muted">
              上传 PDF 简历并选择默认资料，系统会在面试准备与复盘中使用这些信息。
            </p>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => void load()}
            disabled={loading}
          >
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            刷新
          </button>
          <input
            ref={inputRef}
            className="sr-only"
            type="file"
            accept=".pdf,application/pdf"
            disabled={uploading || !modelConfigured || resumes.length >= 3}
            onChange={(event) => void upload(event.target.files?.[0])}
          />
          <button
            type="button"
            className="btn btn-primary"
            disabled={uploading || !modelConfigured || resumes.length >= 3}
            onClick={() => inputRef.current?.click()}
          >
            <Upload className="h-4 w-4" />
            {uploading ? '上传解析中…' : '上传简历'}
          </button>
        </div>
      </div>

      <div className="p-6 sm:p-8">
        {!modelConfigured ? (
          <div className="mb-6 flex flex-col gap-3 rounded-2xl border border-amber-500/25 bg-amber-500/5 px-4 py-3 text-sm text-amber-800 sm:flex-row sm:items-center sm:justify-between dark:text-amber-200">
            <span className="flex items-center gap-2">
              <CircleAlert className="h-4 w-4 shrink-0" />
              上传简历前需先配置并启用默认模型。
            </span>
            <Link href="/settings#models" className="font-medium underline underline-offset-4">
              前往模型设置
            </Link>
          </div>
        ) : null}

        {error ? (
          <ErrorState message={error} onRetry={() => void load()} />
        ) : loading && resumes.length === 0 ? (
          <LoadingState label="正在读取简历列表…" />
        ) : resumes.length === 0 ? (
          <EmptyState
            title="还没有可用简历"
            description="上传一份 PDF 简历后，即可仅凭简历开始校招面试；如同时选择源码项目，系统会综合使用两类资料。"
          />
        ) : (
          <div className="grid gap-3">
            {resumes.map((resume) => {
              const isDefault = resume.is_default === 1;
              return (
                <article
                  key={resume.id}
                  className={`group rounded-[22px] border p-4 transition sm:p-5 ${
                    isDefault
                      ? 'border-clay/35 bg-clay/5'
                      : 'border-line bg-paper/35 hover:border-clay/25'
                  }`}
                >
                  <div className="flex flex-col gap-5 lg:flex-row lg:items-center lg:justify-between">
                    <div className="flex min-w-0 items-start gap-4">
                      <span className="flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-panel text-clay shadow-sm">
                        <FileText className="h-5 w-5" />
                      </span>
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <h3 className="max-w-full truncate font-medium text-ink">
                            {resume.file_name}
                          </h3>
                          {isDefault ? (
                            <StatusPill tone="clay">
                              <Star className="mr-1 h-3 w-3 fill-current" />
                              默认简历
                            </StatusPill>
                          ) : null}
                          <StatusPill tone="good">
                            <Check className="mr-1 h-3 w-3" />
                            已入库可用
                          </StatusPill>
                        </div>
                        <dl className="mt-3 flex flex-wrap gap-x-6 gap-y-2 text-xs text-muted">
                          <div>
                            <dt className="inline">简历 ID：</dt>
                            <dd className="inline font-times text-ink">#{resume.id}</dd>
                          </div>
                          <div>
                            <dt className="inline">文件大小：</dt>
                            <dd className="inline">{formatFileSize(resume.file_size)}</dd>
                          </div>
                          <div>
                            <dt className="inline">上传时间：</dt>
                            <dd className="inline">{formatDateTime(resume.created_at)}</dd>
                          </div>
                          <div>
                            <dt className="inline">文件类型：</dt>
                            <dd className="inline uppercase">{resume.file_type || 'PDF'}</dd>
                          </div>
                        </dl>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2 lg:pl-6">
                      {!isDefault ? (
                        <button
                          type="button"
                          className="btn btn-secondary"
                          disabled={busyId === resume.id}
                          onClick={() => void setDefault(resume.id)}
                        >
                          <Star className="h-4 w-4" />
                          设为默认
                        </button>
                      ) : null}
                      <button
                        type="button"
                        className="icon-button text-danger hover:border-danger/30 hover:bg-danger/5 hover:text-danger"
                        disabled={busyId === resume.id}
                        aria-label={`删除 ${resume.file_name}`}
                        title="删除简历"
                        onClick={() => void remove(resume)}
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </div>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}

