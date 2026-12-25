# InterMind 本地部署

## 前置条件

请先阅读根目录 README 的工具链要求。启动器使用宿主机 Go/Node/Python/Poppler，基础设施由 Docker Compose 管理。Go 后端的项目索引启动校验要求使用回环地址，因此应用进程保留在宿主机，不关闭既有隔离校验。

## 启动顺序

1. 在仓库根目录执行 `python scripts/local.py start`（Linux/macOS 可用 python3，Windows 可执行 start-intermind.ps1）。
2. 启动器在 `runtime/local/` 生成独立随机凭据、SQL 初始化文件、Milvus 配置；不会写入源码或覆盖其他项目。若检测到手工 backend/.env 或 backend/config.yaml，拒绝覆盖，建议从新的克隆启动。
3. Compose 启动 MySQL、Redis、Milvus、etcd、MinIO、Ollama。SQL 由 MySQL 初始化容器执行，启动器检查 24 个必要业务表和数据库身份。首次启动会下载镜像及 Embedding 模型。
4. 本地 Embedding 模型采用 nomic-embed-text:v1.5，记录实际 digest；后续启动若模型摘要变更，将拒绝复用原索引。
5. 编译 Go 服务和 Milvus 配置工具，创建专用向量库、集合和角色授权；执行 npm ci 与 Next.js 构建。
6. 检查前端登录页返回 200、后端以及同源代理未认证的项目 API 返回 401。终端显示 InterMind ready 后访问 http://127.0.0.1:13024/login。
7. 注册账号并在模型设置添加自己的聊天模型 API；检查上传简历/项目、JD、完成面试和报告。健康探测不能代替真实模型业务验收。

## 日志与常见问题

- **端口冲突**：本地端口13024/28895/23316/26381/29530/21434必须可用，请勿结束无关的应用。
- **Docker 不就绪、资源不足**：先启动 Docker，使用 docker compose version 检查插件；为 Milvus 分配足够内存与磁盘。
- **SQL 初始化失败**：检查 Compose 中 mysql 日志和迁移状态，不盲目删除持久化卷。空库和部分初始化库需要区别处理。
- **模型下载或向量服务失败**：检查 Docker 网络、Ollama 模型状态以及 Milvus 服务日志。Embedding 模型摘要必须与索引配置一致。
- **PDF 解析失败**：确认宿主机 pdftotext 可执行；扫描图片型 PDF 可能没有可提取文本。
- **应用启动失败**：检查 runtime/local/backend.log、frontend.log；模型 API 相关错误需要检查用户配置的 API Key、地址、模型名和配额。
- **安全**：应用端口仅供本机访问；不要分享运行时配置及日志中的用户数据。

## 结束和重启

按 Ctrl+C 结束启动器管理的前后端；执行 `python scripts/local.py stop` 停止该克隆的 Compose 服务。数据卷及 runtime/local 保留。重启再次执行 start。不要使用 down -v，除非你确实要销毁全部本地数据。

当前部署方式采用标准容器依赖和宿主机应用构建；不同系统、Docker 版本、模型供应方仍需实际验证，不承诺无条件兼容所有环境。
