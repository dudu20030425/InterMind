# InterMind Stage 3 独立后端部署架构

## 1. 基线与来源

- Opt78 冻结目录：`D:\Liuhongyu\others\miashiba\frozen-opt78-20261221`
- Opt78 ZIP：`D:\Liuhongyu\others\miashiba\frozen-opt78-20261221.zip`
- ZIP SHA-256：`B6D44020D3F60CF626C1BAFF0634AD65453F87697FF39625840D6FC35D5845BE`
- 冻结后端 SHA-256：`1531B968FE62541F522660687429DC846B2E4987DFA292F0D8372AE175B0DA0C`
- 完整清单：`SHA256SUMS.txt` 共 1220 个条目，全部核验通过。
- 迁移前备份：`D:\Liuhongyu\others\InterMind-backups\InterMind-pre-stage3-20261221-222945.zip`
- 备份 SHA-256：`1376DAB3790C70EDE891A67C94E86713976C8AEAF743C592CBD2BAB64CC03151`
- 备份包含原 InterMind 源码、配置、文档、脚本和 `.next`；排除可重建的 `node_modules` 和 `.tmp`。

后端只从冻结副本复制。对冻结后端 795 个文件的逐文件哈希比较显示，仅以下 5 个既有文件做最小适配，其余文件与 Opt78 冻结版一致：

1. `main.go`：支持 `INTERMIND_CONFIG_PATH`。
2. `internal/config/config.go`：展开本地 `.env` 引用并同步全局配置。
3. `internal/config/config_test.go`：增加环境展开与全局同步测试。
4. `internal/repository/project/local_schema.go`：除既有隔离 schema 外精确允许 `intermind`。
5. `internal/service/user/impl/user_model_impl.go`：无默认模型时返回 `configured=false`，避免误报 500。

另新增：

- `internal/repository/project/local_schema_test.go`
- `internal/service/user/impl/user_model_check_test.go`
- `cmd/intermindstorageprobe/main.go`

Opt1/2/3 生产工厂、索引 worker、Agent、Fact、Router、预算和检索逻辑未重构。

## 2. 进程与端口

| 组件 | 监听 | 归属 | 启停策略 |
| --- | --- | --- | --- |
| InterMind 前端 | `127.0.0.1:13024` | InterMind | `start/stop-intermind.ps1` 管理 |
| InterMind Go 后端 | `127.0.0.1:28895` | InterMind | `start/stop-intermind.ps1` 管理 |
| InterMind Redis | `127.0.0.1:26381` | InterMind | 独立配置、数据、密码；由 InterMind 脚本管理 |
| 共享 MySQL | `127.0.0.1:23316` | 既有基础设施 | 只检查，不启停 |
| 共享 Ollama | `127.0.0.1:21434` | 既有基础设施 | 只检查，不启停 |
| 共享 Milvus | `[::1]:29530`（Windows WSL 回环转发） | 既有基础设施 | 只检查，不启停 |
| 旧前端 | `13023` | 旧面试吧 | 不触碰 |
| 旧后端 | `28894` | 旧面试吧 | 不触碰 |

`start-intermind.ps1` 的行为：

1. 校验 23316、21434、29530 已监听且为回环地址；缺失时失败，不启动共享基础设施。
2. 校验本地配置、`.env`、Redis 配置存在。
3. 缺少构建产物时调用 `scripts/build-intermind.ps1`。
4. 启动独立 Redis、后端、前端，记录 PID 与日志。
5. 确认后端 `/api/projects` 返回认证挑战而非 404/5xx，确认 `/login` 为 200、代理 API 可用。
6. 任一步失败时只回收本次启动的 InterMind 进程。

`stop-intermind.ps1` 只停止端口 13024、28895、26381 上经路径和命令行确认属于 InterMind 的进程。共享 MySQL、Ollama、Milvus、旧 Redis 与旧面试吧服务不会被停止。

## 3. 配置方式

### 3.1 源码内脱敏模板

- `config/config.template.yaml`
- `config/backend.env.template`
- `frontend/.env.example`

模板只包含端口、命名空间和 `${APP_ENV_VAR}` 引用，不含真实凭据。

### 3.2 本地运行配置

由 `scripts/initialize-intermind.ps1` 一次生成并限制 ACL：

- `backend/config.yaml`：数据库、Redis、JWT、Milvus 与索引参数。
- `backend/.env`：
  - `MIANSHI_OPT1_MODE=core`
  - `MIANSHI_OPT1_DB_SERVER_UUID`
  - `USER_MODEL_API_KEY_SECRET`
  - `OPT123_PRIVATE_MILVUS_PASSWORD`
  - `INTERMIND_DB_PASSWORD`
  - `INTERMIND_REDIS_PASSWORD`
  - `INTERMIND_JWT_SECRET`
- `runtime/redis/redis.conf`
- `runtime/secrets/intermind-secrets.json`
- `runtime/mysql/app.cnf`

这些文件被根 `.gitignore` 忽略。启动后端前脚本加载 `backend/.env`；启动前端前清除后端凭据环境变量，避免向后端之外的进程传播。

JWT、模型 API Key 加密密钥、MySQL 应用密码、Redis 密码和 Milvus 应用密码均由独立随机数生成，不复用面试吧配置。

### 3.3 前端代理

`frontend/.env.local`：

```dotenv
NEXT_PUBLIC_API_BASE_URL=/api
INTERNAL_API_URL=http://127.0.0.1:28895
```

生产构建 `.next/routes-manifest.json` 的代理目标已核验为 `http://127.0.0.1:28895/api/:path*`。

## 4. 存储隔离

| 数据域 | InterMind 位置 | 隔离方式 |
| --- | --- | --- |
| 业务数据库 | MySQL schema `intermind` | 独立用户 `opt123_intermind_app`，仅授权 `intermind.*` |
| 缓存与队列 | Redis `127.0.0.1:26381`、DB 0 | 独立进程、密码、配置与 `runtime/redis/data` |
| 向量数据 | Milvus DB `opt123_intermind` | 集合 `private_code_intermind`、用户 `opt123_intermind_rw`、角色 `intermind_private_role` |
| 上传文件 | `backend/uploads/` | 后端工作目录固定在 `InterMind/backend`，`PWD` 显式设置 |
| 日志 | `runtime/logs/` | 与旧部署分离 |
| PID | `runtime/pids/` | 只记录 InterMind 自有进程 |
| 配置与密钥 | `backend/.env`、`runtime/secrets/`、`runtime/mysql/` | 本地文件、ACL、`.gitignore` |
| 前端构建 | `frontend/.next/` | 由本工程重建 |
| 临时文件 | `InterMind/.tmp/`、系统临时构建缓存 | 不写入旧部署目录 |

初始化和验收未复制旧用户、简历、项目源码包、模型 API Key 或历史报告。

## 5. 构建与版本

构建工具：

- Go `go1.24.10 windows/amd64`
- Node.js `v24.14.1`
- npm `11.11.0`
- Next.js `16.5.3`

构建命令：

```powershell
.\scripts\build-intermind.ps1
```

产物：

- `runtime/bin/intermind-backend.exe`
- `runtime/bin/intermind-milvus-provision.exe`
- `runtime/bin/intermind-storage-probe.exe`
- `frontend/.next/`

最终哈希、前端 `BUILD_ID`、依赖锁文件哈希与源树哈希保存在 `acceptance/stage3-build-manifest.json`。

## 6. 入口与转发

FudanLab 本机：

```text
http://127.0.0.1:13024/login
```

dudu2：

```powershell
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:23024:127.0.0.1:13024 fudan-lab
```

然后访问 `http://127.0.0.1:23024/login`。本阶段未开放公网端口、未修改防火墙、SSH 服务或既有隧道配置。

## 7. 回退步骤

回退不需要也不应触碰 Opt78 冻结目录、旧数据库或旧服务。

### 7.1 停止 InterMind 独立服务

```powershell
Set-Location "D:\Liuhongyu\others\InterMind"
.\stop-intermind.ps1
```

该操作只停止 InterMind 的 13024/28895/26381。

### 7.2 恢复迁移前 InterMind

1. 将备份 ZIP 解压到独立恢复目录并核对 SHA-256。
2. 只在确认恢复内容后替换 `InterMind` 的源码、配置、脚本和 `.next`。
3. 备份中的 Stage 2 配置指向旧 API 地址；若要运行 Stage 2，需要由既有旧服务流程单独启动原 API，不应由 InterMind 启停脚本停止或重启旧服务。
4. 依赖可从 `frontend/package-lock.json` 使用 `npm ci` 恢复。

### 7.3 数据回退

- 默认保留 `intermind` schema、Redis 数据目录与 Milvus `opt123_intermind`，便于审计和人工迁移。
- 删除 schema、Redis 文件或 Milvus 数据库属于破坏性清理，必须另行取得明确授权。
- 回退 InterMind 前端/后端不会影响面试吧原业务库、原集合或冻结归档。

## 8. 安全约束

- 所有应用端口仅监听回环。
- 未修改 Clash、系统代理、默认路由、防火墙或 SSH 服务。
- 未执行 GitHub 推送、Drive 上传或正式 Google Docs 写入。
- 报告、模板和验收证据不包含真实密码、JWT 密钥、模型 API Key 或 OAuth 凭据。
