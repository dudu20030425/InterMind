'use client';

import Link from 'next/link';
import { FormEvent, useCallback, useEffect, useState } from 'react';
import {
  BookOpenText,
  Check,
  CircleAlert,
  KeyRound,
  LogOut,
  Moon,
  Pencil,
  Plus,
  RefreshCw,
  Save,
  Server,
  Sun,
  Trash2,
  UserRound,
} from 'lucide-react';
import { AppShell } from '@/components/AppShell';
import { useAuth, useConfirm, useTheme, useToast } from '@/components/providers';
import { ModelDialog } from '@/components/settings/ModelDialog';
import { EmptyState, ErrorState, LoadingState, PageHeader, StatusPill } from '@/components/ui';
import { authApi, modelApi } from '@/lib/api';
import type { UserModelDetail, UserModelItem } from '@/lib/types';

export default function SettingsPage() {
  const { user, logout, refreshProfile } = useAuth();
  const { theme, toggleTheme } = useTheme();
  const toast = useToast();
  const confirm = useConfirm();

  const [username, setUsername] = useState(user?.username || '');
  const [email, setEmail] = useState(user?.email || '');
  const [savingProfile, setSavingProfile] = useState(false);
  const [models, setModels] = useState<UserModelItem[]>([]);
  const [modelsLoading, setModelsLoading] = useState(true);
  const [modelsError, setModelsError] = useState<string | null>(null);
  const [dialog, setDialog] = useState<{ model: UserModelDetail | null } | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

  useEffect(() => {
    setUsername(user?.username || '');
    setEmail(user?.email || '');
  }, [user]);

  const loadModels = useCallback(async (signal?: AbortSignal) => {
    setModelsLoading(true);
    setModelsError(null);
    try {
      const response = await modelApi.list(signal);
      if (!signal?.aborted) setModels(response.list || []);
    } catch (caught) {
      if (!signal?.aborted) {
        setModelsError(caught instanceof Error ? caught.message : '模型列表加载失败');
      }
    } finally {
      if (!signal?.aborted) setModelsLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadModels(controller.signal);
    return () => controller.abort();
  }, [loadModels]);

  const saveProfile = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!username.trim() || !email.trim()) {
      toast.error('用户名和邮箱不能为空');
      return;
    }
    setSavingProfile(true);
    try {
      await authApi.updateProfile({ username: username.trim(), email: email.trim() });
      await refreshProfile();
      toast.success('个人资料已更新');
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '个人资料更新失败');
    } finally {
      setSavingProfile(false);
    }
  };

  const editModel = async (item: UserModelItem) => {
    setBusyId(item.id);
    try {
      const detail = await modelApi.detail(item.id);
      setDialog({ model: detail });
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '模型详情加载失败');
    } finally {
      setBusyId(null);
    }
  };

  const toggleDefault = async (item: UserModelItem) => {
    setBusyId(item.id);
    try {
      const detail = await modelApi.detail(item.id);
      const nextDefault = detail.is_default === 1 ? 0 : 1;
      await modelApi.update(item.id, {
        name: detail.name,
        model_key: detail.model_key,
        protocol: detail.protocol,
        base_url: detail.base_url,
        provider_name: detail.provider_name,
        default_params: detail.default_params || '{}',
        config_json: detail.config_json || '{}',
        scope: detail.scope || 7,
        status: detail.status,
        is_default: nextDefault,
        ...(detail.meta_id ? { meta_id: detail.meta_id } : {}),
      });
      toast.success(nextDefault ? '已设为默认并启用' : '已取消默认启用状态');
      await loadModels();
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '模型状态更新失败');
    } finally {
      setBusyId(null);
    }
  };

  const removeModel = async (item: UserModelItem) => {
    const accepted = await confirm({
      title: `删除模型“${item.name}”？`,
      detail: '该模型配置会被删除，无法继续用于新的面试。已有面试记录不会受到影响。',
      confirmLabel: '删除模型',
      danger: true,
    });
    if (!accepted) return;
    setBusyId(item.id);
    try {
      await modelApi.remove(item.id);
      toast.success('模型配置已删除');
      await loadModels();
    } catch (caught) {
      toast.error(caught instanceof Error ? caught.message : '模型删除失败');
    } finally {
      setBusyId(null);
    }
  };

  const onDialogSaved = () => {
    setDialog(null);
    void loadModels();
  };

  const onLogout = async () => {
    const accepted = await confirm({
      title: '退出 InterMind？',
      detail: '退出只会清除当前浏览器中的登录凭证，你的个人资料与面试数据会安全保留。',
      confirmLabel: '退出登录',
      danger: true,
    });
    if (accepted) logout();
  };

  return (
    <AppShell>
      <PageHeader
        eyebrow="Preferences"
        title="系统设置"
        description="管理个人账号、面试模型、公共知识库状态与界面主题。"
      />

      <div className="grid gap-7 xl:grid-cols-[0.82fr_1.18fr]">
        <div className="space-y-7">
          <section className="panel overflow-hidden">
            <div className="border-b border-line px-6 py-5">
              <p className="eyebrow mb-1">Account</p>
              <h2 className="flex items-center gap-2 font-serif text-xl font-semibold text-ink">
                <UserRound className="h-5 w-5 text-clay" />
                个人账号
              </h2>
            </div>
            <form className="space-y-5 p-6" onSubmit={saveProfile}>
              <label className="block">
                <span className="mb-2 block text-sm font-medium text-ink">用户名</span>
                <input
                  className="input"
                  value={username}
                  disabled={savingProfile}
                  onChange={(event) => setUsername(event.target.value)}
                />
              </label>
              <label className="block">
                <span className="mb-2 block text-sm font-medium text-ink">邮箱</span>
                <input
                  className="input"
                  type="email"
                  value={email}
                  disabled={savingProfile}
                  onChange={(event) => setEmail(event.target.value)}
                />
              </label>
              <button
                type="submit"
                className="btn btn-primary w-full"
                disabled={savingProfile}
              >
                <Save className="h-4 w-4" />
                {savingProfile ? '正在保存…' : '保存账号资料'}
              </button>
            </form>
          </section>

          <section className="panel overflow-hidden">
            <div className="border-b border-line px-6 py-5">
              <p className="eyebrow mb-1">Appearance</p>
              <h2 className="font-serif text-xl font-semibold text-ink">界面主题</h2>
            </div>
            <div className="p-6">
              <div className="grid grid-cols-2 gap-3">
                <button
                  type="button"
                  className={`rounded-[20px] border p-4 text-left transition ${
                    theme === 'light'
                      ? 'border-clay bg-clay/5'
                      : 'border-line bg-paper/35 hover:border-clay/30'
                  }`}
                  onClick={() => {
                    if (theme !== 'light') toggleTheme();
                  }}
                >
                  <Sun className="mb-3 h-5 w-5 text-clay" />
                  <strong className="block text-sm text-ink">浅色模式</strong>
                  <span className="mt-1 block text-xs text-muted">暖白纸面与陶土橙</span>
                </button>
                <button
                  type="button"
                  className={`rounded-[20px] border p-4 text-left transition ${
                    theme === 'dark'
                      ? 'border-clay bg-clay/5'
                      : 'border-line bg-paper/35 hover:border-clay/30'
                  }`}
                  onClick={() => {
                    if (theme !== 'dark') toggleTheme();
                  }}
                >
                  <Moon className="mb-3 h-5 w-5 text-clay" />
                  <strong className="block text-sm text-ink">深色模式</strong>
                  <span className="mt-1 block text-xs text-muted">暖炭背景与低亮度文字</span>
                </button>
              </div>
              <p className="mt-4 text-xs leading-6 text-muted">
                主题偏好只保存在当前浏览器，不会上传到服务端。
              </p>
            </div>
          </section>

          <section className="panel p-6">
            <div className="flex items-start gap-4">
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-clay-soft text-clay">
                <BookOpenText className="h-5 w-5" />
              </span>
              <div>
                <p className="eyebrow mb-1">Knowledge base</p>
                <h2 className="font-serif text-xl font-semibold text-ink">公共知识库</h2>
                <p className="mt-2 text-sm leading-7 text-muted">
                  当前版本已接入公共规则与知识增强能力，独立知识库管理入口暂未开放。InterMind
                  不会展示虚构的开关或文档数据。
                </p>
                <div className="mt-4">
                <StatusPill tone="warn">独立管理入口暂未开放</StatusPill>
                </div>
              </div>
            </div>
          </section>
        </div>

        <div className="space-y-7">
          <section id="models" className="panel overflow-hidden scroll-mt-6">
            <div className="flex flex-col gap-4 border-b border-line px-6 py-5 sm:flex-row sm:items-center sm:justify-between">
              <div>
                <p className="eyebrow mb-1">Model registry</p>
                <h2 className="flex items-center gap-2 font-serif text-xl font-semibold text-ink">
                  <Server className="h-5 w-5 text-clay" />
                  模型配置
                </h2>
                <p className="mt-1 text-xs leading-6 text-muted">
                  模型凭证由安全服务端保存；列表只显示脱敏提示。
                </p>
              </div>
              <div className="flex gap-2">
                <button
                  type="button"
                  className="btn btn-secondary"
                  onClick={() => void loadModels()}
                  disabled={modelsLoading}
                >
                  <RefreshCw className={`h-4 w-4 ${modelsLoading ? 'animate-spin' : ''}`} />
                  刷新
                </button>
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => setDialog({ model: null })}
                >
                  <Plus className="h-4 w-4" />
                  添加模型
                </button>
              </div>
            </div>

            <div className="p-6">
              {modelsError ? (
                <ErrorState message={modelsError} onRetry={() => void loadModels()} />
              ) : modelsLoading && models.length === 0 ? (
                <LoadingState label="正在读取模型配置…" />
              ) : models.length === 0 ? (
                <EmptyState
                  title="尚未配置模型"
                  description="添加一个可用的 OpenAI 兼容模型（例如 DeepSeek），并设为默认启用后再上传简历或开始面试。"
                >
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => setDialog({ model: null })}
                  >
                    <Plus className="h-4 w-4" />
                    添加第一个模型
                  </button>
                </EmptyState>
              ) : (
                <div className="space-y-3">
                  {models.map((model) => {
                    const isDefault = model.is_default === 1;
                    return (
                      <article
                        key={model.id}
                        className={`rounded-[22px] border p-4 transition sm:p-5 ${
                          isDefault
                            ? 'border-clay/35 bg-clay/5'
                            : 'border-line bg-paper/35'
                        }`}
                      >
                        <div className="flex flex-col gap-5 lg:flex-row lg:items-center lg:justify-between">
                          <div className="flex min-w-0 items-start gap-4">
                            <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-panel text-clay shadow-sm">
                              <KeyRound className="h-[18px] w-[18px]" />
                            </span>
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <h3 className="truncate font-medium text-ink">{model.name}</h3>
                                {isDefault ? (
                                  <StatusPill tone="good">
                                    <Check className="mr-1 h-3 w-3" />
                                    默认并启用
                                  </StatusPill>
                                ) : (
                                  <StatusPill>未设为默认</StatusPill>
                                )}
                                {!model.has_secret ? (
                                  <StatusPill tone="bad">
                                    <CircleAlert className="mr-1 h-3 w-3" />
                                    缺少密钥
                                  </StatusPill>
                                ) : null}
                              </div>
                              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted">
                                <span>{model.provider_name || '未知提供商'}</span>
                                <span className="font-times">{model.model_key}</span>
                                <span>协议 {model.protocol}</span>
                                {model.secret_hint ? (
                                  <span>密钥 {model.secret_hint}</span>
                                ) : null}
                              </div>
                              <p className="mt-2 truncate text-[11px] text-muted">
                                {model.base_url}
                              </p>
                            </div>
                          </div>

                          <div className="flex shrink-0 flex-wrap gap-2">
                            <button
                              type="button"
                              className="btn btn-secondary"
                              disabled={busyId === model.id}
                              onClick={() => void toggleDefault(model)}
                            >
                              {isDefault ? '取消默认' : '设为默认'}
                            </button>
                            <button
                              type="button"
                              className="icon-button"
                              aria-label={`编辑模型 ${model.name}`}
                              title="编辑"
                              disabled={busyId === model.id}
                              onClick={() => void editModel(model)}
                            >
                              <Pencil className="h-4 w-4" />
                            </button>
                            <button
                              type="button"
                              className="icon-button text-danger hover:border-danger/30 hover:bg-danger/5 hover:text-danger"
                              aria-label={`删除模型 ${model.name}`}
                              title="删除"
                              disabled={busyId === model.id}
                              onClick={() => void removeModel(model)}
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

          <section className="panel flex flex-col gap-5 p-6 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <p className="eyebrow mb-1">Shared backend</p>
              <h2 className="font-serif text-xl font-semibold text-ink">连接与账号边界</h2>
              <p className="mt-2 max-w-xl text-sm leading-7 text-muted">
                InterMind 使用独立的服务端代理连接智能服务，业务数据与模型凭证由服务端安全管理。
              </p>
            </div>
            <div className="flex shrink-0 flex-wrap gap-2">
              <Link href="/profile" className="btn btn-secondary">
                查看个人资料
              </Link>
              <button type="button" className="btn btn-danger" onClick={() => void onLogout()}>
                <LogOut className="h-4 w-4" />
                退出登录
              </button>
            </div>
          </section>
        </div>
      </div>

      {dialog ? (
        <ModelDialog
          model={dialog.model}
          onClose={() => setDialog(null)}
          onSaved={onDialogSaved}
        />
      ) : null}
    </AppShell>
  );
}

