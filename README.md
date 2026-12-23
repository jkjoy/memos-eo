# memos-eo

在一个 [EdgeOne Makers](https://edgeone.ai/makers) 项目里运行 [Memos](https://github.com/usememos/memos)。保留原版的 Markdown 编辑器、时间线、标签、搜索和分享界面，用内置 PostgreSQL 保存笔记，用 Blob 保存附件。无需自建服务器。

[部署与故障排查](MAKERS.md) · [附件存储](blob-service/README.md) · [API 定义](proto/gen/openapi.yaml) · [数据库初始化](db/migrations/0001_memos.sql)

## 快速部署

推荐从 Git 仓库导入。Makers 负责构建和发布，不依赖 GitHub Actions。

1. **导入仓库。** 在 Makers 控制台授权访问 `jkjoy/memos-eo` 或自己的副本，选择 `main` 分支，项目根目录保持为仓库根目录。不要选 `web/`，否则只会部署前端。
2. **绑定数据库。** 在同一工作空间创建一个空的 PostgreSQL 库，绑定到该项目，变量前缀保持 `MY_PG`。如果导入时已经触发了第一次构建，绑定后重新部署。
3. **检查迁移。** [仓库配置](edgeone.json) 声明了自动迁移目录 `db/migrations`。在部署日志中确认迁移成功；如果未执行，在该库的 SQL 编辑器中完整运行一次 [初始化 SQL](db/migrations/0001_memos.sql)。
4. **创建管理员。** 保持站点访问保护，打开部署地址，注册第一个账号。确认注册权限和实例可见性后，再决定是否公开访问。

通常无需在控制台手填构建参数。如果之前设置过覆盖项，请对照下表：

| 设置 | 值 |
| --- | --- |
| 项目根目录 | 仓库根目录 |
| 安装命令 | 使用 [edgeone.json](edgeone.json) 的 `installCommand` |
| 构建命令 | `sh scripts/build-makers.sh` |
| 静态输出目录 | `server/frontend/dist` |

**使用 CLI 直传？** 直传包不执行仓库自动迁移。请先初始化数据库，再按[本地打包与直传说明](MAKERS.md#首次部署)发布整个 `build/makers` 目录。不要直接上传工作区或只上传静态文件。

## 数据放在哪里？

Makers 绑定后会注入 `MY_PG_URL`、`MY_PG_SECRET_KEY` 和 `MY_PG_PUBLISHABLE_KEY`。服务端通过 HTTPS Data API 访问数据库，无需再填 PostgreSQL 连接串。**不要把私钥写入前端变量、仓库或问题报告。**

笔记、账号和附件元数据保存在 PostgreSQL。附件内容由后台的存储选项决定：

| 后台选项 | 新附件保存位置 | 需要配置什么 |
| --- | --- | --- |
| 本地文件系统 | 同项目的 EdgeOne Blob | 推荐。首次使用自动创建，不写云函数临时磁盘，无需另建项目或填写密钥。 |
| 数据库 | PostgreSQL | 无额外配置，适合少量小附件。 |
| S3 兼容存储 | 自选的对象存储服务 | 填写 Endpoint、Region、Bucket 和访问凭据，按需启用 Path Style。 |

切换选项只影响新写入的文件，不搬迁历史附件。备份时同时保存数据库和外部存储对象。**已有原版 Memos 实例请勿直接绑定生产库**：托管模式使用独立的数据结构，不会自动导入上游数据库。

## 部署后验证

- 访问 `/healthz`，应返回 `200 Service ready.`。如果使用受保护的预设域名，请先在同一浏览器打开完整签名链接。
- 创建一条私密笔记，刷新后检查内容；退出登录后确认不能访问它。
- 在「本地文件系统」模式上传小图并重新打开原图。健康检查通过不代表 Blob 路由可用。若遇到 `503`，请检查 [Blob 和多域名配置](MAKERS.md#多个域名共用附件)。
- 仅缓存静态文件，不要把 `/api/*`、`/memos.api.*/*`、`/file/*` 或 `/objects/*` 重写到首页或做公共缓存。

## 兼容性与限制

本项目基于 [Memos 26.12.0-rc.2](https://github.com/usememos/memos/tree/fa8a258ed4f6c726e42f3622fb1daf1e2e7f24a9)，沿用该版本的 REST 和 Connect RPC。笔记接口为 `/api/memos`，不是旧版 `/api/v1/memos`。

- 适合个人和小团队。云函数冷启动时从 PostgreSQL 分页加载有效记录，使用内存 SQLite 执行原版查询。数据量越大，启动时间和内存占用越高。
- 并发写入出现 `409` 时请刷新后重试。遇到 `503` 时先检查写入结果，避免重复提交。
- 托管模式不提供 SSE 实时推送、流式响应或常驻语义索引任务。上传还受云函数请求体限制，不能按 Blob 的单对象上限估算。

## 开发与维护

前端位于 [web](web/)，Go 云函数入口位于 [cloud-functions](cloud-functions/index.go)，[数据库适配层](server/makerspg/)与 [Node.js Blob 服务](blob-service/src/)共同处理持久化。开发环境使用 Node.js 24、pnpm 11.0.1 和 Go 1.27.4。

本地开发、直连 PostgreSQL、集成测试及打包步骤见[构建与本地验证](MAKERS.md#构建与本地验证)。仓库构建脚本会移动文件，只用于 Makers 的临时构建环境，请勿直接在日常工作区运行。

## 许可证

本项目是 [Memos](https://github.com/usememos/memos) 的非官方移植版，遵循 [MIT 许可证](LICENSE)。感谢原项目及其贡献者。
