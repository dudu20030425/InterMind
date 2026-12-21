import type {
  InterviewStartRequest,
  ProjectVersionDetail,
  ResumeInfo,
} from './types';

export interface InterviewConfigDraft {
  resumeId?: number;
  projectId?: string;
  versionId?: string;
  difficulty: string;
  positionName: string;
  companyName: string;
  jobDescription: string;
}

const MAX_JD_BYTES = 8192;
const POSITIVE_ID = /^[1-9]\d*$/;

export const byteLength = (value: string) => new TextEncoder().encode(value).length;

export const sanitizeCompanyName = (value: string) =>
  value.replace(/[<>&"'`]/g, '').trim();

export const validateInterviewDraft = (draft: InterviewConfigDraft) => {
  if (
    (draft.projectId && !draft.versionId) ||
    (!draft.projectId && draft.versionId) ||
    (draft.projectId && !POSITIVE_ID.test(draft.projectId)) ||
    (draft.versionId && !POSITIVE_ID.test(draft.versionId))
  ) {
    return '项目 ID 和版本 ID 必须完整且为有效的正整数';
  }
  if (!draft.resumeId && !draft.versionId) {
    return '请至少选择一份简历或一个已就绪的源码项目版本';
  }
  if (!draft.difficulty.trim()) return '请选择面试难度';
  if (byteLength(draft.jobDescription.trim()) > MAX_JD_BYTES) {
    return '岗位 JD 超过 8 KiB，请精简后再试';
  }
  return null;
};

export const buildInterviewRequest = (
  draft: InterviewConfigDraft
): InterviewStartRequest => {
  const error = validateInterviewDraft(draft);
  if (error) throw new Error(error);

  return {
    type: '综合面试',
    domain: '校招简历面试',
    difficulty: draft.difficulty,
    company_name: sanitizeCompanyName(draft.companyName),
    position_name: draft.positionName.trim().slice(0, 100),
    job_description: draft.jobDescription.trim(),
    ...(draft.resumeId ? { resume_id: draft.resumeId } : {}),
    ...(draft.projectId && draft.versionId
      ? { project_id: draft.projectId, version_id: draft.versionId }
      : {}),
  };
};

export const isReadyProjectVersion = (
  detail: ProjectVersionDetail,
  projectId: string,
  versionId: string
) =>
  detail.project_id === projectId &&
  detail.version.project_id === projectId &&
  detail.version.version_id === versionId &&
  detail.version.version_status === 'READY' &&
  detail.job.status === 'SUCCEEDED';

export const defaultResume = (resumes: ResumeInfo[]) =>
  resumes.find((item) => item.is_default === 1) || resumes[0] || null;

export const validateResumeFile = (file: File | null) => {
  if (!file) return '请选择 PDF 简历';
  if (!file.name.toLowerCase().endsWith('.pdf')) return '仅支持 PDF 格式简历';
  if (file.size <= 0) return '简历文件不能为空';
  if (file.size > 10 * 1024 * 1024) return '简历文件不能超过 10 MB';
  return null;
};

export const validateProjectZip = (file: File | null) => {
  if (!file) return '请选择项目 ZIP 文件';
  if (!file.name.toLowerCase().endsWith('.zip')) return '仅支持 ZIP 格式项目源码';
  if (file.size <= 0) return '项目文件不能为空';
  if (file.size > 20 * 1024 * 1024) return '项目 ZIP 不能超过 20 MiB';
  return null;
};

export const createRequestKey = () => {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID();
  }
  return `intermind-${Date.now()}-${Math.random().toString(36).slice(2)}`;
};

