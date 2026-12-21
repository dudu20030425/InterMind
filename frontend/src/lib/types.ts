export interface UserProfile {
  id: number;
  username: string;
  email: string;
  role?: string;
  nickname?: string;
  avatar?: string;
  created_at?: number;
  updated_at?: number;
}

export interface AuthResponse {
  token: string;
  user: UserProfile;
}

export interface ResumeInfo {
  id: number;
  user_id: number;
  file_name: string;
  file_size: number;
  file_type: string;
  is_default: number;
  created_at: number;
  updated_at: number;
}

export interface ResumeListResponse {
  resumes: ResumeInfo[];
  total: number;
  page: number;
  page_size: number;
}

export interface ProjectDTO {
  project_id: string;
  name: string;
  active_version_id?: string | null;
  created_at: string;
  updated_at: string;
}

export interface ProjectVersionDTO {
  project_id: string;
  version_id: string;
  version_no: string;
  version_status: 'PENDING' | 'PROCESSING' | 'READY' | 'FAILED' | string;
  created_at: string;
  ready_at?: string | null;
}

export interface ImportJobDTO {
  job_id: string;
  status: 'PENDING' | 'RUNNING' | 'SUCCEEDED' | 'FAILED' | string;
  phase: 'PENDING' | 'PARSE' | 'CHUNK' | 'INDEX' | string;
  failure_code?: string | null;
}

export interface ProjectImportStatsDTO {
  included_count: string;
  excluded_count: string;
  included_bytes: string;
}

export interface ProjectVersionDetail {
  project_id: string;
  version: ProjectVersionDTO;
  job: ImportJobDTO;
  stats?: ProjectImportStatsDTO | null;
}

export interface ProjectSubmissionResult {
  project_id: string;
  version_id: string;
  version_no: string;
  job_id: string;
  version_status: string;
  job_status: string;
  reused: boolean;
  stats?: ProjectImportStatsDTO | null;
}

export interface UserModelItem {
  id: number;
  name: string;
  model_key: string;
  protocol: string;
  base_url: string;
  provider_name: string;
  meta_id?: number;
  default_params?: string;
  config_json?: string;
  scope: number;
  status: number;
  created_at: number;
  updated_at: number;
  has_secret: boolean;
  secret_hint?: string;
  is_default: number;
}

export interface UserModelListResponse {
  list: UserModelItem[];
  total: number;
  page: number;
  size: number;
}

export interface UserModelDetail extends UserModelItem {}

export interface ModelPayload {
  name: string;
  model_key: string;
  protocol: string;
  base_url: string;
  provider_name: string;
  api_key?: string;
  meta_id?: number;
  default_params?: string;
  config_json?: string;
  scope?: number;
  status?: number;
  is_default?: number;
}

export interface InterviewRecord {
  id: number;
  user_id: number;
  type: string;
  difficulty: string;
  domain: string;
  company_name?: string | null;
  position_name?: string | null;
  status: string;
  duration?: number | null;
  resume_id?: number | null;
  score?: number | null;
  report?: string | null;
  created_at?: number | string | null;
  updated_at?: number | string | null;
  completed_at?: number | string | null;
  total_questions?: number | null;
  answered_questions?: number | null;
  metadata?: Record<string, string> | null;
}

export interface InterviewRecordListResponse {
  records: InterviewRecord[];
  total: number;
  page: number;
  page_size: number;
}

export interface EvaluationDimension {
  dimension_name: string;
  evaluation?: string | null;
  score: number;
}

export interface InterviewEvaluation {
  report_id?: number;
  score?: number;
  comment: string;
  dimensions: EvaluationDimension[];
}

export interface AnswerRecordMessage {
  order?: number;
  question: string;
  answer?: string | null;
}

export interface AnswerRecordComment {
  score: number;
  difficulty?: string | null;
  key_points?: string | null;
  know_points?: string | null;
  strengths?: string | null;
  weaknesses?: string | null;
  suggestion?: string | null;
  thinking?: string | null;
  reference?: string | null;
}

export interface AnswerRecord {
  order: number;
  content: string;
  message?: AnswerRecordMessage[] | null;
  comment?: AnswerRecordComment | null;
  optimization01?: unknown;
}

export interface AnswerRecordResponse {
  records: AnswerRecord[];
}

export interface InterviewStartRequest {
  type: '综合面试';
  domain: '校招简历面试';
  difficulty: string;
  company_name: string;
  position_name: string;
  job_description: string;
  resume_id?: number;
  project_id?: string;
  version_id?: string;
}

export interface SsePayload {
  type?: string;
  session_id?: string;
  record_id?: number;
  start_time?: number;
  message?: string;
  index?: number;
  total?: number;
  progress?: number;
  question_index?: number;
  project_id?: string;
  version_id?: string;
  data?: {
    question_text?: string;
    session_id?: string;
    index?: number;
  };
}

export interface SubmitAnswerResponse {
  status: string;
  message?: string;
  session_id?: string;
  question_index?: number;
  is_last_question?: boolean;
}

export interface SessionResponse {
  session: {
    session_id: string;
    user_id: number;
    record_id: number;
    status: string;
    start_time?: number;
    end_time?: number;
    metadata?: Record<string, string>;
  };
  current_question_index?: number;
  current_question_text?: string;
  answered_count?: number;
  total_count?: number;
  elapsed_time?: number;
}

