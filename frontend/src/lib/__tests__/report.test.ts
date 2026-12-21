import { describe, expect, it } from 'vitest';
import {
  correctionStatusLabel,
  extractProjectReport,
  normalizeEvaluation,
} from '../report';

describe('report normalization', () => {
  it('extracts grounded project facts and private source evidence', () => {
    const report = extractProjectReport([
      {
        order: 2,
        content: '介绍项目',
        optimization01: {
          SchemaVersion: 2,
          Context: {
            Verification: [
              {
                RunID: 3,
                ProjectSourceStatus: 'available',
                Project: {
                  project_id: '4',
                  version_id: '5',
                  snapshot_build_id: 'build-a',
                  snapshot_manifest_hash: 'hash-a',
                },
                Claims: [
                  {
                    FactIndex: 1,
                    Quote: '使用了向量检索',
                    Claim: '项目使用了向量检索',
                    Verdict: 'incorrect',
                    Correction: '源码显示关键词检索',
                    MethodResultsV2: [
                      {
                        Method: 'code_rag',
                        Domain: 'private_project',
                        Relation: 'supports',
                        Coverage: 'partial',
                        Reason: '源码路径命中',
                      },
                    ],
                    Evidence: [
                      {
                        citation_id: 'c1',
                        evidence_domain: 'private_project',
                        source_id: 's1',
                        path: 'search.py',
                        start_line: 12,
                        end_line: 18,
                        quote: 'def keyword_search():',
                      },
                    ],
                  },
                ],
              },
            ],
            Base: {
              questions: [{ question_index: 2, assessment: { run_id: 3 } }],
              errors: [],
            },
          },
        },
      },
    ]);

    expect(report).not.toBeNull();
    expect(report?.projectId).toBe('4');
    expect(report?.versionId).toBe('5');
    expect(report?.facts[0]).toMatchObject({
      questionIndex: 2,
      verdict: 'incorrect',
      correction: '源码显示关键词检索',
      evidence: [
        {
          path: 'search.py',
          startLine: 12,
          endLine: 18,
        },
      ],
    });
  });

  it('keeps permission redaction for confirmed errors without source access', () => {
    const report = extractProjectReport([
      {
        order: 1,
        content: '项目',
        optimization01: {
          SchemaVersion: 2,
          Context: {
            Verification: [
              {
                RunID: 1,
                ProjectSourceStatus: 'unavailable',
                Project: { project_id: '4', version_id: '5' },
                Claims: [
                  {
                    FactIndex: 0,
                    Claim: 'claims',
                    Verdict: 'incorrect',
                    Reason: '不应展示的原因',
                    Correction: '不应展示',
                    Evidence: [
                      {
                        evidence_domain: 'private_project',
                        path: 'secret.py',
                      },
                    ],
                  },
                ],
              },
            ],
            Base: { questions: [], errors: [] },
          },
        },
      },
    ]);
    expect(report?.facts).toHaveLength(1);
    expect(report?.facts[0].reason).toBe('');
    expect(report?.facts[0].correction).toBe('');
    expect(report?.facts[0].evidence).toEqual([]);
  });

  it('only exposes confirmed errors and keeps lifecycle-only errors', () => {
    const report = extractProjectReport([
      {
        order: 1,
        content: '项目',
        optimization01: {
          SchemaVersion: 2,
          Context: {
            Verification: [
              {
                RunID: 1,
                ProjectSourceStatus: 'available',
                Project: { project_id: 4, version_id: 5 },
                Claims: [
                  { FactIndex: 0, Claim: '正确结论', Verdict: 'correct' },
                  { FactIndex: 1, Claim: '未确认结论', Verdict: 'unknown' },
                ],
              },
            ],
            Base: {
              questions: [{ question_index: 3, assessment: { run_id: 1 } }],
              errors: [
                {
                  source: { run_id: 1, fact_index: 2 },
                  record: {
                    id: 'error-2',
                    status: 'resolved',
                    original: {
                      verdict: 'incorrect',
                      claim: '源码不可访问前的确认错误',
                      correction: '已纠正结论',
                    },
                  },
                },
              ],
            },
          },
        },
      },
    ]);

    expect(report?.projectId).toBe('4');
    expect(report?.versionId).toBe('5');
    expect(report?.facts).toHaveLength(1);
    expect(report?.facts[0]).toMatchObject({
      questionIndex: 3,
      factIndex: 2,
      verdict: 'incorrect',
      errorStatus: 'resolved',
      correction: '已纠正结论',
    });
    expect(correctionStatusLabel('resolved')).toBe('已核验纠正');
    expect(correctionStatusLabel('unresolved')).toBe('纠错后仍未解决');
  });

  it('normalizes numeric dimensions and preserves a returned score', () => {
    const evaluation = normalizeEvaluation(11, {
      report_id: 11,
      score: 82,
      comment: '整体稳定',
      dimensions: [
        { dimension_name: '技术能力', score: 84, evaluation: '基础扎实' },
        { dimension_name: '表达', score: 80, evaluation: '' },
      ],
    });
    expect(evaluation.score).toBe(82);
    expect(evaluation.dimensions).toHaveLength(2);
  });
});

