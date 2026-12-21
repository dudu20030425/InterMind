# InterMind

InterMind 是独立的校招综合智能面试系统。Stage 3 已将 Opt78 冻结后端迁移到本工程，保留 InterMind 自有的 CareerHub 风格前端，并以独立 MySQL schema、Redis 实例、Milvus 命名空间和本地存储运行。

## 当前架构

```text
浏览器
  │  http://127.0.0.1:13024
  ▼
InterMind Next.js 前端
  │  /api 服务端代理
  ▼
InterMind Go 后端  http://127.0.0.1:28895
  ├─ MySQL schema: intermind
  ├─ Redis: 127.0.0.1:26381
  ├─ Milvus: opt123_intermind / private_code_intermind
  └─ Ollama embedding: 127.0.0.1:21434
```

所有 InterMind 进程只监听回环地址。共享 MySQL 23316、Ollama 21434、Milvus 29530 由现有基础设施提供；一键脚本只检查它们，不启动、不重启、不停止。旧面试吧前端 13023、后端 28894 与本工程隔离。

## 端口与边界

| 组件 | 旧面试吧 | InterMind | 说明 |
| --- | ---: | ---: | --- |
| 前端 | 13023 | 13024 | Next.js 生产服务 |
| Go 后端 | 28894 | 28895 | Opt78 独立构建 |
| MySQL | 原业务 schema | `intermind` schema | 同机共享 MySQL 进程，业务表隔离 |
| Redis | 旧实例 | 26381 | InterMind 自有配置、密码与数据目录 |
| Milvus | 原数据库/集合 | `opt123_intermind` / `private_code_intermind` | 独立用户、角色与授权 |
| Ollama | 21434 | 21434 | 仅复用既有服务 |

## 目录

```text
InterMind/
├── backend/                     # 从 Opt78 冻结源码迁移的完整 Go 后端
├── config/
│   ├── config.template.yaml     # 脱敏后端配置模板
│   └── backend.env.template     # 脱敏本地环境变量模板
├── frontend/                    # InterMind 前端与生产构建
├── migrations/                  # Opt78 迁移 SQL
├── scripts/
│   ├── initialize-intermind.ps1 # 独立 schema/Redis/Milvus 初始化
│   ├── build-intermind.ps1      # 前后端与验证工具构建
│   ├── verify-intermind-schema.ps1
│   └── intermind-common.ps1
├── acceptance/                  # 真实浏览器验收证据
├── docs/                        # 架构、存储隔离与验收报告
├── start-intermind.ps1
├── stop-intermind.ps1
└── status-intermind.ps1
```

## 首次初始化

前置条件是共享基础设施已由现有方式运行，并且以下回环端口可达：

- MySQL `23316`
- Ollama `21434`
- Milvus `29530`（Windows 侧经 `::1` 转发）

在 InterMind 根目录执行：

```powershell
.\scripts\initialize-intermind.ps1
```

初始化脚本会：

1. 确认 `intermind` schema 尚不存在，避免覆盖已有数据。
2. 创建独立 MySQL 用户 `opt123_intermind_app`，仅授权 `intermind.*`。
3. 执行 Opt78 基础 schema 与六个必要 up/stage 迁移。
4. 创建独立 Redis 配置和随机密码，端口 26381。
5. 生成 InterMind 独立 JWT、模型密钥加密密钥、Redis/MySQL/Milvus 应用凭据。
6. 创建 Milvus 数据库 `opt123_intermind`、集合 `private_code_intermind`、用户和最小授权。
7. 验证 24 个必要表、`interview_verification_details` 结构、外键与对话幂等索引。

初始化只写 `InterMind/backend`、`InterMind/runtime` 和新建 `intermind` schema，不复制旧用户、简历、项目或模型密钥。

## 启停与状态

正常启动：

```powershell
.\start-intermind.ps1
```

脚本检查共享依赖后，启动 InterMind 自己的 Redis、Go 后端和 Next.js 前端。若后端或前端构建产物缺失，会先调用构建脚本；不会覆盖 28895、26381、13024 上的非 InterMind 进程。

停止：

```powershell
.\stop-intermind.ps1
```

只结束经进程路径/命令行确认属于 InterMind 的前端、后端和 Redis。共享 MySQL、Ollama、Milvus 与旧面试吧服务不会被停止。

状态：

```powershell
.\status-intermind.ps1
```

成功时返回 `INTERMIND_STATUS=READY`，并显示前后端、Redis、共享依赖、旧服务端口和 HTTP 探测结果。

本地入口：

```text
http://127.0.0.1:13024/login
```

从 dudu2 访问时使用：

```powershell
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:23024:127.0.0.1:13024 fudan-lab
```

随后打开 `http://127.0.0.1:23024/login`。

## 配置与凭据

脱敏模板位于 `config/`。运行时本地文件：

- `backend/config.yaml`：从模板生成，仅使用 `${INTERMIND_*}` 引用。
- `backend/.env`：独立密码、密钥与 MySQL server UUID。
- `runtime/redis/redis.conf`：独立 Redis 配置，受 ACL 限制。
- `runtime/secrets/intermind-secrets.json`：本地应用凭据，受 ACL 限制。
- `runtime/mysql/app.cnf`：仅可访问 `intermind` 的 MySQL 客户端配置，受 ACL 限制。

上述运行时文件已被 `.gitignore` 忽略，不应进入源码归档、截图或报告。模板和文档不含真实密码、JWT 密钥、模型 API Key 或 OAuth 凭据。

前端非敏感配置在 `frontend/.env.local`：

```dotenv
NEXT_PUBLIC_API_BASE_URL=/api
INTERNAL_API_URL=http://127.0.0.1:28895
```

## 构建与验证

后端与辅助工具：

```powershell
.\scripts\build-intermind.ps1
```

前端：

```powershell
Set-Location .\frontend
npm.cmd test
npm.cmd run typecheck
npm.cmd run lint
npm.cmd run build
```

schema 核验：

```powershell
.\scripts\verify-intermind-schema.ps1
```

Stage 3 的完整部署说明、存储清单、回退步骤和验收结果见：

- [部署架构与回退](docs/stage3-deployment-architecture.md)
- [独立存储清单](docs/stage3-storage-isolation.md)
- [Stage 3 验收报告](docs/stage3-acceptance-report.md)

当前真实浏览器验收已完成账号、模型表单、源码上传 READY、JD 输入与身份持久化；由于本机没有已授权的聊天模型，真实简历解析、SSE 出题、动态追问、结束与真实报告重开仍在验收报告中明确列为待人工验收。
