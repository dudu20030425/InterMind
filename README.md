# InterMind

InterMind 是面向求职准备的智能模拟面试系统。候选人可配置自己的语言模型，上传简历、项目源码及目标岗位 JD，由系统生成面试问题，在连续问答中动态追问、核验事实并输出可复盘的评估报告。

## 功能

- **个性化面试**：结合岗位 JD、简历和项目源码规划考察主题。
- **动态问答**：通过 SSE 流式交互，根据回答的质量和已确认的事实问题决定深入、澄清、纠错或切换主题。
- **项目源码 RAG**：ZIP 上传、解析、版本管理、语义分块、Embedding、关键词/符号/向量检索融合及源码引用校验。
- **双评估机制**：Quality 评估回答质量，Fact 核验可验证的事实；未知结论不作为确认错误。
- **面试复盘**：综合评分、逐题评价、确认错误及其纠正情况、历史记录。
- **用户与模型管理**：账号隔离，支持用户配置兼容的聊天模型 API，模型凭据加密保存。

## 技术架构

| 层次 | 技术 |
| --- | --- |
| Web | Next.js、React、TypeScript、Tailwind CSS |
| API | Go、Hertz、JWT、SSE |
| 智能体 | Eino ADK、结构化输出、动态工作流 |
| 持久化 | MySQL、Redis |
| 私有源码检索 | Milvus、Ollama（本地 Embedding）、混合检索 |

```text
Browser → Next.js (13024) → /api proxy → Hertz (28895)
                                          ├─ Eino / 用户配置的聊天模型
                                          ├─ MySQL / Redis
                                          └─ 项目索引 → Ollama / Milvus
```

## 本地部署

本项目可以从独立克隆部署，无需其他项目目录、既有数据库或私人服务器。首次安装仍需下载标准依赖和容器镜像；完成真实 AI 面试需自行配置可用的聊天模型。

### 1. 安装环境

- Git、Python 3.9+、Go 1.24.10+（使用 Go 模块声明的工具链）、Node.js 22/24 LTS 及 npm。
- Docker Engine + Docker Compose v2（支持 `up --wait`）；Windows/macOS 可使用 Docker Desktop。
- Poppler 的 `pdftotext` 命令加入 PATH，用于 PDF 文本提取（Linux 可安装 `poppler-utils`）。
- 建议至少为 Docker 分配 8 GB 内存，另为 Go、Next.js 和本地 Embedding 留出可用内存及磁盘。默认端口见下表，需未被其他服务占用。

### 2. 克隆并启动

```bash
git clone https://github.com/dudu20030425/InterMind.git
cd InterMind
python scripts/local.py start
```

在 Linux/macOS 上若 Python 命令为 `python3`，请替换上述命令。Windows PowerShell 也可执行：

```powershell
.\start-intermind.ps1
```

启动器会生成本地随机凭据，借助 Docker Compose 创建独立 MySQL、Redis、Milvus（含 etcd、MinIO）和 Ollama，初始化数据库及迁移，拉取本地 Embedding 模型并绑定实际模型摘要、初始化私有向量集合，构建并启动前后端。第一次执行可能较慢，请保留终端。服务就绪后访问 **http://127.0.0.1:13024/login**。

在页面注册账号后，前往模型设置，添加并设为默认的聊天模型（填写模型 ID、Base URL、API Key）。本仓库不附带任何真实 API Key 或模型服务账户。

### 3. 状态与停止

```bash
python scripts/local.py status
# 在启动终端按 Ctrl+C 停止前后端，再执行：
python scripts/local.py stop
```

停止命令不删除数据库、向量、模型或上传数据。再次执行 start 会复用本次克隆生成的凭据与容器数据。不同工作目录使用不同 Compose 项目名；固定端口不能同时被多个实例占用。

| 服务 | 本地主机端口 |
| --- | ---: |
| Next.js | 13024 |
| Go API | 28895 |
| MySQL | 23316 |
| Redis | 26381 |
| Milvus | 29530 |
| Ollama | 21434 |

端口仅绑定回环地址，etcd、MinIO 不对宿主机发布端口。不要直接将本地开发实例暴露到公网。

## 仓库结构

```text
InterMind/
├── backend/        # Go HTTP API、Agent、领域模型、持久化、检索与索引
├── frontend/       # Next.js Web 应用
├── config/         # 无真实凭据的配置模板
├── migrations/     # 业务数据库迁移
├── scripts/local.py # 跨平台本地启动器
├── compose.yaml   # 独立基础设施
└── docs/           # 架构、API、部署与数据边界
```

- [本地部署与故障排查](docs/deployment.md)
- [系统架构](docs/architecture.md)
- [API 接口](docs/api-integration.md)
- [本地数据与安全边界](docs/storage.md)

## 开发构建

```bash
cd backend
go build .
cd ../frontend
npm ci
npm run typecheck
npm run build
```

以上是构建检查，不代表真实模型及所有面试场景已经通过端到端验收。部署说明明确区分了服务启动检查与真实模型业务验证。

## 许可证与来源

见 [NOTICE](NOTICE.md)。本仓库公开源码，但未声明统一的开源许可证；第三方依赖遵循各自许可证。使用和再分发前请核实相关权利。
