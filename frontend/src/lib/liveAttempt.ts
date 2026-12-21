import type { InterviewStartRequest } from './types';

export type LiveAttemptPhase = 'prepared' | 'connecting' | 'active' | 'ended' | 'failed';

export interface LiveAttempt {
  id: string;
  phase: LiveAttemptPhase;
  userId: number;
  createdAt: number;
  request: InterviewStartRequest;
  display: {
    resumeName?: string;
    projectName?: string;
    versionNo?: string;
  };
  sessionId?: string;
  recordId?: number;
  startedAt?: number;
  error?: string;
}

const KEY_PREFIX = 'intermind_live_attempt:';
const storageKey = (id: string) => `${KEY_PREFIX}${id}`;

export const createAttemptId = () => {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) return crypto.randomUUID();
  return `attempt-${Date.now()}-${Math.random().toString(36).slice(2)}`;
};

export const saveLiveAttempt = (attempt: LiveAttempt) => {
  if (typeof window === 'undefined') return;
  try {
    window.sessionStorage.setItem(storageKey(attempt.id), JSON.stringify(attempt));
  } catch {
    // The URL still carries the attempt id; the live page will show a recoverable missing state.
  }
};

export const readLiveAttempt = (id: string): LiveAttempt | null => {
  if (typeof window === 'undefined' || !id) return null;
  try {
    const raw = window.sessionStorage.getItem(storageKey(id));
    if (!raw) return null;
    const value = JSON.parse(raw) as Partial<LiveAttempt>;
    if (
      value.id !== id ||
      !value.request ||
      typeof value.userId !== 'number' ||
      typeof value.phase !== 'string'
    ) {
      return null;
    }
    return value as LiveAttempt;
  } catch {
    return null;
  }
};

export const clearLiveAttempt = (id: string) => {
  if (typeof window === 'undefined') return;
  try {
    window.sessionStorage.removeItem(storageKey(id));
  } catch {
    // Best effort cleanup only.
  }
};

