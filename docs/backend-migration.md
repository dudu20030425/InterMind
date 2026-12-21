# InterMind 独立服务迁移说明

> Stage 3 已完成 Opt78 后端迁移与独立部署：`backend/`、`migrations/`、脱敏模板、初始化/启停脚本和验收证据均已落入本工程。当前实际架构、端口、独立存储与回退步骤见 [stage3-deployment-architecture.md](stage3-deployment-architecture.md) 和 [stage3-acceptance-report.md](stage3-acceptance-report.md)。以下保留原始迁移规划说明，供审计参考。

## 1. 迁移前置条件

1. API 服务与接口兼容性验证完成。
2. API、JWT、数据模型、SSE 事件和报告契约冻结。
3. 用户明确授权复制最终稳定后端。
4. 明确正式数据库迁移或独立实例方案；不得在迁移脚本中默认修改现有库。

## 2. 目录规划

未来可形成：

```text
InterMind/
├── frontend/
├── backend/        # Stage 3 才创建
├── docs/
├── start-intermind.ps1
└── README.md
```

后端复制应包含稳定源码、Go module 文件、必要的构建脚本和许可证；不应包含：

- `.env` 中的真实凭据；
- 本地数据库 DSN；
- Redis/Milvus 密码；
- JWT Secret；
- 模型 API Key；
- 运行日志、缓存、二进制转储；
- 大型原始数据或无关中间文件。

## 3. 前端无需修改的部分

浏览器仍访问：

```text
NEXT_PUBLIC_API_BASE_URL=/api
```

业务页面仍调用相同相对路径。迁移时只修改：

```dotenv
INTERNAL_API_URL=http://127.0.0.1:<新后端端口>
```

然后重启 InterMind 前端进程。无需修改页面、API service、SSE parser 或类型定义。

## 4. 后端接入步骤

1. 在 `InterMind/backend/` 放入经授权的稳定后端。
2. 从新环境注入后端配置，不复制旧项目密钥。
3. 确定数据库策略：继续连接获授权的既有库，或另行建设独立库；数据库迁移必须是单独且经批准的阶段。
4. 启动后端并核对 `/api/user/login`、`/api/projects` 等路由的未授权响应为 401。
5. 检查 CORS 不是同源代理的唯一依赖条件；InterMind 经 Next.js 代理访问后端。
6. 验证 SSE 保持 `text/event-stream`，关闭上游代理缓存与响应缓冲。
7. 使用授权测试账号核对登录、模型、简历、项目、历史记录与报告数据一致性。

## 5. 生产反向代理注意

如果未来不使用 Next.js 内置 rewrite，而由 Nginx/Caddy 代理：

- 保留 `/api/*` 前缀；
- 透传 `Authorization`、`Content-Type`、`Accept`；
- 上传请求体上限至少覆盖后端项目上传限制；
- SSE 响应设置 `Cache-Control: no-cache, no-transform`、`X-Accel-Buffering: no`；
- 清理 `Connection` 等 hop-by-hop 头；
- 不压缩或缓存 SSE；
- 为长流设置足够 read timeout。

## 6. 迁移验收

- 登录、注册、资料更新；
- 简历上传/列表/默认/删除；
- 项目 ZIP 新建与追加版本；
- `project_id/version_id/job_id` 状态展示；
- 模型列表、启用和报告；
- 校招 SSE 首题、答案提交、下一题、结束；
- 历史列表、异步报告、逐题评价、事实证据；
- InterMind 不修改历史记录，测试只创建新会话。

## 7. 回退

将 `INTERNAL_API_URL` 恢复到原 API 服务地址并重启 InterMind 前端即可。由于前端只依赖兼容契约，回退不需要重写或回滚前端源码。

