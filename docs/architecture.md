# InterMind 系统架构说明

## 1. 架构目标

- InterMind 提供独立的前端工程、配置、构建和运行端口。
- 前端通过 HTTP 与 SSE 调用可替换的智能 API 服务。
- 账号、模型、简历、项目、面试记录和报告由服务端统一管理。
- API 地址集中配置，后续迁移无需修改业务页面。

## 2. 运行拓扑

```text
                         ┌──────────────────────────┐
浏览器 ── 13024 ────────▶│ InterMind Next.js 前端    │
                         │ /api/:path* rewrite       │
                         └────────────┬─────────────┘
                                      │ server-side proxy
                                      ▼
                         ┌──────────────────────────┐
                         │ InterMind 后端 127.0.0.1:28895│
                         │ JWT + 面试 Agent + 数据层 │
                         └──────────────────────────┘
```

当前核实结果（2026-12-21）：

- API 服务：`http://127.0.0.1:28895`
- 二进制 SHA-256：`D871626B575CA3F1A486315D8F2B33810454B5DD2FE898D38B6DF02BA76930DE`
- InterMind：`http://127.0.0.1:13024`
- Stage 3 独立部署、存储与回退细节见 [stage3-deployment-architecture.md](stage3-deployment-architecture.md)。

## 3. 前端分层

```text
App Router pages
  ↓
Page components / business components
  ↓
src/lib/api/index.ts          按业务域封装且统一入口
  ↓
src/lib/api/client.ts         token、错误、响应包络、超时
  ↓
/api Next.js rewrite          同源代理，消除浏览器跨域
  ↓
INTERNAL_API_URL              智能 API 服务
```

纯逻辑独立放置：

- `lib/sse.ts`：增量 SSE 帧解析，支持跨 chunk、CRLF、多行 data。
- `lib/interview.ts`：输入组合、JD 字节限制、ZIP/PDF 校验和 READY 判断。
- `lib/report.ts`：真实报告结构与项目事实核验元数据解析。
- `lib/liveAttempt.ts`：面试启动意图的防重复状态机。
- `lib/format.ts`：时间、时长、状态与分值格式化。

## 4. API 代理与后端切换

`frontend/next.config.js` 只配置一个 rewrite：

```js
source: '/api/:path*'
destination: `${process.env.INTERNAL_API_URL}/api/:path*`
```

优点：

- 浏览器端始终只访问同源 `/api`，无 CORS 分歧。
- 文件上传使用原生 `FormData`，不手工设置 multipart boundary。
- SSE 是原生 HTTP 流，Next.js rewrite 不缓存响应体。
- 未来服务迁移只修改 `INTERNAL_API_URL`，业务页面不修改。

请求头保留 `Authorization: Bearer <token>`。InterMind 只使用标准 Authorization 头，避免 token 进入 URL 或日志。

## 5. 鉴权与会话

- 登录和注册调用 `/api/user/login`、`/api/user/register`。
- 登录响应中的 JWT 保存到 `localStorage['intermind_token']`。
- 页面刷新后通过 `/api/user/profile` 验证 token。
- 服务或代理返回 401 时，仅清除与当前请求匹配的 token。

## 6. 面试流状态机

```text
prepared
  │ 开始一次 POST /mianshi/stream/start
  ▼
connecting
  │ SSE session_id
  ▼
active ── question → ready_for_answer → submitAnswer ──┐
  ▲                                                     │
  └────────────── answer_received ← additional question ─┘
  │
  ├─ complete/error → ended/failed
  └─ 网络断开       → 保留 sessionId，禁止自动重建
```

关键约束：

- 每题问题和索引按题号去重。
- 答案输入只在 `ready_for_answer` 后开放。
- 提交时同时使用同步 ref 锁与服务端 409 冲突响应。
- 结束后调用 `/api/mianshi/interview/end`，服务完成收尾后才跳转复盘。
- 页面刷新时，如果状态为 `connecting` 或 `active`，不会重新调用 `/stream/start`，避免重复创建会话和重复触发模型。
- 离开页面时仅在活动会话存在期间触发浏览器离开提醒。

## 7. 简历与项目版本

简历：

- 上传字段为 `resume`，列表响应为 `resumes`。
- 页面展示真实 `resume.id`、文件大小、时间、默认状态。
- 当前最多保留 3 份简历。

项目：

- 上传字段为 `file`、`name`、`request_key`、`external_model_consent`。
- 数据层级为 `project_id → version_id → job_id`。
- `request_key` 在一次未变更的提交意图内保持不变，重试可复用幂等结果。
- 只有 `version_status=READY` 且 `job.status=SUCCEEDED` 的版本可选。
- 面试前再次读取版本详情，确认用户和版本仍然有效。
- 启动请求保留字符串形式的 `project_id` 与 `version_id`，避免大整数精度问题。

## 8. 报告与公开可见性

报告页面聚合三个真实接口：

- `GET /api/interview/records`：定位记录与状态。
- `GET /api/mianshi/evaluation`：综合评分、点评、维度。
- `GET /api/mianshi/answer-record`：逐题问答与评价。

`optimization01` 如包含 SchemaVersion 2 的项目事实核验数据，页面会解析事实、纠错、证据和源码路径。源码不可用时会隐藏私有项目证据与纠错内容，避免把不可信结果展示为确定结论。接口没有返回这些字段时页面明确显示缺失。

## 9. 视觉系统

- 背景：暖白/米白纸张色。
- 强调色：陶土橙。
- 辅助色：暖灰边框、低饱和鼠尾草绿。
- 中文：`Noto Serif SC` 优先及本地宋体回退。
- 英文与数字：`Times New Roman` 优先。
- 桌面使用固定左侧导航；移动端使用顶部品牌栏和底部导航。
- 深浅色通过 CSS 变量切换，偏好仅存当前浏览器。
- 实时面试页移除主导航，只保留品牌、进度、计时、结束按钮、问答与输入区。

## 10. 安全边界

- 不在仓库中保存真实密钥。
- 不读取或复制数据库、Redis、Milvus 凭据到 InterMind。
- 不记录 Authorization、API Key、密码或完整请求体。
- SSE、任务状态与报告都来自智能 API 服务。

