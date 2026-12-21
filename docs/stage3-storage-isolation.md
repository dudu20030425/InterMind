# InterMind Stage 3 独立存储清单

## 1. 隔离原则

InterMind 与旧面试吧共享的是只读运行基础设施，不共享业务数据、配置或写权限。InterMind 的 MySQL 应用账号只能看到并访问 `intermind` schema；旧业务库、旧 Redis、旧 Milvus 数据库/集合和冻结归档不在其授权范围内。

本次迁移未复制：

- 旧用户表或账号
- 简历原文或上传文件
- 源码项目包、索引 build 或向量
- 模型 API Key 或加密密文
- 历史面试、对话、评价或报告

## 2. 存储清单

| 数据域 | 位置/名称 | 隔离控制 | 核验结果 |
| --- | --- | --- | --- |
| MySQL schema | `intermind` | 独立用户 `opt123_intermind_app` | `SHOW GRANTS` 仅显示 `USAGE ON *.*` 与 `ALL PRIVILEGES ON intermind.*` |
| MySQL 基础表 | 9 张基础业务表 | 新建 schema 后执行 `deploy/init.sql` | 存在 |
| Opt1 状态表 | 4 张状态表 + `interview_verification_details` | 显式 up/stage 迁移 | 全部存在；验证明细 8 列、1 个外键 |
| Opt2 项目表 | 7 张项目/索引表 | 显式 up 迁移 | 全部存在 |
| Opt2 计划/题库 | 3 张规划表 | 显式 up 迁移 | 全部存在 |
| 对话幂等索引 | `uq_dialogue_question` | 唯一索引 | 列顺序为 `report_id,question_index` |
| Redis | `127.0.0.1:26381`，DB 0 | 独立进程、密码、配置 | `PING=PONG`，`DBSIZE=0` |
| Redis 持久化 | `runtime/redis/data/` | 独立目录 | 已生成 AOF 文件 |
| Milvus 数据库 | `opt123_intermind` | 独立数据库名 | 创建成功 |
| Milvus 集合 | `private_code_intermind` | 固定 schema、HNSW/COSINE | 已创建并加载 |
| Milvus 用户/角色 | `opt123_intermind_rw` / `intermind_private_role` | 集合级最小授权、禁止匿名访问 | 匿名查询被拒绝 |
| 上传目录 | `backend/uploads/` | `PWD` 在启动时固定为 `InterMind/backend` | 尚未上传真实简历，无旧数据 |
| 日志 | `runtime/logs/` | InterMind 独立路径 | 后端、前端、Redis、schema/向量验证日志分离 |
| PID | `runtime/pids/` | 只写入 InterMind PID | 与旧部署分离 |
| 本地密钥/配置 | `backend/.env`、`runtime/secrets/`、`runtime/mysql/` | `.gitignore` 与 ACL | 未进入文档、模板或验收截图 |
| 前端构建 | `frontend/.next/` | 本工程独立重建 | 代理目标为 `127.0.0.1:28895` |

## 3. 数据库迁移清单

已执行：

1. `backend/deploy/init.sql`（移除原 `interview_agent` 的 create/use，写入 `intermind`）
2. `20261128_optimization01_state_v1.up.sql`
3. `optimization01_stage58_verification.sql`
4. `optimization02_project_v1.up.sql`
5. `optimization02_project_topics_v1.up.sql`
6. `optimization02_interview_plans_v1.up.sql`
7. `optimization02_question_bases_v1.up.sql`

有意不重复执行 `20261123_bug01.sql`，因为 Opt78 的 `deploy/init.sql` 已包含该迁移中的 `question_index`、唯一索引和 `topic_id/parent_id` 定义。`*.down.sql` 不在新建 schema 上执行。

schema 核验输出：

- `SCHEMA_NAME=intermind`
- `REQUIRED_TABLES=24`
- `VERIFICATION_DETAIL_COLUMNS=8`
- `VERIFICATION_FOREIGN_KEYS=1`
- `DIALOGUE_UNIQUE_INDEX=report_id,question_index`

## 4. 隔离环境实测数据

真实浏览器验收在 `intermind` 中创建了合成测试数据：

| 表 | 行数 |
| --- | ---: |
| `user` | 3 |
| `user_model` | 0 |
| `opt2_projects` | 2 |
| `opt2_project_versions` | 2 |
| `opt2_import_jobs` | 2 |
| `opt2_chunks` | 6 |
| `interview_record` | 0 |

前两次记录来自浏览器脚本迭代中的失败运行；最终通过记录为 1 个账号和 1 个 READY 项目。它们仅存在于 `intermind`，没有理由做跨库清理。

最终浏览器验收项目：

- 用户：`stage3e2emxxeb2cs`（合成邮箱）
- `project_id=2`
- `version_id=2`
- 版本状态：`READY`
- 索引任务：`SUCCEEDED`
- `external_model_consent=1`

## 5. 向量存储实测

使用 `runtime/bin/intermind-storage-probe.exe` 以 InterMind Milvus 应用凭据连接 `opt123_intermind`，结果保存在 `acceptance/stage3-browser/vector-storage-probe.json`：

- 数据库：`opt123_intermind`
- 集合：`private_code_intermind`
- 加载状态：`loaded=true`
- 范围：`owner_id=8`、`project_id=2`、`project_version_id=2`
- 向量行数：3
- 匿名访问：`anonymous_denied=true`

该探针只接受 InterMind 本地配置与本地应用凭据，不连接旧项目命名空间。

## 6. 进程与旧环境核对

最终状态检查中：

- 26381：InterMind Redis，`127.0.0.1`
- 28895：InterMind 后端，`127.0.0.1`
- 13024：InterMind 前端，`127.0.0.1`
- 13023：旧面试吧前端，DOWN
- 28894：旧面试吧后端，DOWN
- 26379/26380：旧 Redis 实验端口，DOWN

共享 MySQL 23316、Ollama 21434、Milvus 29530 只被 InterMind 使用；停止 InterMind 时不会停止这些进程。冻结目录在全部工作完成后将再次按 `SHA256SUMS.txt` 复核，结果写入验收报告。
