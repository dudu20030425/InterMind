export const cnNumber = (value: number | null | undefined) => {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  return value.toFixed(0);
};

export const formatFileSize = (bytes: number) => {
  if (!Number.isFinite(bytes) || bytes < 0) return '未知大小';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(2)} MB`;
};

export const toDate = (value: number | string | null | undefined): Date | null => {
  if (value === null || value === undefined || value === '') return null;
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) return null;
    return new Date(value < 1_000_000_000_000 ? value * 1000 : value);
  }
  if (/^\d+$/.test(value)) {
    const numeric = Number(value);
    return toDate(numeric);
  }
  const date = new Date(value);
  return Number.isFinite(date.getTime()) ? date : null;
};

export const formatDateTime = (value: number | string | null | undefined) => {
  const date = toDate(value);
  if (!date) return '时间未知';
  return new Intl.DateTimeFormat('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(date);
};

export const formatDuration = (seconds: number | null | undefined) => {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) return '—';
  const safe = Math.max(0, Math.round(seconds));
  const minutes = Math.floor(safe / 60);
  const rest = safe % 60;
  return minutes > 0 ? `${minutes} 分 ${rest} 秒` : `${rest} 秒`;
};

export const formatElapsedClock = (seconds: number) => {
  const safe = Math.max(0, Math.floor(seconds));
  const hours = Math.floor(safe / 3600);
  const minutes = Math.floor((safe % 3600) / 60);
  const secs = safe % 60;
  return hours > 0
    ? `${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
    : `${String(minutes).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
};

export const statusLabel = (status?: string | null) => {
  const value = (status || '').toLowerCase();
  const labels: Record<string, string> = {
    pending: '等待中',
    processing: '处理中',
    running: '运行中',
    ready: '可用',
    succeeded: '已完成',
    completed: '已完成',
    active: '进行中',
    paused: '已暂停',
    failed: '失败',
  };
  return labels[value] || status || '未知';
};

export const difficultyLabel = (value?: string | null) =>
  value || '未设置';

export const interviewStatus = (record: {
  status?: string | null;
  report?: string | null;
}) => {
  const raw = (record.status || '').toLowerCase();
  if (raw === 'completed' && !record.report) return '报告生成中';
  return statusLabel(raw);
};

