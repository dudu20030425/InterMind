# InterMind Stage 3 迁移与部署验收报告

验收日期：2026-12-21

验收结论：**独立部署已跑通；真实模型相关流程待授权后人工验收**

## 1. 结论摘要

已完成的交付：

- Opt78 冻结归档、后端二进制和完整清单核验通过。
- 迁移前 InterMind 源码、配置、脚本和 `.next` 已备份到工程外。
- InterMind 独立 Go 后端、MySQL `intermind` schema、Redis 26381、Milvus `opt123_intermind` 命名空间已创建并运行。
- 前端代理已切到 `http://127.0.0.1:28895`，现有 CareerHub 风格页面保留。
- 报告展示契约已同步：只展示确认错误，区分纠错状态，过滤 Correct/Unknown，隐藏源码不可用提示，保留权限检查和证据脱敏。
- 根目录一键启动、停止、状态脚本已通过实际启停验证。
- 真实 Edge 浏览器完成 18 项检查，未发现页面异常或关键请求失败。
- 旧前端 13023、旧后端 28894 未启动；共享 MySQL/Ollama/Milvus 未被 InterMind 停止脚本触碰。

待人工验收：

1. 配置真实、已授权的聊天模型并完成模型调用。
2. 上传真实 PDF 简历并等待解析完成；该流程依赖默认聊天模型。
3. 真实面试的启动、SSE 出题、回答提交、动态追问、结束、报告重新打开与真实错误报告展示；该流程依赖默认聊天模型。
4. 从 dudu2 实际建立 SSH 隧道；本机仅验证 FudanLab 回环入口。

## 2. 基线与备份

### Opt78 冻结基线

- ZIP SHA-256：`B6D44020D3F60CF626C1BAFF0634AD65453F87697FF39625840D6FC35D5845BE`
- 冻结后端 SHA-256：`1531B968FE62541F522660687429DC846B2E4987DFA292F0D8372AE175B0DA0C`
- `SHA256SUMS.txt`：1220 个条目全部通过，0 个缺失/不匹配。
- 工作结束后再次复核：上述两个哈希与 1220 项清单仍然一致。

冻结后端源文件共 795 个，均存在于 InterMind 后端。逐文件比较只有 5 个文件做了任务所需的最小修改：

- `main.go`
- `internal/config/config.go`
- `internal/config/config_test.go`
- `internal/repository/project/local_schema.go`
- `internal/service/user/impl/user_model_impl.go`

其余冻结源文件保持字节一致。

### InterMind 迁移前备份

- 路径：`D:\Liuhongyu\others\InterMind-backups\InterMind-pre-stage3-20261221-222945.zip`
- SHA-256：`1376DAB3790C70EDE891A67C94E86713976C8AEAF743C592CBD2BAB64CC03151`
- 大小：26,855,450 bytes
- ZIP 条目：593
- 排除项：`frontend/node_modules`、`.tmp`

## 3. 实际构建版本与哈希

完整机器可读记录见 `acceptance/stage3-build-manifest.json`。

| 项目 | 版本/标识 | SHA-256 |
| --- | --- | --- |
| Go | `go1.24.10 windows/amd64` | — |
| Node.js | `v24.14.1` | — |
| npm | `11.11.0` | — |
| Next.js | `16.5.3` | — |
| InterMind 后端 | `runtime/bin/intermind-backend.exe` | `D871626B575CA3F1A486315D8F2B33810454B5DD2FE898D38B6DF02BA76930DE` |
| Milvus 初始化工具 | `runtime/bin/intermind-milvus-provision.exe` | `F4919EB64A4405CA36C9E1958F09058D82232E9016610CD61A3C88A5ACA62507` |
| 向量存储探针 | `runtime/bin/intermind-storage-probe.exe` | `1BAE332D89A9F5B22ED263D2EB9C592A12D42665975F0F1AA55450A59F7A720C` |
| 前端 `BUILD_ID` | `IHh6Cldw76uNoFyDl_MjY` | 文件哈希 `63412915DBA0E55AFD058E98978E841A1BF1AACF189396808A8E98587F9F181E` |
| 前端代理清单 | `frontend/.next/routes-manifest.json` | `D0A8B515DDD0441CAE76F7F42FA1AECA17CB764259560843A29EBDC70F404477` |
| `frontend/package-lock.json` | npm lockfile | `7B67C56DD21CAD4A386DA99CB5A22F068769B371F473B601CC4247BFA295082D` |

前端生产构建的代理目标已从构建产物核验为：

```text
http://127.0.0.1:28895/api/:path*
```

## 4. 自动化验证

### 4.1 Go 定向回归与静态检查

通过：

- `go test ./internal/config ./internal/service/user/impl ./internal/infrastructure/privateindex ./api/router/project/... .`
- `go test -run '^TestIsLocalSchemaName$' ./internal/repository/project`
- `go test -timeout 120s -skip '^TestStage55FactV2CancellationDiscardsLateSuccess$' ./internal/repository/interviewpersistence`
- `go test ./cmd/intermindstorageprobe`（编译检查，无测试文件）
- `go vet ./internal/config ./internal/service/user/impl ./internal/repository/project ./internal/repository/interviewpersistence ./internal/infrastructure/privateindex ./api/router/project/... ./cmd/intermindstorageprobe .`
- `go build`：后端、Milvus 初始化工具、存储探针均成功。

保留的 Opt78 基线测试问题：

- `internal/repository/project` 全套测试中的解析器 fingerprint/固定基线断言失败，包括 `TestRealFiveFileDerivedKnowledge`、`TestIndexFiveFilesFixturePublication`、`TestIndexResourcePrivacyAndLifecycle/external-denied`、`TestRealFiveFileWorkerIntegration`、`TestRealFiveFileParsePersistence`、`TestStage27DirectoryFullIntegration`、`TestStage32VectorEndToEnd`、`TestStage33FixedQueriesAndLifecycle`、`TestStage34FixedHybridLifecycle`、`TestStage35FixedEvidenceLifecycle`、`TestStage43RealQuestionPlanEvidenceChainAndFallbacks`。相关实现和测试文件与 Opt78 冻结版一致，本轮没有为迎合旧断言修改解析、索引或检索语义。
- `TestStage55FactV2CancellationDiscardsLateSuccess` 在 `Start` 阶段调用不响应 context 的阻塞 verifier，形成测试自锁并在超时后中止。迁移代码未进入该测试路径；该用例从定向回归中显式跳过并在本报告披露。

### 4.2 前端

全部通过：

- `npm test`：4 个测试文件、13 个测试通过。
- `npm run typecheck`
- `npm run lint`
- `npm run build`

报告展示新增/更新测试覆盖：

- 仅保留 `verdict=incorrect` 的确认错误。
- 隐藏 Correct 与 Unknown。
- `Base.Errors` 中的确认错误生命周期记录仍可展示。
- 区分 `resolved`、`unresolved` 等纠错状态。
- 源码不可访问时隐藏源码证据、纠错与原因。

### 4.3 数据库迁移与 schema

`scripts/verify-intermind-schema.ps1` 最终输出：

- `SCHEMA_NAME=intermind`
- `REQUIRED_TABLES=24`
- `VERIFICATION_DETAIL_COLUMNS=8`
- `VERIFICATION_FOREIGN_KEYS=1`
- `DIALOGUE_UNIQUE_INDEX=report_id,question_index`

本次显式执行 1 个基础 init 和 6 个 up/stage 迁移；`20261123_bug01.sql` 已包含在 Opt78 `deploy/init.sql`，未重复执行；down 迁移未执行。

### 4.4 独立存储

- MySQL 应用账号 `opt123_intermind_app` 的 `SHOW GRANTS` 仅包含 `intermind.*`。
- 后端进程连接显示 `USER=opt123_intermind_app, DB=intermind`。
- Redis 26381：`PING=PONG`，`DBSIZE=0`，数据文件位于 `runtime/redis/data/`。
- Milvus 探针：数据库 `opt123_intermind`、集合 `private_code_intermind`、`loaded=true`、测试项目版本有 3 条向量、`anonymous_denied=true`。
- 向量证据：`acceptance/stage3-browser/vector-storage-probe.json`。

## 5. 真实浏览器验收

浏览器：Microsoft Edge，Headless，Playwright 驱动已安装浏览器。

入口：`http://127.0.0.1:13024/login`。

结果：`acceptance/stage3-browser/browser-acceptance.json`，状态 `passed-with-manual-pending`。

18 项通过检查：

- 登录页真实渲染。
- 注册账号并进入工作台。
- 模型设置页与模型表单字段可访问。
- 无默认模型时禁止上传简历，避免误用。
- 上传合成源码 ZIP，解析、嵌入、向量写入并等待版本 READY。
- 项目自动带入校招综合面试配置页。
- JD 输入契约可用。
- 无默认模型时“开始校招综合面试”按钮保持禁用。
- 清除浏览器登录凭证后可重新登录。
- 重新登录后项目与 READY 状态仍可读取。
- 无未处理页面异常、无关键网络请求失败。

控制台仅有 1 条 `favicon.ico` 404，不影响功能。

截图证据：

- `acceptance/stage3-browser/01-login.png`
- `acceptance/stage3-browser/02-model-dialog.png`
- `acceptance/stage3-browser/03-project-ready.png`
- `acceptance/stage3-browser/04-interview-blocked-no-model.png`

观察到的既有前端行为：

- 注册成功后最终进入 `/` 工作台。登录页原有代码同时尝试跳到 `/settings#models`，认证状态副作用存在导航竞态；本轮保留现有页面逻辑，模型设置页可从主导航正常进入。

## 6. 验收中发现并修复的迁移问题

1. `ExpandEnv` 只展开局部配置，未同步 `config.Global`，会让 JWT 中间件与 Opt1 预检继续持有 `${...}` 占位符。现已同步全局配置并增加测试。
2. 用户没有默认模型时，DAO 返回应用级 `NOT_FOUND`，服务层仅判断 `gorm.ErrRecordNotFound`，导致 `/api/user/model/check` 返回 500。现返回 200 + `configured=false`，配合前端无模型保护。
3. Opt78 生产预检只接受 `interview_opt123_local_*`。现已额外精确允许独立 schema `intermind`，不放宽为任意名称。
4. 启动脚本遗漏 `PWD` 指向后端目录，可能使上传落在工程根目录。现已固定 `PWD=backend`，并在启动前端前清除后端凭据环境变量。

## 7. 旧服务与冻结基线保护

- 13023、28894：最终状态为 DOWN，未启动旧面试吧服务。
- 旧 Redis 实验端口 26379/26380：DOWN；仅 InterMind 独立 Redis 26381 在监听。
- 停止 InterMind 后，共享 MySQL 23316、Ollama 21434、Milvus 29530 保持运行；共享依赖没有被停止脚本触碰。
- InterMind MySQL 账号没有旧业务 schema 权限，迁移配置和脚本没有旧库 DSN。
- 冻结 ZIP、后端二进制和 1220 项清单在完成后再次核验，全部保持原值。
- 未执行 GitHub 推送、Drive 上传、正式 Docs 写入、防火墙或公网端口修改。

## 8. 待人工验收清单

由于当前机器没有已授权的聊天模型，以下项目没有伪造成功：

- [ ] 在 `/settings#models` 配置真实 OpenAI 兼容或 Ollama 聊天模型并设为默认。
- [ ] 上传真实 PDF 简历并确认解析结果与默认简历。
- [ ] 输入 JD 后开始校招综合面试，确认 SSE `question` / `ready_for_answer` 事件。
- [ ] 提交回答，确认动态追问与路由。
- [ ] 结束面试，等待报告生成。
- [ ] 退出并重新打开报告，确认评分持久化。
- [ ] 构造已知事实错误，确认真实报告中只显示确认错误、已纠正/未纠正状态正确，且不显示 Correct、Unknown 或源码不可用提示。
- [ ] 在 dudu2 执行：

```powershell
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:23024:127.0.0.1:13024 fudan-lab
```

并在 dudu2 浏览器访问 `http://127.0.0.1:23024/login`。
