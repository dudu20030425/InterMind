'use client';

import { useCallback, useEffect, useState } from 'react';
import { UserRound } from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import { ProjectSection } from '@/components/profile/ProjectSection';
import { ResumeSection } from '@/components/profile/ResumeSection';
import { useAuth } from '@/components/providers';
import { PageHeader, StatusPill } from '@/components/ui';
import { modelApi } from '@/lib/api';

export default function ProfilePage() {
  const { user } = useAuth();
  const [modelConfigured, setModelConfigured] = useState(false);
  const [checkingModel, setCheckingModel] = useState(true);

  const checkModel = useCallback(async (signal?: AbortSignal) => {
    setCheckingModel(true);
    try {
      const response = await modelApi.check(signal);
      if (!signal?.aborted) setModelConfigured(Boolean(response.configured));
    } catch {
      if (!signal?.aborted) setModelConfigured(false);
    } finally {
      if (!signal?.aborted) setCheckingModel(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void checkModel(controller.signal);
    return () => controller.abort();
  }, [checkModel]);

  return (
    <AppShell>
      <PageHeader
        eyebrow="Personal context"
        title="个人资料"
        description="维护面试真正会使用的两类上下文：简历与源码项目。系统会基于它们生成个性化问题、追问与复盘报告。"
      />

      <section className="mb-7 flex flex-col gap-5 rounded-[28px] border border-line bg-panel/70 p-5 sm:flex-row sm:items-center sm:justify-between sm:p-6">
        <div className="flex items-center gap-4">
          <span className="flex h-12 w-12 items-center justify-center rounded-full bg-clay-soft font-serif text-lg font-semibold text-clay">
            {(user?.username || user?.email || 'I').slice(0, 1).toUpperCase()}
          </span>
          <div>
            <strong className="block text-base font-medium text-ink">
              {user?.username || '未设置用户名'}
            </strong>
            <span className="mt-0.5 block text-xs text-muted">{user?.email}</span>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill>
            <UserRound className="mr-1 h-3 w-3" />
            个人账号
          </StatusPill>
          <StatusPill tone={checkingModel ? 'neutral' : modelConfigured ? 'good' : 'warn'}>
            {checkingModel
              ? '正在检查模型'
              : modelConfigured
                ? '默认模型已启用'
                : '尚无默认模型'}
          </StatusPill>
        </div>
      </section>

      <div className="space-y-7">
        <ResumeSection modelConfigured={modelConfigured && !checkingModel} />
        <ProjectSection />
      </div>
    </AppShell>
  );
}

