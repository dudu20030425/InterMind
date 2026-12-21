import { describe, expect, it } from 'vitest';
import {
  buildInterviewRequest,
  defaultResume,
  isReadyProjectVersion,
  validateInterviewDraft,
  type InterviewConfigDraft,
} from '../interview';
import type { ProjectVersionDetail, ResumeInfo } from '../types';

const base: InterviewConfigDraft = {
  difficulty: '中等',
  positionName: ' 后端开发工程师 ',
  companyName: ' <示例&公司> ',
  jobDescription: '  负责服务端开发  ',
};

describe('interview configuration', () => {
  it('allows resume-only, project-only, and combined inputs', () => {
    expect(validateInterviewDraft({ ...base, resumeId: 7 })).toBeNull();
    expect(
      validateInterviewDraft({ ...base, projectId: '4', versionId: '5' })
    ).toBeNull();
    expect(
      validateInterviewDraft({
        ...base,
        resumeId: 7,
        projectId: '4',
        versionId: '5',
      })
    ).toBeNull();
  });

  it('rejects missing context and partial or invalid project IDs', () => {
    expect(validateInterviewDraft(base)).toContain('至少选择');
    expect(validateInterviewDraft({ ...base, projectId: '4' })).toContain('必须完整');
    expect(
      validateInterviewDraft({ ...base, projectId: '04', versionId: '5' })
    ).toContain('正整数');
  });

  it('keeps the backend enum values and preserves version IDs as strings', () => {
    const request = buildInterviewRequest({
      ...base,
      resumeId: 7,
      projectId: '4',
      versionId: '5',
    });
    expect(request).toEqual({
      type: '综合面试',
      domain: '校招简历面试',
      difficulty: '中等',
      company_name: '示例公司',
      position_name: '后端开发工程师',
      job_description: '负责服务端开发',
      resume_id: 7,
      project_id: '4',
      version_id: '5',
    });
  });

  it('accepts only READY versions whose import job succeeded', () => {
    const detail: ProjectVersionDetail = {
      project_id: '4',
      version: {
        project_id: '4',
        version_id: '5',
        version_no: '1',
        version_status: 'READY',
        created_at: '2026-12-20T00:00:00Z',
      },
      job: {
        job_id: '9',
        status: 'SUCCEEDED',
        phase: 'INDEX',
      },
    };
    expect(isReadyProjectVersion(detail, '4', '5')).toBe(true);
    expect(isReadyProjectVersion(detail, '4', '6')).toBe(false);
    expect(
      isReadyProjectVersion(
        { ...detail, job: { ...detail.job, status: 'RUNNING' } },
        '4',
        '5'
      )
    ).toBe(false);
  });

  it('selects the explicit default resume first', () => {
    const resumes: ResumeInfo[] = [
      {
        id: 1,
        user_id: 7,
        file_name: 'a.pdf',
        file_size: 10,
        file_type: 'pdf',
        is_default: 0,
        created_at: 1,
        updated_at: 1,
      },
      {
        id: 2,
        user_id: 7,
        file_name: 'b.pdf',
        file_size: 10,
        file_type: 'pdf',
        is_default: 1,
        created_at: 2,
        updated_at: 2,
      },
    ];
    expect(defaultResume(resumes)?.id).toBe(2);
  });
});

