import type {
  AnswerRecord,
  EvaluationDimension,
  InterviewEvaluation,
  InterviewRecord,
} from './types';

export interface ReportFactMethod {
  method: string;
  domain: string;
  relation: string;
  coverage: string;
  reason: string;
}

export interface ReportEvidence {
  citationId: string;
  domain: string;
  sourceId: string;
  path: string;
  startLine: number;
  endLine: number;
  quote: string;
}

export interface ReportFact {
  questionIndex: number | null;
  factIndex: number;
  quote: string;
  claim: string;
  verdict: string;
  severity: string;
  basis: string;
  reason: string;
  correction: string;
  errorStatus: string;
  methods: ReportFactMethod[];
  evidence: ReportEvidence[];
  derivation: string[];
}

export interface ProjectReport {
  projectId: string;
  versionId: string;
  buildId: string;
  manifestHash: string;
  sourceAccess: 'available' | 'unavailable' | 'unknown';
  facts: ReportFact[];
}

type Dict = Record<string, unknown>;
const dict = (value: unknown): Dict | null =>
  value && typeof value === 'object' && !Array.isArray(value) ? (value as Dict) : null;
const list = (value: unknown): unknown[] => (Array.isArray(value) ? value : []);
const text = (value: unknown) => (typeof value === 'string' ? value : '');
const id = (value: unknown): string =>
  typeof value === 'string' && /^\d+$/.test(value)
    ? value
    : typeof value === 'number' && Number.isSafeInteger(value) && value > 0
      ? String(value)
      : '';
const integer = (value: unknown) =>
  typeof value === 'number' && Number.isSafeInteger(value) ? value : null;
const parseOptimization = (value: unknown): Dict | null => {
  if (typeof value === 'string') {
    try {
      return dict(JSON.parse(value));
    } catch {
      return null;
    }
  }
  return dict(value);
};

export const extractProjectReport = (records: AnswerRecord[]): ProjectReport | null => {
  for (const answer of records) {
    const metadata = parseOptimization(answer.optimization01);
    const context = dict(metadata?.Context);
    if (!metadata || metadata.SchemaVersion !== 2 || !context) continue;
    const runs = list(context.Verification)
      .map(dict)
      .filter((item): item is Dict => Boolean(item));
    const projectRun = runs.find((run) => dict(run.Project));
    const project = dict(projectRun?.Project);
    if (!project) continue;

    const sourceAccess =
      projectRun?.ProjectSourceStatus === 'available'
        ? 'available'
        : projectRun?.ProjectSourceStatus === 'unavailable'
          ? 'unavailable'
          : 'unknown';
    const base = dict(context.Base);
    const questionByRun = new Map<number, number>();
    for (const raw of list(base?.questions ?? base?.Questions)) {
      const question = dict(raw);
      const assessment = dict(question?.assessment);
      const runId = integer(assessment?.run_id);
      const questionIndex = integer(question?.question_index);
      if (runId !== null && questionIndex !== null) questionByRun.set(runId, questionIndex);
    }
    const baseErrors = list(base?.errors ?? base?.Errors);
    const errorBySource = new Map<string, Dict>();
    for (const raw of baseErrors) {
      const error = dict(raw);
      const source = dict(error?.source);
      const runId = integer(source?.run_id);
      const factIndex = integer(source?.fact_index);
      if (error && runId !== null && factIndex !== null) {
        errorBySource.set(`${runId}:${factIndex}`, error);
      }
    }

    const facts: ReportFact[] = [];
    const representedErrorIDs = new Set<string>();
    for (const run of runs) {
      const runAccess =
        run.ProjectSourceStatus === 'available'
          ? 'available'
          : run.ProjectSourceStatus === 'unavailable'
            ? 'unavailable'
            : 'unknown';
      const runId = integer(run.RunID) ?? integer(run.run_id);
      for (const raw of list(run.Claims)) {
        const claim = dict(raw);
        if (!claim) continue;
        const factIndex = integer(claim.FactIndex) ?? integer(claim.fact_index) ?? 0;
        const error = runId === null ? undefined : errorBySource.get(`${runId}:${factIndex}`);
        const errorRecord = dict(error?.record);
        const original = dict(errorRecord?.original);
        const errorID = text(errorRecord?.id);
        if (errorID) representedErrorIDs.add(errorID);
        const trusted = runAccess === 'available' && sourceAccess === 'available';
        const methods = list(claim.MethodResultsV2)
          .map(dict)
          .filter(Boolean)
          .map((method) => ({
            method: text(method?.Method),
            domain: text(method?.Domain),
            relation: text(method?.Relation),
            coverage: text(method?.Coverage),
            reason: trusted ? text(method?.Reason) : '',
          }))
          .filter(
            (method) =>
              (method.domain !== 'private_project' && method.method !== 'code_rag') || trusted
          );
        const evidence = list(claim.Evidence)
          .map(dict)
          .filter(Boolean)
          .map((item) => ({
            citationId: text(item?.citation_id),
            domain: text(item?.evidence_domain),
            sourceId: text(item?.source_id),
            path: text(item?.path),
            startLine: integer(item?.start_line) ?? 0,
            endLine: integer(item?.end_line) ?? 0,
            quote: text(item?.quote),
          }))
          .filter(
            (item) =>
              item.domain !== 'private_project' ||
              (runAccess === 'available' && sourceAccess === 'available')
          );
        facts.push({
          questionIndex: runId === null ? null : questionByRun.get(runId) ?? null,
          factIndex,
          quote: text(claim.Quote ?? claim.quote),
          claim: text(claim.Claim ?? claim.claim),
          verdict: text(claim.Verdict ?? claim.verdict) || 'unknown',
          severity: text(claim.Severity ?? claim.severity),
          basis: trusted ? text(claim.Basis ?? claim.basis) : '',
          reason:
            trusted
              ? text(claim.Reason ?? claim.reason) || text(original?.reason)
              : '',
          correction: trusted
            ? text(claim.Correction ?? claim.correction) ||
              text(original?.correction)
            : '',
          errorStatus: text(errorRecord?.status),
          methods,
          evidence,
          derivation: trusted
            ? list(claim.Derivation).filter(
                (item): item is string => typeof item === 'string'
              )
            : [],
        });
      }
    }

    // Confirmed errors own an immutable lifecycle record in Base.Errors. Keep
    // them visible when their original claim is detached; never promote
    // Correct or Unknown into the error list.
    for (const raw of baseErrors) {
      const error = dict(raw);
      const errorRecord = dict(error?.record);
      const errorID = text(errorRecord?.id);
      if (!errorRecord || (errorID && representedErrorIDs.has(errorID))) continue;
      const original = dict(errorRecord?.original);
      const originalVerdict = text(original?.verdict);
      if (originalVerdict && originalVerdict !== 'incorrect') continue;
      const source = dict(error?.source);
      const runId = integer(source?.run_id);
      const factIndex =
        integer(source?.fact_index) ?? integer(errorRecord?.first_fact_index) ?? 0;
      const claimText = text(original?.claim) || text(original?.quote);
      if (!claimText) continue;
      facts.push({
        questionIndex:
          (runId !== null ? questionByRun.get(runId) : undefined) ??
          integer(errorRecord?.first_question),
        factIndex,
        quote: text(original?.quote),
        claim: claimText,
        verdict: originalVerdict || 'incorrect',
        severity: text(original?.severity),
        basis: '',
        reason: sourceAccess === 'available' ? text(original?.reason) : '',
        correction: sourceAccess === 'available' ? text(original?.correction) : '',
        errorStatus: text(errorRecord?.status),
        methods: [],
        evidence: [],
        derivation: [],
      });
    }

    const confirmedErrors = facts.filter((fact) => fact.verdict === 'incorrect');
    confirmedErrors.sort(
      (a, b) =>
        (a.questionIndex ?? Number.MAX_SAFE_INTEGER) -
          (b.questionIndex ?? Number.MAX_SAFE_INTEGER) ||
        a.factIndex - b.factIndex
    );
    return {
      projectId: id(project.project_id),
      versionId: id(project.version_id),
      buildId: text(project.snapshot_build_id),
      manifestHash: text(project.snapshot_manifest_hash),
      sourceAccess,
      facts: confirmedErrors,
    };
  }
  return null;
};

export const correctionStatusLabel = (status: string) => {
  if (status === 'detected') return '已发现，未获纠错机会';
  if (status === 'challenged') return '已发起纠错，待确认';
  if (status === 'resolved') return '已核验纠正';
  if (status === 'partial') return '仅部分纠正';
  if (status === 'unresolved') return '纠错后仍未解决';
  return status;
};

export const projectMethodLabel = (method: string) => {
  if (method === 'rule') return 'Public Rule';
  if (method === 'code_rag') return 'Private Code RAG';
  if (method === 'rag') return 'Public RAG';
  return method || '事实核验';
};

export const normalizeEvaluation = (
  reportId: number,
  raw: InterviewEvaluation
): InterviewEvaluation & { report_id: number; score: number } => {
  if (!raw || typeof raw.comment !== 'string' || !Array.isArray(raw.dimensions)) {
    throw new Error('评价响应不完整');
  }
  const dimensions: EvaluationDimension[] = raw.dimensions
    .filter((item) => item && typeof item.dimension_name === 'string')
    .map((item) => ({
      dimension_name: item.dimension_name,
      evaluation: typeof item.evaluation === 'string' ? item.evaluation : '',
      score: Math.max(0, Math.min(100, Number(item.score) || 0)),
    }));
  const providedScore =
    typeof raw.score === 'number' && Number.isFinite(raw.score)
      ? Math.max(0, Math.min(100, raw.score))
      : null;
  const average = dimensions.length
    ? dimensions.reduce((sum, item) => sum + item.score, 0) / dimensions.length
    : 0;
  return {
    ...raw,
    report_id: reportId,
    score: providedScore ?? Math.round(average),
    comment: raw.comment,
    dimensions,
  };
};

export const reportState = (record: InterviewRecord | null) => {
  if (!record) return { ready: false, label: '未找到面试记录' };
  const status = (record.status || '').toLowerCase();
  if (status === 'failed') return { ready: false, label: '本次面试未能正常完成' };
  if (status !== 'completed') return { ready: false, label: '面试尚未结束' };
  if (!record.report) return { ready: false, label: '报告正在生成' };
  return { ready: true, label: '报告已生成' };
};

