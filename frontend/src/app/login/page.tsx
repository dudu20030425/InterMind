'use client';

import { FormEvent, Suspense, useEffect, useState } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { ArrowRight, Eye, EyeOff, Layers3, ShieldCheck, Sparkles } from 'lucide-react';
import { BrandMark } from '@/components/AppShell';
import { useAuth, useToast } from '@/components/providers';
import { authApi, ApiError } from '@/lib/api';

type Mode = 'login' | 'register';

function LoginContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { user, loading: authLoading, login } = useAuth();
  const toast = useToast();
  const [mode, setMode] = useState<Mode>('login');
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const requestedNext = searchParams.get('next') || '/';
  const nextPath =
    requestedNext.startsWith('/') && !requestedNext.startsWith('//') ? requestedNext : '/';

  useEffect(() => {
    if (!authLoading && user) router.replace(nextPath);
  }, [authLoading, nextPath, router, user]);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setError(null);
    if (!email.trim() || !password) {
      setError('请输入邮箱和密码');
      return;
    }
    if (mode === 'register' && !username.trim()) {
      setError('请输入用户名');
      return;
    }
    if (password.length < 6) {
      setError('密码至少需要 6 位');
      return;
    }

    setSubmitting(true);
    try {
      const response =
        mode === 'login'
          ? await authApi.login(email.trim(), password)
          : await authApi.register(username.trim(), email.trim(), password);
      if (!response?.token || !response?.user) {
        throw new Error('登录响应缺少账号信息');
      }
      login(response.token, response.user);
      toast.success(mode === 'login' ? '登录成功，欢迎回来' : '注册成功，欢迎使用 InterMind');
      router.replace(mode === 'login' ? nextPath : '/settings#models');
    } catch (caught) {
      const message =
        caught instanceof ApiError
          ? caught.message
          : caught instanceof Error
            ? caught.message
            : '请求失败，请稍后重试';
      setError(message);
    } finally {
      setSubmitting(false);
    }
  };

  if (authLoading || user) {
    return (
      <main className="flex min-h-screen items-center justify-center bg-paper text-sm text-muted">
        正在进入 InterMind…
      </main>
    );
  }

  return (
    <main className="relative min-h-screen overflow-hidden bg-paper px-5 py-8 sm:px-8">
      <div className="pointer-events-none absolute -right-28 top-16 h-80 w-80 rounded-full border border-clay/10" />
      <div className="pointer-events-none absolute -right-20 top-24 h-64 w-64 rounded-full bg-clay-soft/60 blur-3xl" />
      <div className="pointer-events-none absolute bottom-0 left-0 h-56 w-56 bg-sage/5 blur-3xl" />

      <div className="relative mx-auto grid min-h-[calc(100vh-4rem)] w-full min-w-0 max-w-6xl items-center gap-10 lg:grid-cols-[1.08fr_0.92fr]">
        <section className="hidden px-4 lg:block">
          <div className="max-w-xl">
            <p className="eyebrow mb-7">A thoughtful interview studio</p>
            <h1 className="font-serif text-5xl font-semibold leading-[1.25] tracking-tight text-ink">
              让每一次表达，
              <br />
              都更接近真实的你。
            </h1>
            <p className="mt-7 max-w-lg text-base leading-8 text-muted">
              InterMind 以简历、源码项目与岗位要求为上下文，通过多 Agent
              协同完成个性化提问、动态追问与深度复盘。
            </p>

            <div className="mt-12 grid max-w-lg grid-cols-3 gap-4 border-t border-line pt-7">
              {[
                { icon: Layers3, title: '真实上下文', text: '简历与源码项目共同参与' },
                { icon: Sparkles, title: '动态追问', text: '根据回答持续调整问题' },
                { icon: ShieldCheck, title: '个人档案', text: '简历、项目与面试记录统一管理' },
              ].map((item) => {
                const Icon = item.icon;
                return (
                  <div key={item.title}>
                    <Icon className="mb-3 h-5 w-5 text-clay" />
                    <strong className="block text-sm font-medium text-ink">{item.title}</strong>
                    <span className="mt-1 block text-xs leading-6 text-muted">{item.text}</span>
                  </div>
                );
              })}
            </div>
          </div>
        </section>

        <section className="mx-auto w-full min-w-0 max-w-[480px]">
          <div className="mb-10 lg:hidden">
            <BrandMark />
          </div>
          <div className="panel relative w-full min-w-0 overflow-hidden p-7 sm:p-10">
            <div className="absolute right-0 top-0 h-28 w-28 bg-clay-soft/55 [clip-path:polygon(100%_0,100%_100%,0_0)]" />
            <div className="relative">
              <p className="eyebrow mb-3">{mode === 'login' ? 'Welcome back' : 'Create account'}</p>
              <h2 className="font-serif text-3xl font-semibold text-ink">
                {mode === 'login' ? '登录 InterMind' : '创建个人账号'}
              </h2>
              <p className="mt-3 break-words text-sm leading-7 text-muted">
                {mode === 'login'
                  ? '登录后继续管理你的简历、项目与历史面试记录。'
                  : '注册后即可创建个人面试空间，并配置适合你的面试模型。'}
              </p>

              <div className="mt-7 grid grid-cols-2 rounded-2xl bg-clay-soft/45 p-1">
                {(['login', 'register'] as const).map((item) => (
                  <button
                    key={item}
                    type="button"
                    className={`rounded-xl px-4 py-2.5 text-sm transition ${
                      mode === item
                        ? 'bg-panel font-medium text-clay shadow-sm'
                        : 'text-muted hover:text-ink'
                    }`}
                    onClick={() => {
                      setMode(item);
                      setError(null);
                    }}
                  >
                    {item === 'login' ? '登录' : '注册'}
                  </button>
                ))}
              </div>

              <form className="mt-7 space-y-5" onSubmit={submit}>
                {mode === 'register' ? (
                  <label className="block">
                    <span className="mb-2 block text-sm font-medium text-ink">用户名</span>
                    <input
                      className="input"
                      value={username}
                      onChange={(event) => setUsername(event.target.value)}
                      placeholder="你希望如何被称呼"
                      autoComplete="username"
                      disabled={submitting}
                      maxLength={50}
                    />
                  </label>
                ) : null}

                <label className="block">
                  <span className="mb-2 block text-sm font-medium text-ink">邮箱</span>
                  <input
                    className="input"
                    type="email"
                    value={email}
                    onChange={(event) => setEmail(event.target.value)}
                    placeholder="name@example.com"
                    autoComplete="email"
                    disabled={submitting}
                  />
                </label>

                <label className="block">
                  <span className="mb-2 block text-sm font-medium text-ink">密码</span>
                  <span className="relative block">
                    <input
                      className="input pr-12"
                      type={showPassword ? 'text' : 'password'}
                      value={password}
                      onChange={(event) => setPassword(event.target.value)}
                      placeholder="至少 6 位"
                      autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
                      disabled={submitting}
                    />
                    <button
                      type="button"
                      className="absolute right-3 top-1/2 -translate-y-1/2 rounded-lg p-2 text-muted hover:text-ink"
                      aria-label={showPassword ? '隐藏密码' : '显示密码'}
                      onClick={() => setShowPassword((value) => !value)}
                    >
                      {showPassword ? (
                        <EyeOff className="h-4 w-4" />
                      ) : (
                        <Eye className="h-4 w-4" />
                      )}
                    </button>
                  </span>
                </label>

                {error ? (
                  <p
                    role="alert"
                    className="rounded-2xl border border-danger/20 bg-danger/5 px-4 py-3 text-sm leading-6 text-danger"
                  >
                    {error}
                  </p>
                ) : null}

                <button
                  type="submit"
                  className="btn btn-primary min-h-12 w-full"
                  disabled={submitting}
                >
                  {submitting
                    ? mode === 'login'
                      ? '正在登录…'
                      : '正在注册…'
                    : mode === 'login'
                      ? '进入工作台'
                      : '创建账号并继续'}
                  {!submitting ? <ArrowRight className="h-4 w-4" /> : null}
                </button>
              </form>
            </div>
          </div>
          <p className="mt-6 text-center text-xs leading-6 text-muted">
            InterMind 不保存模型密钥。模型配置与凭证由安全服务端加密管理。
          </p>
        </section>
      </div>
    </main>
  );
}

export default function LoginPage() {
  return (
    <Suspense
      fallback={
        <main className="flex min-h-screen items-center justify-center bg-paper text-sm text-muted">
          正在打开 InterMind…
        </main>
      }
    >
      <LoginContent />
    </Suspense>
  );
}

