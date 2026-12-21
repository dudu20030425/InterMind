'use client';

import Link from 'next/link';
import { useRouter, useSearchParams } from 'next/navigation';
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  Clock3,
  FileText,
  LoaderCircle,
  MessageSquareText,
  Send,
  Square,
  WifiOff,
} from 'lucide-react';
import { BrandMark, RequireAuth } from '@/components/AppShell';
import { useAuth, useConfirm, useToast } from '@/components/providers';
import { ApiError, interviewApi, openInterviewStream } from '@/lib/api';
import { formatElapsedClock } from '@/lib/format';
import {
  readLiveAttempt,
  saveLiveAttempt,
  type LiveAttempt,
} from '@/lib/liveAttempt';
import { consumeSse, type ParsedSseEvent } from '@/lib/sse';
import type { SsePayload } from '@/lib/types';

interface ConversationItem {
  id: string;
  kind: 'question' | 'answer' | 'system';
  content: string;
  index?: number;
  timestamp: number;
}

interface LiveState {
  sessionId: string | null;
  recordId: number | null;
  currentQuestionIndex: number;
  currentQuestionText: string;
  totalQuestions: number;
  answeredCount: number;
  readyForAnswer: boolean;
  starting: boolean;
  evaluating: boolean;
  ending: boolean;
  ended: boolean;
  streamError: string | null;
  recoveryMessage: string | null;
}

const INITIAL_LIVE_STATE: LiveState = {
  sessionId: null,
  recordId: null,
  currentQuestionIndex: 0,
  currentQuestionText: '',
  totalQuestions: 20,
  answeredCount: 0,
  readyForAnswer: false,
  starting: true,
  evaluating: false,
  ending: false,
  ended: false,
  streamError: null,
  recoveryMessage: null,
};

const safeJson = <T,>(value: string): T | null => {
  try {
    return JSON.parse(value) as T;
  } catch {
    return null;
  }
};

export default function LiveInterviewPage() {
  return (
    <RequireAuth>
      <Suspense
        fallback={
          <div className="flex min-h-screen items-center justify-center bg-paper">
            <LoaderCircle className="h-6 w-6 animate-spin text-clay" />
          </div>
        }
      >
        <LiveInterviewContent />
      </Suspense>
    </RequireAuth>
  );
}

function LiveInterviewContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const attemptId = searchParams.get('attempt') || '';
  const { user } = useAuth();
  const toast = useToast();
  const confirm = useConfirm();

  const [attempt, setAttempt] = useState<LiveAttempt | null>(null);
  const [conversation, setConversation] = useState<ConversationItem[]>([]);
  const [answer, setAnswer] = useState('');
  const [elapsed, setElapsed] = useState(0);
  const [state, setState] = useState<LiveState>(INITIAL_LIVE_STATE);
  const [initialized, setInitialized] = useState(false);

  const abortRef = useRef<AbortController | null>(null);
  const startedRef = useRef(false);
  const submitLock = useRef(false);
  const endingRef = useRef(false);
  const terminalRef = useRef(false);
  const acceptedIndexRef = useRef(0);
  const chatRef = useRef<HTMLDivElement | null>(null);
  const stateRef = useRef(state);
  const attemptRef = useRef<LiveAttempt | null>(null);

  useEffect(() => {
    stateRef.current = state;
  }, [state]);

  const persistAttempt = useCallback((next: LiveAttempt) => {
    attemptRef.current = next;
    setAttempt(next);
    saveLiveAttempt(next);
  }, []);

  const handleSseEvent = useCallback(
    (parsed: ParsedSseEvent) => {
      const payload = safeJson<SsePayload>(parsed.data);
      if (!payload) return;
      const type = payload.type || parsed.event;

      if (type === 'session_id') {
        const sid = payload.session_id || payload.data?.session_id || '';
        const recordId =
          typeof payload.record_id === 'number' && payload.record_id > 0
            ? payload.record_id
            : null;
        if (!sid) return;
        setState((current) => ({
          ...current,
          sessionId: sid,
          recordId: recordId || current.recordId,
          starting: true,
        }));
        const currentAttempt = attemptRef.current;
        if (currentAttempt) {
          const next: LiveAttempt = {
            ...currentAttempt,
            phase: 'active',
            sessionId: sid,
            recordId: recordId || currentAttempt.recordId,
            startedAt:
              typeof payload.start_time === 'number'
                ? payload.start_time
                : currentAttempt.startedAt || Date.now(),
            error: undefined,
          };
          persistAttempt(next);
        }
        return;
      }

      if (type === 'start') {
        setState((current) => ({
          ...current,
          sessionId: payload.session_id || current.sessionId,
          starting: true,
        }));
        return;
      }

      if (type === 'question' || type === 'follow_up_question') {
        const extended = payload as SsePayload & { question_text?: string };
        const questionText =
          payload.data?.question_text || extended.question_text || '';
        const questionIndex =
          payload.index ||
          payload.question_index ||
          payload.data?.index ||
          stateRef.current.currentQuestionIndex + 1;
        const total =
          typeof payload.total === 'number' && payload.total > 0
            ? payload.total
            : stateRef.current.totalQuestions;
        if (!questionText) return;

        setState((current) => ({
          ...current,
          currentQuestionIndex: questionIndex,
          currentQuestionText: questionText,
          totalQuestions: total,
          readyForAnswer: false,
          starting: false,
          evaluating: false,
          recoveryMessage: null,
        }));
        setConversation((items) => {
          if (
            items.some(
              (item) => item.kind === 'question' && item.index === questionIndex
            )
          ) {
            return items;
          }
          return [
            ...items,
            {
              id: `question-${questionIndex}`,
              kind: 'question',
              content: questionText,
              index: questionIndex,
              timestamp: Date.now(),
            },
          ];
        });
        return;
      }

      if (type === 'ready_for_answer') {
        const questionIndex =
          payload.question_index ||
          payload.index ||
          stateRef.current.currentQuestionIndex;
        setState((current) => ({
          ...current,
          currentQuestionIndex: questionIndex,
          readyForAnswer: true,
          starting: false,
          evaluating: false,
        }));
        return;
      }

      if (type === 'answer_received') {
        const answered =
          payload.index ||
          stateRef.current.currentQuestionIndex ||
          stateRef.current.answeredCount;
        setState((current) => ({
          ...current,
          answeredCount: Math.max(current.answeredCount, answered),
          readyForAnswer: false,
          evaluating: true,
        }));
        return;
      }

      if (type === 'error') {
        terminalRef.current = true;
        const message = payload.message || '面试流程异常结束，请查看历史记录';
        setState((current) => ({
          ...current,
          starting: false,
          readyForAnswer: false,
          evaluating: false,
          ended: true,
          streamError: message,
        }));
        const currentAttempt = attemptRef.current;
        if (currentAttempt) {
          persistAttempt({
            ...currentAttempt,
            phase: currentAttempt.sessionId ? 'active' : 'failed',
            error: message,
          });
        }
        return;
      }

      if (type === 'end' || type === 'complete') {
        terminalRef.current = true;
        setState((current) => ({
          ...current,
          starting: false,
          readyForAnswer: false,
          evaluating: false,
          ended: true,
          streamError: null,
        }));
        const currentAttempt = attemptRef.current;
        if (currentAttempt) {
          persistAttempt({
            ...currentAttempt,
            phase: 'ended',
            ...(currentAttempt.sessionId ? { sessionId: currentAttempt.sessionId } : {}),
          });
        }
      }
    },
    [persistAttempt]
  );

  const beginStream = useCallback(
    async (liveAttempt: LiveAttempt) => {
      if (startedRef.current) return;
      startedRef.current = true;
      terminalRef.current = false;
      const connecting: LiveAttempt = { ...liveAttempt, phase: 'connecting', error: undefined };
      persistAttempt(connecting);
      setState((current) => ({
        ...current,
        starting: true,
        streamError: null,
        recoveryMessage: null,
      }));

      const controller = new AbortController();
      abortRef.current = controller;
      try {
        const response = await openInterviewStream(connecting.request, controller.signal);
        await consumeSse(response.body!, handleSseEvent, controller.signal);

        if (!controller.signal.aborted && !terminalRef.current && !endingRef.current) {
          const current = stateRef.current;
          const currentAttempt = attemptRef.current;
          const message =
            '面试流连接已中断。为保护本次会话，页面不会自动重复创建面试。';
          setState((previous) => ({
            ...previous,
            starting: false,
            readyForAnswer: false,
            evaluating: false,
            recoveryMessage: message,
            streamError: null,
          }));
          if (currentAttempt) {
            persistAttempt({
              ...currentAttempt,
              phase: current.sessionId ? 'active' : 'failed',
              error: message,
            });
          }
          setConversation((items) => [
            ...items,
            {
              id: `system-disconnected-${Date.now()}`,
              kind: 'system',
              content: message,
              timestamp: Date.now(),
            },
          ]);
        }
      } catch (caught) {
        if (controller.signal.aborted || endingRef.current) return;
        const message =
          caught instanceof Error ? caught.message : '无法连接智能面试服务';
        const currentAttempt = attemptRef.current;
        setState((current) => ({
          ...current,
          starting: false,
          readyForAnswer: false,
          evaluating: false,
          streamError: message,
          recoveryMessage: current.sessionId ? '连接中断，但本次会话可能仍在服务端保留。' : message,
        }));
        if (currentAttempt) {
          persistAttempt({
            ...currentAttempt,
            phase: currentAttempt.sessionId ? 'active' : 'failed',
            error: message,
          });
        }
      }
    },
    [handleSseEvent, persistAttempt]
  );

  useEffect(() => {
    if (!user || !attemptId) {
      setInitialized(true);
      return;
    }
    const stored = readLiveAttempt(attemptId);
    if (!stored || stored.userId !== user.id) {
      setInitialized(true);
      return;
    }
    attemptRef.current = stored;
    setAttempt(stored);
    setState((current) => ({
      ...current,
      sessionId: stored.sessionId || null,
      recordId: stored.recordId || null,
      starting: stored.phase === 'prepared',
      recoveryMessage:
        stored.phase === 'connecting' || stored.phase === 'active'
          ? '页面上次连接在面试结束前中断。为避免重复创建会话，本页不会自动重试同一面试流。'
          : stored.phase === 'failed'
            ? stored.error || '上一次面试启动失败。'
            : null,
    }));
    setInitialized(true);

    if (stored.phase !== 'prepared') return;

    let cancelled = false;
    const timer = window.setTimeout(() => {
      if (!cancelled) void beginStream(stored);
    }, 0);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      if (startedRef.current) {
        abortRef.current?.abort();
        abortRef.current = null;
      }
    };
  }, [attemptId, beginStream, user]);

  useEffect(() => {
    if (!state.sessionId || state.ended) return;
    const startedAt = attempt?.startedAt || attempt?.createdAt || Date.now();
    const update = () => setElapsed(Math.max(0, Math.floor((Date.now() - startedAt) / 1000)));
    update();
    const timer = window.setInterval(update, 1000);
    return () => window.clearInterval(timer);
  }, [attempt?.createdAt, attempt?.startedAt, state.ended, state.sessionId]);

  useEffect(() => {
    if (chatRef.current) {
      chatRef.current.scrollTop = chatRef.current.scrollHeight;
    }
  }, [conversation, state.evaluating, state.starting]);

  useEffect(() => {
    const warnBeforeLeave = (event: BeforeUnloadEvent) => {
      if (state.sessionId && !state.ended) {
        event.preventDefault();
        event.returnValue = '';
      }
    };
    window.addEventListener('beforeunload', warnBeforeLeave);
    return () => window.removeEventListener('beforeunload', warnBeforeLeave);
  }, [state.ended, state.sessionId]);

  const finishInterview = useCallback(
    async (finalSessionId?: string | null, skipConfirm = false) => {
      const sid = finalSessionId || stateRef.current.sessionId || attemptRef.current?.sessionId;
      if (!sid) return false;
      if (endingRef.current) return false;

      if (!skipConfirm) {
        const accepted = await confirm({
          title: '结束本次面试？',
          detail:
            '结束后无法继续作答；系统会保存当前有效问答并生成最终报告。建议至少完成一道题。',
          confirmLabel: '结束并查看结果',
          danger: true,
        });
        if (!accepted) return false;
      }

      endingRef.current = true;
      setState((current) => ({
        ...current,
        ending: true,
        readyForAnswer: false,
      }));
      try {
        await interviewApi.end(sid, 'candidate_ended');
        abortRef.current?.abort();
        const recordId = stateRef.current.recordId || attemptRef.current?.recordId;
        setState((current) => ({
          ...current,
          ending: false,
          ended: true,
          recoveryMessage: null,
          streamError: null,
        }));
        if (attemptRef.current) {
          persistAttempt({
            ...attemptRef.current,
            phase: 'ended',
            sessionId: sid,
          });
        }
        toast.success('面试已结束，正在打开复盘页');
        router.push(recordId ? `/interviews/${recordId}` : '/interviews');
        return true;
      } catch (caught) {
        endingRef.current = false;
        setState((current) => ({
          ...current,
          ending: false,
          readyForAnswer: false,
          recoveryMessage:
            caught instanceof Error ? caught.message : '结束请求未完成，请稍后重试',
        }));
        toast.error(caught instanceof Error ? caught.message : '结束面试失败');
        return false;
      }
    },
    [confirm, persistAttempt, router, toast]
  );

  const submitAnswer = async () => {
    if (submitLock.current || !state.sessionId || !state.readyForAnswer) return;
    if (!answer.trim()) {
      toast.info('请先输入你的回答');
      return;
    }
    if (acceptedIndexRef.current === state.currentQuestionIndex) return;

    const currentIndex = state.currentQuestionIndex;
    const submitted = answer.trim();
    submitLock.current = true;
    setState((current) => ({ ...current, evaluating: true, readyForAnswer: false }));

    try {
      await interviewApi.submitAnswer(state.sessionId, submitted, currentIndex);
      acceptedIndexRef.current = currentIndex;
      setConversation((items) => [
        ...items,
        {
          id: `answer-${currentIndex}-${Date.now()}`,
          kind: 'answer',
          content: submitted,
          index: currentIndex,
          timestamp: Date.now(),
        },
      ]);
      setAnswer('');
      setState((current) => ({
        ...current,
        answeredCount: Math.max(current.answeredCount, currentIndex),
        evaluating: true,
        readyForAnswer: false,
      }));
    } catch (caught) {
      if (caught instanceof ApiError && caught.status === 409) {
        acceptedIndexRef.current = currentIndex;
        setState((current) => ({
          ...current,
          evaluating: true,
          readyForAnswer: false,
        }));
        toast.info('系统已接收当前答案，请等待下一题，避免重复提交');
      } else {
        setState((current) => ({
          ...current,
          evaluating: false,
          readyForAnswer: true,
        }));
        toast.error(caught instanceof Error ? caught.message : '答案提交失败，请重试');
      }
    } finally {
      submitLock.current = false;
    }
  };

  const percent = Math.min(
    100,
    Math.round((state.answeredCount / Math.max(1, state.totalQuestions)) * 100)
  );
  const canAnswer =
    Boolean(state.sessionId) &&
    state.readyForAnswer &&
    !state.starting &&
    !state.evaluating &&
    !state.ending &&
    !state.ended &&
    Boolean(state.currentQuestionText);

  const recovery = useMemo(() => {
    if (!initialized) return null;
    if (!attemptId || !attempt) {
      return {
        title: '面试参数已失效',
        detail: '当前浏览器没有找到这次面试的启动参数。请返回配置页重新创建。',
        canFinish: false,
      };
    }
    if (state.recoveryMessage && !state.ending) {
      return {
        title: attempt.phase === 'failed' ? '面试未能启动' : '面试连接已中断',
        detail: state.recoveryMessage,
        canFinish: Boolean(state.sessionId),
      };
    }
    return null;
  }, [
    attempt,
    attemptId,
    initialized,
    state.ending,
    state.recoveryMessage,
    state.sessionId,
  ]);

  if (!initialized) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-paper">
        <LoaderCircle className="h-6 w-6 animate-spin text-clay" />
      </div>
    );
  }

  return (
    <div className="flex min-h-screen flex-col bg-paper text-ink">
      <header className="sticky top-0 z-30 border-b border-line bg-panel/90 backdrop-blur-xl">
        <div className="mx-auto flex max-w-6xl items-center justify-between gap-4 px-4 py-3 sm:px-6">
          <Link href="/" className="min-w-0">
            <span className="hidden sm:block">
              <BrandMark />
            </span>
            <span className="font-times text-lg font-bold text-ink sm:hidden">InterMind</span>
          </Link>

          <div className="flex min-w-0 flex-1 items-center justify-end gap-2 sm:gap-4">
            <div className="flex items-center gap-2 rounded-full border border-line bg-paper/65 px-3 py-1.5">
              <span
                className={`h-2 w-2 rounded-full ${
                  state.ended
                    ? 'bg-muted'
                    : state.recoveryMessage
                      ? 'bg-danger'
                      : 'animate-soft-pulse bg-sage'
                }`}
              />
              <span className="font-times text-sm font-semibold">
                {formatElapsedClock(elapsed)}
              </span>
            </div>
            <div className="hidden min-w-40 items-center gap-3 sm:flex">
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-clay-soft">
                <div
                  className="h-full rounded-full bg-clay transition-all duration-500"
                  style={{ width: `${percent}%` }}
                />
              </div>
              <span className="font-times text-xs text-muted">
                {state.answeredCount}/{state.totalQuestions}
              </span>
            </div>
            <button
              type="button"
              className="btn btn-secondary min-h-9 px-3 text-xs"
              disabled={state.ending || state.ended}
              onClick={() => void finishInterview()}
            >
              <Square className="h-3.5 w-3.5" />
              {state.ending ? '正在收尾…' : '结束面试'}
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto flex w-full max-w-5xl flex-1 flex-col px-4 pb-44 pt-7 sm:px-6 sm:pt-10">
        <div className="mb-6 flex flex-wrap items-end justify-between gap-3">
          <div>
            <p className="eyebrow mb-1">Live interview</p>
            <h1 className="font-serif text-2xl font-semibold text-ink sm:text-3xl">
              校招综合面试
            </h1>
            <p className="mt-1 text-xs text-muted">
              {attempt?.display.projectName
                ? `${attempt.display.projectName}${
                    attempt.display.versionNo ? ` · 版本 ${attempt.display.versionNo}` : ''
                  }`
                : attempt?.display.resumeName || 'InterMind 智能面试'}
            </p>
          </div>
          <div className="flex items-center gap-2 text-xs text-muted">
            {state.sessionId ? (
              <span>
                会话 <strong className="font-times text-ink">{state.sessionId.slice(-8)}</strong>
              </span>
            ) : null}
            {state.currentQuestionIndex > 0 ? (
              <span>
                第{' '}
                <strong className="font-times text-ink">
                  {state.currentQuestionIndex}
                </strong>{' '}
                题
              </span>
            ) : null}
          </div>
        </div>

        {state.streamError && !state.ended ? (
          <div
            role="alert"
            className="mb-5 flex items-start gap-3 rounded-2xl border border-danger/25 bg-danger/5 p-4 text-sm leading-6 text-danger"
          >
            <AlertTriangle className="mt-1 h-4 w-4 shrink-0" />
            {state.streamError}
          </div>
        ) : null}

        {recovery ? (
          <section className="panel mx-auto w-full max-w-2xl p-7 text-center sm:p-10">
            <span className="mx-auto mb-5 flex h-14 w-14 items-center justify-center rounded-full bg-clay-soft text-clay">
              <WifiOff className="h-6 w-6" />
            </span>
            <p className="eyebrow mb-1">Session recovery</p>
            <h2 className="font-serif text-2xl font-semibold text-ink">{recovery.title}</h2>
            <p className="mx-auto mt-3 max-w-lg text-sm leading-7 text-muted">
              {recovery.detail}
            </p>
            {attempt?.sessionId ? (
              <p className="mt-4 text-xs text-muted">
                会话编号：<span className="font-times text-ink">{attempt.sessionId}</span>
              </p>
            ) : null}
            <div className="mt-7 flex flex-wrap justify-center gap-3">
              <Link href="/interview/new" className="btn btn-secondary">
                <ArrowLeft className="h-4 w-4" />
                返回面试配置
              </Link>
              {recovery.canFinish ? (
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={state.ending}
                  onClick={() => void finishInterview(attempt?.sessionId, false)}
                >
                  {state.ending ? '正在结束并生成报告…' : '结束本次面试'}
                  {!state.ending ? <ArrowRight className="h-4 w-4" /> : null}
                </button>
              ) : null}
            </div>
          </section>
        ) : (
          <>
            <div
              ref={chatRef}
              className="min-h-[430px] flex-1 space-y-7 overflow-y-auto pb-6"
              aria-live="polite"
            >
              {conversation.length === 0 && state.starting ? (
                <div className="panel mx-auto max-w-2xl p-7 sm:p-9">
                  <div className="flex items-center gap-3 text-clay">
                    <LoaderCircle className="h-5 w-5 animate-spin" />
                    <span className="text-sm font-medium">
                      正在创建会话并生成第一道问题
                    </span>
                  </div>
                  <p className="mt-4 text-sm leading-7 text-muted">
                    系统正在读取你选择的简历、源码项目与岗位要求。首次生成可能需要数十秒，请保留此页面。
                  </p>
                  <div className="mt-7 space-y-3">
                    <div className="h-4 w-2/3 animate-pulse rounded-full bg-clay-soft" />
                    <div className="h-4 w-full animate-pulse rounded-full bg-clay-soft/70" />
                    <div className="h-4 w-4/5 animate-pulse rounded-full bg-clay-soft/55" />
                  </div>
                </div>
              ) : null}

              {conversation.map((item) => {
                if (item.kind === 'system') {
                  return (
                    <div
                      key={item.id}
                      className="mx-auto flex max-w-2xl items-start gap-3 rounded-2xl border border-line bg-panel/70 px-4 py-3 text-xs leading-6 text-muted"
                    >
                      <AlertTriangle className="mt-1 h-4 w-4 shrink-0 text-clay" />
                      {item.content}
                    </div>
                  );
                }
                if (item.kind === 'question') {
                  return (
                    <article key={item.id} className="flex items-start gap-4">
                      <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-clay text-white shadow-sm">
                        <MessageSquareText className="h-[18px] w-[18px]" />
                      </span>
                      <div className="min-w-0 max-w-[88%]">
                        <div className="mb-2 flex flex-wrap items-center gap-2 text-xs text-muted">
                          <span>面试官</span>
                          <span>·</span>
                          <span>第 {item.index} 题</span>
                        </div>
                        <div className="rounded-[24px] rounded-tl-md border border-line bg-panel px-5 py-4 shadow-soft sm:px-6 sm:py-5">
                          <p className="whitespace-pre-wrap text-base leading-8 text-ink">
                            {item.content}
                          </p>
                        </div>
                      </div>
                    </article>
                  );
                }
                return (
                  <article key={item.id} className="flex items-start justify-end gap-4">
                    <div className="min-w-0 max-w-[88%]">
                      <div className="mb-2 text-right text-xs text-muted">我的回答</div>
                      <div className="rounded-[24px] rounded-tr-md bg-clay px-5 py-4 text-white shadow-soft sm:px-6">
                        <p className="whitespace-pre-wrap text-[15px] leading-8">
                          {item.content}
                        </p>
                      </div>
                    </div>
                    <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-2xl bg-ink text-panel">
                      {user?.username?.slice(0, 1).toUpperCase() || '我'}
                    </span>
                  </article>
                );
              })}

              {state.starting && conversation.length > 0 ? (
                <div className="flex items-center gap-3 pl-14 text-sm text-muted">
                  <LoaderCircle className="h-4 w-4 animate-spin text-clay" />
                  正在生成下一题…
                </div>
              ) : null}

              {state.evaluating && !state.starting && !state.ended ? (
                <div className="flex items-center gap-3 pl-14 text-sm text-muted">
                  <LoaderCircle className="h-4 w-4 animate-spin text-clay" />
                  已提交答案，正在评估并规划下一题…
                </div>
              ) : null}

              {state.ended ? (
                <section className="panel mx-auto max-w-2xl p-7 text-center sm:p-8">
                  <CheckCircle2 className="mx-auto mb-4 h-8 w-8 text-sage" />
                  <h2 className="font-serif text-2xl font-semibold text-ink">本次面试已结束</h2>
                  <p className="mt-2 text-sm leading-7 text-muted">
                    {state.streamError ||
                      '本次面试流程已完成，你可以前往复盘页查看报告生成状态。'}
                  </p>
                  <div className="mt-6 flex flex-wrap justify-center gap-3">
                    {state.recordId ? (
                      <Link href={`/interviews/${state.recordId}`} className="btn btn-primary">
                        查看最终报告
                        <ArrowRight className="h-4 w-4" />
                      </Link>
                    ) : null}
                    <Link href="/interviews" className="btn btn-secondary">
                      查看历史记录
                    </Link>
                  </div>
                </section>
              ) : null}
            </div>

            {!state.ended ? (
              <div className="sticky bottom-4 z-20 mt-4">
                <div className="rounded-[26px] border border-line bg-panel/95 p-3 shadow-float backdrop-blur-xl">
                  <textarea
                    className="block min-h-24 w-full resize-none rounded-[20px] bg-transparent px-3 py-2.5 text-[15px] leading-7 text-ink outline-none placeholder:text-muted/60 disabled:opacity-55"
                    value={answer}
                    disabled={!canAnswer}
                    placeholder={
                      state.starting
                        ? '面试官正在生成问题…'
                        : state.evaluating
                          ? '正在评估并生成下一题…'
                          : state.readyForAnswer
                            ? '输入你的回答。Enter 提交，Shift + Enter 换行。'
                            : '请等待当前问题就绪…'
                    }
                    onChange={(event) => setAnswer(event.target.value)}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter' && !event.shiftKey) {
                        event.preventDefault();
                        if (canAnswer && answer.trim()) void submitAnswer();
                      }
                    }}
                  />
                  <div className="flex items-center justify-between gap-3 border-t border-line px-2 pt-2.5">
                    <span className="hidden items-center gap-2 text-[11px] text-muted sm:flex">
                      <FileText className="h-3.5 w-3.5" />
                      回答由智能评估引擎处理；InterMind 不自行生成评分或追问
                    </span>
                    <button
                      type="button"
                      className="btn btn-primary ml-auto min-h-9 px-4"
                      disabled={!canAnswer || !answer.trim() || state.ending}
                      onClick={() => void submitAnswer()}
                    >
                      <Send className="h-4 w-4" />
                      提交答案
                    </button>
                  </div>
                </div>
              </div>
            ) : null}
          </>
        )}
      </main>
    </div>
  );
}

