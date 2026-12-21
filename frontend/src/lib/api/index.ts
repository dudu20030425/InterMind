import {
  API_BASE_URL,
  ApiError,
  apiRequest,
  deleteJson,
  getJson,
  postJson,
  putJson,
  readToken,
} from './client';
import type {
  AnswerRecordResponse,
  AuthResponse,
  InterviewEvaluation,
  InterviewRecordListResponse,
  InterviewStartRequest,
  ModelPayload,
  ProjectDTO,
  ProjectSubmissionResult,
  ProjectVersionDetail,
  ProjectVersionDTO,
  ResumeInfo,
  ResumeListResponse,
  SessionResponse,
  SubmitAnswerResponse,
  UserModelDetail,
  UserModelItem,
  UserModelListResponse,
  UserProfile,
} from '../types';

export { API_BASE_URL, ApiError };

const seg = (value: string | number) => encodeURIComponent(String(value));

export const authApi = {
  login: (email: string, password: string) =>
    postJson<AuthResponse>('/user/login', { email, password }, { auth: false }),
  register: (username: string, email: string, password: string) =>
    postJson<AuthResponse>('/user/register', { username, email, password }, { auth: false }),
  profile: (signal?: AbortSignal) => getJson<UserProfile>('/user/profile', { signal }),
  updateProfile: (payload: { username?: string; email?: string }) =>
    putJson<UserProfile>('/user/profile', payload),
};

export const resumeApi = {
  list: (signal?: AbortSignal) =>
    getJson<ResumeListResponse>('/resume/list', { signal }),
  upload: (file: File) => {
    const form = new FormData();
    form.append('resume', file);
    return apiRequest<{ resume_id: number; message: string }>('/resume/upload', {
      method: 'POST',
      body: form,
      timeoutMs: 300_000,
    });
  },
  get: (id: number) => getJson<{ resume: ResumeInfo }>(`/resume/${seg(id)}`),
  setDefault: (id: number) =>
    postJson<{ message: string }>('/resume/set-default', { resume_id: id }),
  remove: (id: number) => deleteJson<{ message: string }>(`/resume/${seg(id)}`),
};

export const projectApi = {
  list: (signal?: AbortSignal) =>
    getJson<{ projects: ProjectDTO[] }>('/projects', { signal }),
  versions: (projectId: string, signal?: AbortSignal) =>
    getJson<{ versions: ProjectVersionDTO[] }>(`/projects/${seg(projectId)}/versions`, {
      signal,
    }),
  detail: (projectId: string, versionId: string, signal?: AbortSignal) =>
    getJson<ProjectVersionDetail>(
      `/projects/${seg(projectId)}/versions/${seg(versionId)}`,
      { signal }
    ),
  create: (file: File, name: string, requestKey: string, consent: boolean) => {
    const form = new FormData();
    form.append('file', file);
    form.append('name', name);
    form.append('request_key', requestKey);
    form.append('external_model_consent', consent ? 'true' : 'false');
    return apiRequest<ProjectSubmissionResult>('/projects', {
      method: 'POST',
      body: form,
      timeoutMs: 300_000,
    });
  },
  createVersion: (
    projectId: string,
    file: File,
    requestKey: string,
    consent: boolean
  ) => {
    const form = new FormData();
    form.append('file', file);
    form.append('request_key', requestKey);
    form.append('external_model_consent', consent ? 'true' : 'false');
    return apiRequest<ProjectSubmissionResult>(`/projects/${seg(projectId)}/versions`, {
      method: 'POST',
      body: form,
      timeoutMs: 300_000,
    });
  },
};

export const modelApi = {
  check: (signal?: AbortSignal) =>
    getJson<{ configured: boolean }>('/user/model/check', { signal }),
  list: (signal?: AbortSignal) =>
    getJson<UserModelListResponse>('/user/model/list?page=1&size=100', { signal }),
  detail: (id: number) =>
    getJson<UserModelDetail>(`/user/model/details/${seg(id)}`),
  create: (payload: ModelPayload) =>
    postJson<{ state: string }>('/user/create/model', payload),
  update: (id: number, payload: ModelPayload) =>
    putJson<Record<string, never>>(`/user/model/update/${seg(id)}`, payload),
  remove: (id: number) =>
    deleteJson<Record<string, never>>(`/user/model/delete/${seg(id)}`),
};

export const interviewApi = {
  records: (page = 1, pageSize = 10, signal?: AbortSignal) =>
    getJson<InterviewRecordListResponse>(
      `/interview/records?page=${page}&page_size=${pageSize}`,
      { signal }
    ),
  evaluation: (reportId: number, signal?: AbortSignal) =>
    getJson<InterviewEvaluation>(
      `/mianshi/evaluation?report_id=${seg(reportId)}`,
      { signal, timeoutMs: 180_000 }
    ),
  answers: (reportId: number, signal?: AbortSignal) =>
    getJson<AnswerRecordResponse>(
      `/mianshi/answer-record?report_id=${seg(reportId)}`,
      { signal, timeoutMs: 180_000 }
    ),
  session: (sessionId: string, signal?: AbortSignal) =>
    getJson<SessionResponse>(
      `/mianshi/session/info?session_id=${encodeURIComponent(sessionId)}`,
      { signal }
    ),
  submitAnswer: (
    sessionId: string,
    answer: string,
    questionIndex: number
  ) =>
    postJson<SubmitAnswerResponse>(
      '/mianshi/answer/submit',
      {
        session_id: sessionId,
        answer,
        metadata: { question_index: String(questionIndex) },
      },
      { timeoutMs: 30_000 }
    ),
  end: (sessionId: string, reason = 'candidate_ended') =>
    postJson<{
      status: string;
      message?: string;
      duration?: number;
      end_time?: number;
      total_questions?: number;
      answered_questions?: number;
    }>(
      '/mianshi/interview/end',
      { session_id: sessionId, reason },
      { timeoutMs: 45_000 }
    ),
};

export async function openInterviewStream(
  payload: InterviewStartRequest,
  signal: AbortSignal
) {
  const token = readToken();
  if (!token) throw new ApiError('登录状态已失效，请重新登录', 401);

  const response = await fetch(`${API_BASE_URL}/mianshi/stream/start`, {
    method: 'POST',
    headers: {
      Accept: 'text/event-stream',
      'Cache-Control': 'no-cache',
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`,
    },
    body: JSON.stringify(payload),
    signal,
    cache: 'no-store',
  });

  if (!response.ok) {
    const contentType = response.headers.get('content-type') || '';
    const body = contentType.includes('json')
      ? ((await response.json().catch(() => null)) as {
          message?: string;
        } | null)
      : null;
    throw new ApiError(
      body?.message || `面试启动失败（${response.status}）`,
      response.status
    );
  }

  if (!response.body) {
    throw new ApiError('当前浏览器无法读取面试流', 0);
  }
  return response;
}

