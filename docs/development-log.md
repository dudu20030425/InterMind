# InterMind 开发与测试记录

> 说明：以下第 1 节及此前阶段记录保留 Stage 2 历史信息（当时 API 端口为 28894）。Stage 3 当前端口、独立存储、最终二进制哈希和待人工验收项以 [stage3-acceptance-report.md](stage3-acceptance-report.md) 为准。

## 1. 接口审计

审计日期：2026-12-21。

- 智能 API 服务：`127.0.0.1:28894`。
- 服务二进制 SHA-256：`3c266346ea56b7770c71cbd126cb8e7919c8f667861cb0cc334d75b39f0c6f34`。
- 登录、简历、项目、模型、面试与报告接口由 JWT 中间件保护。
- 实时面试使用 `POST /api/mianshi/stream/start` 原始 SSE 流。
- 历史列表使用 `/api/interview/records`。
- 项目层级与幂等字段为 `project_id`、`version_id`、`job_id`、`request_key`。

## 2. 工程搭建

在 `InterMind/frontend/` 建立独立工程：

- 独立 `package.json` 与 `package-lock.json`；
- 独立 Next 配置、TypeScript、Tailwind、ESLint 与 Vitest；
- 固定端口 `13024`；
- API 地址集中在 `INTERNAL_API_URL`；
- 浏览器统一使用相对路径 `/api`；
- 未复制服务端源码、密钥或环境凭据。

安全与兼容性：

- Next.js 升级到 `16.5.3`，关闭当前公开安全公告；
- React `18.2.0`、TypeScript `5.3.3`、Tailwind 3.x；
- Vitest 升级到 `5.1.2`；
- `npm audit` 与 `npm audit --omit=dev` 均为 0 个漏洞。

## 3. 功能实现

### 工作台

- 用户欢迎区、快速开始；
- 简历、项目、模型准备状态；
- 历史总数、已完成、平均分、最近时长；
- 最近记录与最近真实评估；
- 部分数据失败时保留其余可用内容并明确提示。

### 个人资料

- 简历 PDF 上传、默认设置、删除、列表与空状态；
- 项目 ZIP 新建、追加版本、幂等键、授权字段；
- 解析阶段、版本状态、失败代码与统计；
- 仅 READY 且索引成功的版本可进入面试；
- 解析中自动刷新，离开时取消请求。

### 模拟面试

- 简历、READY 项目版本、JD、岗位、公司、难度、默认模型；
- 与 API 枚举一致的“简单/中等/复杂”；
- 输入组合至少包含简历或项目；
- JD 8 KiB 字节限制；
- 启动前再次核验项目版本；
- 默认模型切换复用现有模型更新接口。

### 实时面试

- 原生 fetch SSE；
- `session_id/start/question/ready_for_answer/answer_received/heartbeat/error/complete`；
- 增量解析任意 chunk 边界；
- 题目去重、提交锁与 409 冲突处理；
- 等待评估、下一题、计时与进度；
- 结束二次确认和服务端收尾等待；
- 刷新或断流后禁止重复创建会话；
- 离开页面前提醒。

### 复盘与设置

- 历史分页、状态、时间、岗位、难度、评分；
- 综合评分、雷达/条形维度、逐题问答与评价；
- 从逐题字段聚合优势、不足与建议；
- 解析 `optimization01` 事实核验、纠错、证据与源码路径；
- 报告生成中每 5 秒轮询；
- 模型增删改、默认启用、密钥不回显；
- 账号资料、深浅色、退出；
- 公共知识库没有独立管理入口时明确展示能力边界。

## 4. 自动化验证

2026-12-21 执行结果：

- `npm install`：成功；依赖审计为 0 个漏洞。
- `npm run typecheck`：成功，0 个 TypeScript 错误。
- `npm run lint`：成功，0 个 ESLint warning/error。
- `npm test`：3 个测试文件、11 个测试全部通过。
  - SSE 跨 chunk、CRLF、多行 data、尾帧；
  - 面试输入组合、JD、版本 ID 和 READY 判定；
  - 报告评分归一化、项目事实、纠错和源码证据。
- `npm run build`：生产构建成功，9 个 App Router 路由完成构建。
- 构建提示：React 18 将在 Next.js 17 停止支持，当前仍由 Next.js 16 正式支持。

## 5. API 服务验证

- 一键脚本探测 `http://127.0.0.1:28894/api/user/model/check`，收到 401，确认 API 服务在线。
- InterMind `/api/user/model/check` 与 `/api/projects` 均返回 401，与 API 服务直连一致。
- 浏览器登录页使用测试邮箱提交，页面显示 API 服务真实返回“用户不存在”，确认登录代理链路有效。
- 浏览器验证覆盖桌面 1440×1000、移动端 390×844、登录/注册页签切换。
- API 服务始终只有一个实例。
- 一键启动脚本的首次启动、重复启动识别、停止和再次启动均已验证。
- InterMind 访问地址为 `http://127.0.0.1:13024/login`。

## 6. 未完成真实闭环的原因

- 环境未提供授权测试账号密码及可用模型 API Key。
- 未绕过 JWT，也未复制任何密钥。
- 未创建或修改用户、简历、项目、模型或历史面试记录。
- 登录后的工作台、个人资料、模拟面试、实时 SSE、结束和报告页面已完成类型检查、Lint、单测或生产构建，但未进行携带授权账号的完整浏览器闭环验收。
- 该阻塞归类为“缺少授权测试凭据”，不是已确认的前端故障。

## 7. 当前能力边界

- 公共知识库暂未开放独立管理入口；
- SSE 暂不支持按 `session_id` 重新附着同一流；
- 没有总体优势/不足独立字段；
- React 18 在 Next.js 16 中已有弃用提示，升级到 Next.js 17 前需规划 React 19 升级。

## 8. 目录边界

- 本次前端开发的全部写操作仅限于 `D:\Liuhongyu\others\InterMind`。
- API 服务运行二进制 SHA-256 保持
  `3c266346ea56b7770c71cbd126cb8e7919c8f667861cb0cc334d75b39f0c6f34`。
- InterMind 的默认配置指向实际在线的 `http://127.0.0.1:28894`。
