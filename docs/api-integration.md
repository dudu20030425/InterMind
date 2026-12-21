# InterMind API 复用清单

## 1. 审计结论

InterMind 的接口契约以当前实际运行的 InterMind 后端为准。Stage 3 服务实际监听 `127.0.0.1:28895`，部署路径和密钥由本地运行环境管理，不进入前端仓库或文档。

统一响应包络：

```json
{
  "code": 200,
  "message": "Success",
  "data": {}
}
```

InterMind 的 `unwrapEnvelope` 与旧前端兼容：成功时返回 `data`；如果 `data` 是仅含一个 `data` 字段的包装对象，则再解包一次。除登录、注册外，所有接口都要求 `Authorization: Bearer <JWT>`。

## 2. 复用表

| 功能名称 | 方法与路径 | 主要请求参数 | 响应结构（解包后） | 鉴权 | 实现依据 | InterMind 页面 | 复用方式 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 普通账号登录 | `POST /api/user/login` | JSON：`email`、`password` | `{token, user}` | 否 | `backend/api/handler/interview/user_service.go`；`frontend/src/app/login/page.tsx` | `/login` | 原接口直接复用 |
| 普通账号注册 | `POST /api/user/register` | JSON：`username`、`email`、`password` | `{token, user}` | 否 | 同上 | `/login` 注册页签 | 原接口直接复用 |
| 用户资料读取 | `GET /api/user/profile` | 无 | `UserProfile` | JWT | 同上；`frontend/src/app/user/center/page.tsx` | 全局鉴权、`/settings` | 用于启动校验与账号页 |
| 用户资料更新 | `PUT /api/user/profile` | JSON：`username?`、`email?` | `UserProfile` | JWT | 同上 | `/settings` | 原接口直接复用 |
| 简历列表 | `GET /api/resume/list` | 可选 `page`、`page_size` | `{resumes[], total, page, page_size}` | JWT | `backend/api/handler/interview/interviews_service.go`；`frontend/src/app/user/center/page.tsx` | `/`、`/profile`、`/interview/new` | 原接口直接复用 |
| 简历上传 | `POST /api/resume/upload` | multipart：`resume`（PDF） | `{resume_id, message}` | JWT | 同上 | `/profile` | 原表单字段直接复用 |
| 简历详情 | `GET /api/resume/:resume_id` | path `resume_id` | `{resume}` | JWT | 同上 | `/profile`（当前列表已含同等信息，API 封装保留） | 契约保留 |
| 设为默认简历 | `POST /api/resume/set-default` | JSON：`resume_id` | `{message}` | JWT | 同上 | `/profile` | 原接口直接复用 |
| 删除简历 | `DELETE /api/resume/:resume_id` | path `resume_id` | `{message}` | JWT | 同上 | `/profile` | 原接口直接复用 |
| 项目列表 | `GET /api/projects` | 无 | `{projects[]}` | JWT | `backend/api/handler/project/projects_service.go`；`frontend/src/app/user/projects/page.tsx` | `/profile`、`/`、`/interview/new` | 原接口直接复用 |
| 新建项目并上传 ZIP | `POST /api/projects` | multipart：`file`、`name`、`request_key`、`external_model_consent` | `SubmissionResultDTO`，含四类 ID/状态 | JWT | `backend/api/handler/project/upload.go`；`ProjectUploadModal.tsx` | `/profile#projects` | 保留幂等键与同意字段 |
| 项目版本列表 | `GET /api/projects/:id/versions` | path `project_id` | `{versions[]}` | JWT | `backend/api/router/project/api.go`；`frontend/src/app/user/projects/[id]/page.tsx` | `/profile`、`/interview/new` | 原接口直接复用 |
| 项目版本详情 | `GET /api/projects/:id/versions/:vid` | path `project_id`、`version_id` | `{project_id, version, job, stats?}` | JWT | 同上 | `/profile`、`/interview/new` | 用于 READY 与索引成功复核 |
| 上传项目新版本 | `POST /api/projects/:id/versions` | multipart：`file`、`request_key`、`external_model_consent` | `SubmissionResultDTO` | JWT | `ProjectUploadModal.tsx`；`backend/api/handler/project/upload.go` | `/profile#projects` | 原接口直接复用 |
| 检查默认模型 | `GET /api/user/model/check` | 无 | `{configured}` | JWT | `backend/api/handler/interview/user_service.go` | `/`、`/profile`、`/interview/new` | 控制上传与面试入口 |
| 模型列表 | `GET /api/user/model/list` | `page`、`size` 等 | `{list[], total, page, size}` | JWT | 同上；`frontend/src/app/user/models/page.tsx` | `/settings#models`、`/interview/new` | 不返回密钥，仅返回 `has_secret/secret_hint` |
| 模型详情 | `GET /api/user/model/details/:id` | path `id` | `UserModelDetail` | JWT | 同上 | `/settings`、`/interview/new` | 更新前读取非敏感配置 |
| 创建模型 | `POST /api/user/create/model` | `name`、`model_key`、`protocol`、`base_url`、`api_key`、`provider_name` 等 | `{state}` | JWT | 同上 | `/settings#models` | 密钥只提交给后端，不持久化到前端 |
| 更新/启用模型 | `PUT /api/user/model/update/:id` | 模型非敏感字段、可选 `api_key`、`is_default` 等 | `{}` | JWT | 同上 | `/settings#models`、`/interview/new` | 原接口直接复用 |
| 删除模型 | `DELETE /api/user/model/delete/:id` | path `id` | `{}` | JWT | 同上 | `/settings#models` | 二次确认后复用 |
| 启动校招 SSE 面试 | `POST /api/mianshi/stream/start` | JSON：`type`、`domain`、`difficulty`、`company_name`、`position_name`、`job_description`、可选 `resume_id`、`project_id`、`version_id` | `text/event-stream`，原始流 | JWT | `backend/api/handler/interview/mianshi_service.go`；`frontend/src/app/interview/campus/start/page.tsx` | `/interview/session/live` | 原生 fetch + 增量 SSE 解析 |
| 提交答案 | `POST /api/mianshi/answer/submit` | JSON：`session_id`、`answer`、`metadata.question_index`（字符串） | `{status, message?, session_id?, question_index?, is_last_question?}` | JWT | 同上 | `/interview/session/live` | 同步锁 + 服务端 409 冲突保护 |
| 结束面试 | `POST /api/mianshi/interview/end` | JSON：`session_id`、`reason` | `{status, message?, duration?, end_time?, total_questions?, answered_questions?}` | JWT | 同上 | `/interview/session/live` | 等待后端收尾后跳转复盘 |
| 会话信息 | `GET /api/mianshi/session/info` | query `session_id` | `{session, current_question_index?, answered_count?, total_count?, elapsed_time?}` | JWT | 同上 | API 封装保留 | 当前 SSE 不允许重新附着，因此仅作后续恢复扩展点 |
| 面试记录列表 | `GET /api/interview/records` | query：`page`、`page_size` | `{records[], total, page, page_size}` | JWT | `backend/api/handler/interview/interviews_service.go`；`frontend/src/app/user/interviews/page.tsx` | `/`、`/interviews`、`/interviews/[id]` | 唯一历史列表来源；不调用空实现 `/mianshi/records` |
| 综合评估 | `GET /api/mianshi/evaluation` | query `report_id` | `{comment, dimensions[], 可选 report_id/score}` | JWT | `backend/api/handler/interview/report_handlers.go` | `/`、`/interviews/[id]` | 仅展示真实返回，兼容有/无总分 |
| 逐题答题记录 | `GET /api/mianshi/answer-record` | query `report_id` | `{records[]}`；每题含 message/comment，可选 `optimization01` | JWT | 同上 | `/interviews/[id]` | 逐题评价；解析真实事实核验元数据 |

## 3. 校招输入组合

InterMind 不自行重排输入优先级，只做与现有前端一致的前置校验并原样传递：

- 仅简历；
- 仅源码项目；
- 简历 + 源码项目；
- 简历 + JD；
- 源码项目 + JD；
- 简历 + 源码项目 + JD。

简历和源码项目至少具备一项。JD 可选，UTF-8 大小不超过 8192 bytes。后端仍负责最终业务校验和资料优先级决策。

## 4. SSE 事件契约

后端帧格式：

```text
event: question
id: <可选 UUID>
data: {"type":"question","index":1,"total":20,"data":{"question_text":"..."}}

```

InterMind 处理的事件：

- `session_id`：记录 `session_id`、`record_id`、`start_time`，将本地面试意图置为 `active`。
- `start`：确认面试循环已开始。
- `question` / `follow_up_question`：展示问题并按题号去重。
- `ready_for_answer`：开放答案输入。
- `answer_received`：显示评估与下一题等待状态。
- `heartbeat`：静默保活，不展示。
- `complete` / `end`：结束页面状态，开放报告入口。
- `error`：保留记录 ID 并展示异常，不伪造结果。

代理不添加响应缓存，不启用转换压缩缓冲。用户主动取消会 abort `fetch`；正常结束只由后端 end 接口确认。

## 5. 当前未复用或暂缺能力

- `POST /api/prediction/start`、`/api/prediction/list` 等简历押题接口：InterMind 按要求移除该入口。
- 社招、专项面试和微信登录：后端仍保留，InterMind 前端不提供入口。
- `/api/mianshi/records`：当前 Handler 返回空对象，不能作为历史列表来源。
- 公共知识库独立管理接口：当前路由未提供，InterMind 仅显示真实能力边界。
- 会话流重新附着接口：当前没有按 `session_id` 重新连接同一 SSE 的已注册路由；前端安全地禁止自动重建。
- 总体能力维度之外的独立“错误记忆管理”或“总体优势/不足”接口：当前报告页不虚构，逐题字段则按实际返回展示。

## 6. 版本与幂等要点

- `project_id`、`version_id` 在 TypeScript 中使用字符串，发给后端也保持字符串。
- 只有版本 `READY` 且导入任务 `SUCCEEDED` 才能进入面试。
- `request_key` 在未变更的上传意图中复用，文件、名称或同意项变化时生成新键。
- `question_index` 按 IDL 约定放在 `metadata` 中，并转换为字符串。
- 报告接口未返回的字段保持空缺，不使用旧前端页面中的静态示例。

