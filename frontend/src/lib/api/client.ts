export const API_BASE_URL = (process.env.NEXT_PUBLIC_API_BASE_URL || '/api').replace(/\/$/, '');

export const AUTH_TOKEN_KEY = 'intermind_token';
export const AUTH_TOKEN_CLEARED_EVENT = 'intermind-auth-token-cleared';

export class ApiError extends Error {
  status: number;
  code?: number;

  constructor(message: string, status = 0, code?: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

interface ApiRequestOptions extends RequestInit {
  timeoutMs?: number;
  auth?: boolean;
  unwrap?: boolean;
}

interface ApiEnvelope {
  code: number;
  message?: string;
  data?: unknown;
}

export const readToken = () => {
  if (typeof window === 'undefined') return null;
  return window.localStorage.getItem(AUTH_TOKEN_KEY);
};

export const writeToken = (token: string) => {
  if (typeof window === 'undefined') return;
  window.localStorage.setItem(AUTH_TOKEN_KEY, token);
};

export const clearToken = (expectedToken?: string) => {
  if (typeof window === 'undefined') return false;
  const current = window.localStorage.getItem(AUTH_TOKEN_KEY);
  if (expectedToken && current !== expectedToken) return false;
  window.localStorage.removeItem(AUTH_TOKEN_KEY);
  window.dispatchEvent(new Event(AUTH_TOKEN_CLEARED_EVENT));
  return true;
};

export const unwrapEnvelope = <T>(payload: unknown): T => {
  if (!payload || typeof payload !== 'object' || !('code' in payload)) {
    return payload as T;
  }

  const envelope = payload as ApiEnvelope;
  if (envelope.code !== 200) {
    throw new ApiError(envelope.message || '请求失败', 0, envelope.code);
  }

  let data = envelope.data;
  if (
    data &&
    typeof data === 'object' &&
    !Array.isArray(data) &&
    Object.keys(data).length === 1 &&
    'data' in data
  ) {
    data = (data as { data: unknown }).data;
  }
  return data as T;
};

const responseMessage = async (response: Response) => {
  const fallback = response.statusText || `请求失败（${response.status}）`;
  const contentType = response.headers.get('content-type') || '';
  if (!contentType.includes('json')) {
    const text = await response.text().catch(() => '');
    return text.slice(0, 300) || fallback;
  }
  const payload = (await response.json().catch(() => null)) as ApiEnvelope | null;
  return payload?.message || fallback;
};

const abortError = () => new DOMException('Request aborted', 'AbortError');

export async function apiRequest<T>(
  path: string,
  options: ApiRequestOptions = {}
): Promise<T> {
  const {
    timeoutMs = 60_000,
    auth = true,
    unwrap = true,
    signal,
    headers: rawHeaders,
    body,
    ...fetchOptions
  } = options;

  const token = auth ? readToken() : null;
  const headers = new Headers(rawHeaders);
  headers.set('Accept', 'application/json');
  if (body !== undefined && !(body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }

  const controller = new AbortController();
  const onAbort = () => controller.abort();
  if (signal?.aborted) controller.abort();
  signal?.addEventListener('abort', onAbort, { once: true });
  const timeout = timeoutMs > 0 ? window.setTimeout(() => controller.abort(), timeoutMs) : null;

  try {
    const response = await fetch(`${API_BASE_URL}${path}`, {
      ...fetchOptions,
      body,
      headers,
      signal: controller.signal,
      cache: 'no-store',
    });

    if (!response.ok) {
      if (response.status === 401 && auth) clearToken(token || undefined);
      const message = await responseMessage(response);
      throw new ApiError(message, response.status);
    }

    if (response.status === 204) return undefined as T;
    const payload = await response.json();
    return unwrap ? unwrapEnvelope<T>(payload) : (payload as T);
  } catch (error) {
    if (error instanceof ApiError) throw error;
    if (error instanceof DOMException && error.name === 'AbortError') {
      if (signal?.aborted) throw abortError();
      throw new ApiError('请求超时，请稍后重试', 408);
    }
    throw new ApiError(
      error instanceof Error ? error.message : '网络连接失败，请稍后重试',
      0
    );
  } finally {
    if (timeout !== null) window.clearTimeout(timeout);
    signal?.removeEventListener('abort', onAbort);
  }
}

export const getJson = <T>(path: string, options: ApiRequestOptions = {}) =>
  apiRequest<T>(path, options);

export const postJson = <T>(path: string, body: unknown, options: ApiRequestOptions = {}) =>
  apiRequest<T>(path, {
    ...options,
    method: 'POST',
    body: JSON.stringify(body),
  });

export const putJson = <T>(path: string, body: unknown, options: ApiRequestOptions = {}) =>
  apiRequest<T>(path, {
    ...options,
    method: 'PUT',
    body: JSON.stringify(body),
  });

export const deleteJson = <T>(path: string, options: ApiRequestOptions = {}) =>
  apiRequest<T>(path, { ...options, method: 'DELETE' });

