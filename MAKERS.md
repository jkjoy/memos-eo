# memos-eo · EdgeOne Makers 内置 PostgreSQL

基于 [usememos/memos 26.12.0-rc.2](https://github.com/usememos/memos/tree/fa8a258ed4f6c726e42f3622fb1daf1e2e7f24a9)，复用原版 React、Go 服务、REST 和 Connect。默认部署只需要一个 Makers 项目和一个内置 PostgreSQL 数据库，无需外部数据库、原生 DSN 或常驻服务器。适合个人和小团队，先阅读下方容量限制。

## 首次部署

1. 在 Makers 同一工作空间创建或选择 Go 云函数项目和一个**独立空 PostgreSQL 库**，在数据库「项目绑定」中选择该项目，使用默认前缀 `MY_PG`。绑定后重新部署才生效。预览和生产不要共用数据库。不要把私钥发给他人或放进前端、Git、Vite 环境变量。
2. Git 仓库部署时选择仓库根目录，使用 `edgeone.json` 中的安装和构建命令，静态目录为 `server/frontend/dist`。如果控制台覆盖了构建命令，请改为 `sh scripts/build-makers.sh`。本地直传时使用打包好的 `build/makers` 作为独立项目根目录（静态目录 `public`，含 `cloud-functions`、`db/migrations` 和 `edgeone.json`）。两种方式都需要 Go 1.27.4 或可下载该工具链的构建环境。不要上传 `.eo-test`、个人环境文件或本地二进制。
3. 直传项目请先在目标数据库的 SQL 编辑器以所有者身份执行一次整个 [0001_memos.sql](db/migrations/0001_memos.sql)。不要对浏览器角色开放表和函数。仅仓库构建使用 `integrations.postgres.migrations`；CLI 直传只上传 `.edgeone`，保留该配置会报 `Migration directory not found: db/migrations`。
4. 在 `build/makers` 目录确认关联项目。PowerShell 先设置 `$env:GOFLAGS='-ldflags=-s'` 缩小函数包，再执行 `edgeone makers deploy -e production --skip-ai-gateway-sync --json`。新项目首次必须部署生产版，之后才支持 `-e preview`。**在访问保护下完成首次注册**，第一个用户会成为管理员。检查注册策略与公开访问权限后再开放。验证首页、深链、`GET /healthz`、登录、附件、笔记和重复刷新。CLI 拉取的 `.env` 含密钥，勿分享或提交。
5. 不要全局重写到首页。仅缓存静态资源，API、RPC、附件、会话和健康检查都应绕过 CDN 缓存。建议在网关按客户端 IP 限流。

## 环境变量

| 变量 | 说明 |
| --- | --- |
| `MY_PG_URL` | 绑定自动注入的 HTTPS Data API 地址，非 `postgres://`。 |
| `MY_PG_SECRET_KEY` | 自动注入的 `sk_` 服务端私钥。只从 Go 服务端访问 Data API，不向前端传递。 |
| `MY_PG_PUBLISHABLE_KEY` | 平台同时注入，Memos 不用它访问私有数据。检测到任一绑定变量即优先使用托管模式；缺失 URL 或私钥会拒绝启动。 |
| `MEMOS_INSTANCE_URL` | 可选，指定一个站点主地址，例如 `https://notes.example.com`。同项目 Blob 自动识别 EdgeOne 传入的访问域名，多个域名无需填列表。首次初始化时设置此值可能默认公开实例，请确认访问策略。 |
| `MEMOS_BLOB_ENDPOINT`、`MEMOS_BLOB_TOKEN` | 同项目模式请留空。仅兼容有既存数据的独立附件服务，成对设置会优先使用旧服务。 |
| `MEMOS_DSN` 或 `DATABASE_URL` | 仅完全没有 `MY_PG_*` 绑定时用于保留的原生 PostgreSQL 直连模式（前者优先，建议 TLS verify-full）。该模式启动时执行上游原生迁移，不使用托管库表结构。 |

## 后台存储选择

- **本地文件系统**：在 Makers 托管模式中映射到 [同项目 EdgeOne Blob](blob-service/README.md)。内置域名和已绑定的自定义域名自动识别，SDK 首次使用即创建存储，不需要另建项目、填写桶名或配置 Blob 密钥。文件按内容摘要寻址，不使用磁盘路径模板。明确选择本地但 Blob 不可用时上传会报错，不会写临时盘或静默占用数据库。
- **数据库**：始终把新附件保存在 PostgreSQL，即使已经配置 Blob。未配置 Blob 且没有保存过存储设置时默认使用数据库。
- **S3 兼容**：使用独立 S3 驱动，配置 Endpoint、Region、Bucket、Access Key ID、Secret Access Key，必要时开启 Path Style。服务端必须能访问该 Endpoint。切换默认选项不会自动迁移历史附件；保留原存储凭据以读取旧文件。

### 多个域名共用附件

把两个域名绑定到同一个 Makers 项目和环境，确保两边的 HTTPS 都已生效，且 `/objects/*` 均由该项目的 Node 云函数处理。部署此版本后，新增域名无需修改环境变量。可分别登录两个域名，从其中一个上传小图，在另一个查看原图和缩略图。

Go 服务从每次请求的 `eo-pages-host` 识别当前域名。访问自定义域名上的 Blob 前，服务会先用随机值验证 Node 函数能否返回同一数据库绑定密钥生成的签名。没有该请求头时，只接受内置域名或与 `MEMOS_INSTANCE_URL` 匹配的 HTTPS 域名。

如果原图和缩略图都返回 503，检查云函数日志、域名绑定、`eo-pages-host` 和 `/objects/*` 路由。确认该路径没有被重定向、缓存或访问保护页拦截。普通 `/healthz` 成功只说明数据库可用。同一实例内，附件读写临时失败且没有未提交的数据更改时可保留上传会话。冷启动或切换实例后仍可能需要重新上传。

需要验证线上 Blob 时，在受信终端安全注入当前环境的 `MY_PG_SECRET_KEY`，将 `EO_BLOB_TEST_URL` 设为要验证的站点 HTTPS 地址，分别对每个域名运行 `node scripts/check-makers-blob.mjs`。脚本会触发一次固定小对象的写入和读取，最后一项应返回 204。

## 持久化和兼容性

- [官方 Data API](https://edgeone.ai/zh/document/229468891484319744) 不提供 PostgreSQL TCP 直连。Go 按官方 SDK 请求格式调用 `/rest/v1/rpc/memos_pull` 和 `memos_commit`。数据按业务记录存入 PostgreSQL 的 `public.memos_records`（`kind`、`rid`、`body` JSONB、版本），不是 SQLite 文件快照。`memos_head` 保存版本及自增计数。启用 RLS，仅授权 `service_role`。只有固定 RPC，没有接受任意 SQL 的接口。请勿直接修改表内容。
- 为保留原版过滤器、会话和事务逻辑，云函数在内存用 SQLite 建立可丢弃的查询副本，不依赖本地文件持久化。冷启动分页读取全部有效记录，热实例每次请求同步增量，单实例按顺序处理动态请求。写入在返回成功和 Cookie 之前检查版本并原子提交。并发冲突返回 409，刷新后重试；网关失败可返回 503，先检查数据是否已写入，避免重复提交。Webhooks、邮件、Blob 和数据库之间不具备跨服务事务。后台异步修改不保证被持久化。
- **容量边界**：冷启动时间和内存随有效记录总量增长。Blob 仅保存文件字节，访问仍通过 Memos ACL。相同内容可共用对象；删除记录不会自动清理孤立 Blob。切换模式不自动搬迁旧数据。备份时保存两张表以及所有引用的对象。原版 PostgreSQL 库不能直接当作这个模式的数据库；切换前请先导出并验证迁移。
- REST 路径沿用此版 `/api/users`、`/api/auth/signin`、`/api/memos`、`/api/attachments`，不是旧 `/api/v1/*`。见 [OpenAPI](proto/gen/openapi.yaml)。保留 `/memos.api.*/*`。托管模式采用缓冲响应，`/api/sse` 返回 204，不支持实时推送、流式响应和常驻语义索引/回填。分块上传跨实例状态、大文件和高并发写入仍有限制。云函数平台限制以实际环境为准，注意 6 MB 请求体限制与 base64 额外开销。

## 构建与本地验证

仓库构建脚本 [build-makers.sh](scripts/build-makers.sh) 仅用于 Makers 的临时检出目录（`/dev/shm/repo/` 下）或一次性导出的无 Git 源码副本。它会在前端编译后把根 `go.mod` 和原始 `cloud-functions` 移入构建目录，让 CLI 单独编译打包好的云函数，避免把 pnpm 目录链接和 `server/` 源码当作运行时资源复制。构建命令可能收不到 `EO_PAGES_CI`，脚本会直接检查目录并拒绝在上述临时路径之外的 Git 工作区运行。请保留原始源码，在本地按下方步骤打包。

仓库构建在 CLI 编译云函数前，先用两个并行任务编译 Go 服务依赖，每个 Go 进程的软内存上限为 1700 MiB。CLI 可复用同一构建机的编译缓存，减少多个大型 SDK 同时编译导致的内存峰值。该限制只在预编译时生效，不影响线上服务。

本地使用 Node 24、pnpm 11.0.1、Go 1.27.4。从项目根目录开始：

```sh
cd web
pnpm install --frozen-lockfile --registry=https://registry.npmjs.org
pnpm release
cd ..
node scripts/package-makers.mjs
cd cloud-functions
go run .
```

脚本不覆盖现有 `build/makers`，再次生成前先移开旧产物并保留项目关联。`go run .` 需要在当前终端安全设置上述绑定变量或原生连接串，不会自动读取 `.env.local`。Windows 可直接运行 `build/memos-eo.exe`。监听 `:9000`，访问 `http://127.0.0.1:9000`。

- 在根目录：`go test ./server/makerspg ./server ./store ./server/frontend ./internal/profile` 和 `npm --prefix blob-service test`。
- 在 `cloud-functions` 运行 `go test -count=1 -v .`。指定 `EO_TEST_POSTGRES_URL` 为**隔离测试集群** URL（需 CREATEDB，自动创建/清理临时数据库）。`EO_TEST_WEB=1` 验证正式前端脚本。默认测试直连；`EO_TEST_MAKERS=1` 用本地 TLS 接口模拟 PostgREST 并执行真实迁移/RPC，需要预建 `anon`、`authenticated`、`service_role`（BYPASSRLS）角色，测试用户需能切换角色。加 `EO_TEST_BLOB=1` 测试 Blob 路径。不要在生产集群上运行。
- 在 `build/makers/cloud-functions` 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -mod=readonly -o ../../makers-linux index.go`。本地测试不等于云端验收，实际路由、密钥注入、RPC 授权和包大小还需线上预览验证。

官方参考：[数据库绑定](https://edgeone.ai/zh/document/229469614103220224) · [权限与安全](https://edgeone.ai/zh/document/229469318240161792) · [自动迁移示例](https://github.com/TencentEdgeOne/makers-pg-example)。
