'use client';

import Link from 'next/link';
import { usePathname, useRouter } from 'next/navigation';
import {
  BookOpenText,
  BriefcaseBusiness,
  ChartNoAxesCombined,
  CircleUserRound,
  ClipboardList,
  LayoutDashboard,
  LogOut,
  Settings,
} from 'lucide-react';
import { useEffect } from 'react';
import { useAuth, useConfirm, useTheme } from './providers';
import { LoadingState } from './ui';

const navItems = [
  { href: '/', label: '工作台', icon: LayoutDashboard },
  { href: '/profile', label: '个人资料', icon: CircleUserRound },
  { href: '/interview/new', label: '开始面试', icon: BriefcaseBusiness },
  { href: '/interviews', label: '面试复盘', icon: ClipboardList },
  { href: '/settings', label: '系统设置', icon: Settings },
];

function Brand() {
  return (
    <Link href="/" className="group inline-flex items-center gap-3">
      <span className="relative flex h-10 w-10 items-center justify-center rounded-[15px] border border-clay/25 bg-clay text-white shadow-sm">
        <span className="font-times text-base font-bold tracking-tight">IM</span>
        <span className="absolute -right-1 -top-1 h-2.5 w-2.5 rounded-full border-2 border-paper bg-sage" />
      </span>
      <span>
        <strong className="block font-times text-lg font-bold tracking-tight text-ink">
          InterMind
        </strong>
        <small className="block text-[10px] tracking-[0.18em] text-muted">校招智能面试</small>
      </span>
    </Link>
  );
}

export function RequireAuth({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth();
  const pathname = usePathname();
  const router = useRouter();

  useEffect(() => {
    if (!loading && !user) {
      const next = encodeURIComponent(pathname || '/');
      router.replace(`/login?next=${next}`);
    }
  }, [loading, pathname, router, user]);

  if (loading || !user) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-paper px-5">
        <div className="w-full max-w-md">
          <LoadingState label={loading ? '正在确认登录状态…' : '正在前往登录页…'} />
        </div>
      </div>
    );
  }
  return <>{children}</>;
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const { user, logout, loading } = useAuth();
  const { theme, toggleTheme } = useTheme();
  const confirm = useConfirm();
  const router = useRouter();
  const pathname = usePathname();

  useEffect(() => {
    if (!loading && !user) {
      const next = encodeURIComponent(pathname || '/');
      router.replace(`/login?next=${next}`);
    }
  }, [loading, pathname, router, user]);

  if (loading || !user) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-paper px-5">
        <div className="w-full max-w-md">
          <LoadingState label={loading ? '正在确认登录状态…' : '正在前往登录页…'} />
        </div>
      </div>
    );
  }

  const onLogout = async () => {
    const accepted = await confirm({
      title: '退出 InterMind？',
      detail: '退出后会清除此浏览器中的登录凭证；你的简历、项目与面试记录会安全保留。',
      confirmLabel: '退出登录',
      danger: true,
    });
    if (!accepted) return;
    logout();
    router.replace('/login');
  };

  const active = (href: string) =>
    href === '/' ? pathname === '/' : pathname === href || pathname.startsWith(`${href}/`);

  return (
    <div className="min-h-screen bg-paper text-ink">
      <aside className="fixed inset-y-0 left-0 z-40 hidden w-[248px] flex-col border-r border-line/80 bg-panel/85 px-5 py-6 backdrop-blur-xl md:flex">
        <div className="px-2">
          <Brand />
        </div>

        <nav className="mt-10 flex-1 space-y-1.5" aria-label="主导航">
          {navItems.map((item) => {
            const Icon = item.icon;
            const selected = active(item.href);
            return (
              <Link
                key={item.href}
                href={item.href}
                className={`group flex items-center gap-3 rounded-2xl px-3.5 py-3 text-sm transition ${
                  selected
                    ? 'bg-clay text-white shadow-sm'
                    : 'text-muted hover:bg-clay-soft/70 hover:text-ink'
                }`}
              >
                <Icon className={`h-[18px] w-[18px] ${selected ? '' : 'text-clay'}`} />
                <span>{item.label}</span>
              </Link>
            );
          })}
        </nav>

        <div className="rounded-[22px] border border-line bg-paper/65 p-3.5">
          <div className="mb-3 flex items-center gap-3">
            <span className="flex h-9 w-9 items-center justify-center rounded-full bg-clay-soft font-serif text-sm font-semibold text-clay">
              {(user.username || user.email || 'I').slice(0, 1).toUpperCase()}
            </span>
            <span className="min-w-0">
              <strong className="block truncate text-sm font-medium text-ink">
                {user.username || '同学'}
              </strong>
              <small className="block truncate text-[11px] text-muted">{user.email}</small>
            </span>
          </div>
          <div className="flex gap-2">
            <button
              type="button"
              className="icon-button flex-1"
              aria-label={theme === 'dark' ? '切换浅色模式' : '切换深色模式'}
              title={theme === 'dark' ? '浅色模式' : '深色模式'}
              onClick={toggleTheme}
            >
              {theme === 'dark' ? '浅色' : '深色'}
            </button>
            <button
              type="button"
              className="icon-button flex-1"
              onClick={() => void onLogout()}
            >
              <LogOut className="h-4 w-4" />
              退出
            </button>
          </div>
        </div>
      </aside>

      <header className="sticky top-0 z-30 flex h-16 items-center justify-between border-b border-line/80 bg-paper/90 px-4 backdrop-blur-xl md:hidden">
        <Brand />
        <button
          type="button"
          className="icon-button"
          aria-label="切换深浅色主题"
          onClick={toggleTheme}
        >
          {theme === 'dark' ? '浅色' : '深色'}
        </button>
      </header>

      <div className="md:pl-[248px]">
        <main className="mx-auto min-h-screen w-full max-w-[1480px] px-4 pb-28 pt-7 sm:px-6 md:px-8 md:pb-12 md:pt-10">
          {children}
        </main>
      </div>

      <nav
        className="fixed inset-x-3 bottom-3 z-40 grid grid-cols-5 rounded-[24px] border border-line bg-panel/95 p-1.5 shadow-float backdrop-blur-xl md:hidden"
        aria-label="移动端主导航"
      >
        {navItems.map((item) => {
          const Icon = item.icon;
          const selected = active(item.href);
          return (
            <Link
              key={item.href}
              href={item.href}
              className={`flex flex-col items-center gap-1 rounded-[18px] px-1 py-2 text-[10px] ${
                selected ? 'bg-clay text-white' : 'text-muted'
              }`}
            >
              <Icon className="h-[17px] w-[17px]" />
              <span>{item.label}</span>
            </Link>
          );
        })}
      </nav>
    </div>
  );
}

export function BrandMark() {
  return (
    <div className="inline-flex items-center gap-3">
      <span className="flex h-11 w-11 items-center justify-center rounded-[16px] bg-clay font-times text-lg font-bold text-white shadow-sm">
        IM
      </span>
      <div>
        <strong className="block font-times text-xl font-bold tracking-tight text-ink">
          InterMind
        </strong>
        <span className="text-[11px] tracking-[0.16em] text-muted">校招智能面试</span>
      </div>
    </div>
  );
}

