'use client';

import { useEffect, useState } from 'react';
import { Eye, EyeOff, X } from 'lucide-react';
import { useToast } from '@/components/providers';
import { modelApi } from '@/lib/api';
import type { ModelPayload, UserModelDetail } from '@/lib/types';

interface ModelForm {
  name: string;
  model_key: string;
  protocol: string;
  base_url: string;
  provider_name: string;
  api_key: string;
  temperature: string;
  max_tokens: string;
  is_default: boolean;
}

const EMPTY_FORM: ModelForm = {
  name: '',
  model_key: '',
  protocol: 'openai',
  base_url: '',
  provider_name: 'OpenAI',
  api_key: '',
  temperature: '0.7',
  max_tokens: '2048',
  is_default: true,
};

const parseConfig = (value?: string) => {
  if (!value) return {} as Record<string, unknown>;
  try {
    const parsed = JSON.parse(value);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {} as Record<string, unknown>;
  }
};

export function ModelDialog({
  model,
  onClose,
  onSaved,
}: {
  model: UserModelDetail | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const editing = Boolean(model);
  const [form, setForm] = useState<ModelForm>(EMPTY_FORM);
  const [showSecret, setShowSecret] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!model) {
      setForm(EMPTY_FORM);
      return;
    }
    const config = parseConfig(model.config_json);
    setForm({
      name: model.name || '',
      model_key: model.model_key || '',
      protocol: model.protocol || 'openai',
      base_url: model.base_url || '',
      provider_name: model.provider_name || 'OpenAI',
      api_key: '',
      temperature:
        typeof config.temperature === 'number' ? String(config.temperature) : '0.7',
      max_tokens:
        typeof config.max_tokens === 'number' ? String(config.max_tokens) : '2048',
      is_default: model.is_default === 1,
    });
  }, [model]);

  const update = <K extends keyof ModelForm>(key: K, value: ModelForm[K]) => {
    setForm((current) => ({ ...current, [key]: value }));
  };

  const submit = async () => {
    if (submitting) return;
    setError(null);
    const fields: Array<[keyof ModelForm, string]> = [
      ['name', '模型名称'],
      ['model_key', '模型 ID'],
      ['protocol', '协议'],
      ['base_url', 'API 基础地址'],
      ['provider_name', '提供商名称'],
    ];
    const missing = fields.find(([key]) => !String(form[key] || '').trim());
    if (missing) {
      setError(`请填写${missing[1]}`);
      return;
    }
    if (!editing && !form.api_key.trim()) {
      setError('创建模型时必须填写 API Key');
      return;
    }
    const temperature = Number(form.temperature);
    const maxTokens = Number(form.max_tokens);
    if (!Number.isFinite(temperature) || temperature < 0 || temperature > 2) {
      setError('temperature 必须在 0 到 2 之间');
      return;
    }
    if (!Number.isSafeInteger(maxTokens) || maxTokens < 1) {
      setError('最大输出 token 必须为正整数');
      return;
    }

    const previousConfig = parseConfig(model?.config_json);
    const payload: ModelPayload = {
      name: form.name.trim(),
      model_key: form.model_key.trim(),
      protocol: form.protocol,
      base_url: form.base_url.trim(),
      provider_name: form.provider_name.trim(),
      default_params: model?.default_params || '{}',
      config_json: JSON.stringify({
        ...previousConfig,
        temperature,
        max_tokens: maxTokens,
      }),
      scope: model?.scope || 7,
      status: model?.status ?? 1,
      is_default: form.is_default ? 1 : 0,
      ...(model?.meta_id ? { meta_id: model.meta_id } : {}),
      ...(form.api_key.trim() ? { api_key: form.api_key.trim() } : {}),
    };

    setSubmitting(true);
    try {
      if (model) await modelApi.update(model.id, payload);
      else await modelApi.create(payload);
      toast.success(model ? '模型配置已更新' : '模型已创建');
      onSaved();
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : '模型保存失败，请重试');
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
        aria-labelledby="model-dialog-title"
        className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-[28px] border border-line bg-panel p-6 shadow-float sm:p-8"
      >
        <div className="flex items-start justify-between gap-4">
          <div>
            <p className="eyebrow mb-1">{editing ? 'Edit model' : 'Add model'}</p>
            <h2 id="model-dialog-title" className="font-serif text-2xl font-semibold text-ink">
              {editing ? '编辑模型配置' : '配置新模型'}
            </h2>
          </div>
          <button
            type="button"
            className="icon-button"
            aria-label="关闭模型窗口"
            disabled={submitting}
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="mt-6 grid gap-5 sm:grid-cols-2">
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">
              模型名称 <span className="text-clay">*</span>
            </span>
            <input
              className="input"
              value={form.name}
              disabled={submitting}
              placeholder="例如：DeepSeek 主模型"
              onChange={(event) => update('name', event.target.value)}
            />
          </label>
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">
              模型 ID <span className="text-clay">*</span>
            </span>
            <input
              className="input"
              value={form.model_key}
              disabled={submitting}
              placeholder="例如：deepseek-chat"
              onChange={(event) => update('model_key', event.target.value)}
            />
          </label>
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">
              协议 <span className="text-clay">*</span>
            </span>
            <select
              className="select"
              value={form.protocol}
              disabled={submitting}
              onChange={(event) => update('protocol', event.target.value)}
            >
              <option value="openai">OpenAI 兼容协议</option>
              <option value="ark">Ark 协议</option>
              <option value="ollama">Ollama 协议</option>
            </select>
          </label>
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">
              提供商 <span className="text-clay">*</span>
            </span>
            <input
              className="input"
              value={form.provider_name}
              disabled={submitting}
              placeholder="例如：DeepSeek"
              onChange={(event) => update('provider_name', event.target.value)}
            />
          </label>
          <label className="block sm:col-span-2">
            <span className="mb-2 block text-sm font-medium text-ink">
              API 基础地址 <span className="text-clay">*</span>
            </span>
            <input
              className="input"
              value={form.base_url}
              disabled={submitting}
              placeholder="例如：https://api.deepseek.com"
              onChange={(event) => update('base_url', event.target.value)}
            />
          </label>
          <label className="block sm:col-span-2">
            <span className="mb-2 flex items-center justify-between gap-3 text-sm font-medium text-ink">
              <span>
                API Key {editing ? null : <span className="text-clay">*</span>}
              </span>
              {editing && model?.secret_hint ? (
                <small className="font-normal text-muted">现有：{model.secret_hint}</small>
              ) : null}
            </span>
            <span className="relative block">
              <input
                className="input pr-12"
                type={showSecret ? 'text' : 'password'}
                value={form.api_key}
                disabled={submitting}
                autoComplete="new-password"
                placeholder={editing ? '留空则保留现有密钥' : '请输入平台 API Key'}
                onChange={(event) => update('api_key', event.target.value)}
              />
              <button
                type="button"
                className="absolute right-3 top-1/2 -translate-y-1/2 rounded-lg p-2 text-muted hover:text-ink"
                aria-label={showSecret ? '隐藏 API Key' : '显示 API Key'}
                onClick={() => setShowSecret((value) => !value)}
              >
                {showSecret ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </span>
            <span className="mt-2 block text-xs leading-6 text-muted">
              密钥仅加密提交并安全保存，不写入 InterMind 源码、浏览器持久化存储或日志。
            </span>
          </label>
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">Temperature</span>
            <input
              className="input"
              type="number"
              min="0"
              max="2"
              step="0.1"
              value={form.temperature}
              disabled={submitting}
              onChange={(event) => update('temperature', event.target.value)}
            />
          </label>
          <label className="block">
            <span className="mb-2 block text-sm font-medium text-ink">最大输出 Token</span>
            <input
              className="input"
              type="number"
              min="1"
              step="1"
              value={form.max_tokens}
              disabled={submitting}
              onChange={(event) => update('max_tokens', event.target.value)}
            />
          </label>
        </div>

        <label className="mt-5 flex items-start gap-3 rounded-2xl border border-line bg-paper/40 p-4 text-sm leading-6 text-muted">
          <input
            className="mt-1 h-4 w-4 accent-[rgb(var(--clay))]"
            type="checkbox"
            checked={form.is_default}
            disabled={submitting}
            onChange={(event) => update('is_default', event.target.checked)}
          />
          <span>
            将此模型设为默认并启用。系统会将默认启用的模型用于后续面试。
          </span>
        </label>

        {error ? (
          <p
            role="alert"
            className="mt-5 rounded-2xl border border-danger/25 bg-danger/5 px-4 py-3 text-sm leading-6 text-danger"
          >
            {error}
          </p>
        ) : null}

        <div className="mt-7 flex justify-end gap-3">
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
            {submitting ? '正在保存…' : editing ? '保存修改' : '创建模型'}
          </button>
        </div>
      </div>
    </div>
  );
}

