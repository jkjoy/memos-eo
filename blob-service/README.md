# memos-eo 同项目 Blob

默认只部署一个项目。在 Memos 后台选择「本地文件系统」，Node 云函数将通过 `@edgeone/pages-blob` 强一致模式访问 `memos-attachments`。首次使用由平台自动创建。保留原始 `/file/attachments/*` 文件权限校验和 Go 业务服务。`/objects/*` 只接收服务端短时签名的请求，不是公开图床，必须禁用 CDN 缓存。集成模式不支持直接删除；备份时保留 Blob 和 PostgreSQL 数据。

项目打包时包含 `cloud-functions/objects/[key].js` 与 `blob-service/src`，自动安装 SDK。Go 和 Node 使用绑定提供的服务端私钥派生签名密钥，不传输私钥。内置域名和多个已绑定的自定义域名都支持自动识别，无需为 Blob 设置 `MEMOS_INSTANCE_URL`。Go 通过 `eo-pages-host` 获取当前域名，访问自定义域名时会先向 `/objects/{随机值}` 发送签名 POST，验证同项目 Node 函数的响应，再发送文件或请求对象。各域名都需要允许该路由的 POST、PUT、GET。本地只运行 Go 不会自动启动 Node 运行时。

## 旧式独立附件服务（新部署无需操作）

这是独立的 EdgeOne Makers **Node.js 云函数项目**，不是前端直传接口。Memos 主项目仍然用 Go 处理用户权限、附件元数据和数据库事务。这个项目只收发原始字节，不需要 PostgreSQL 凭据，也不识别 Memos 的用户令牌。

### 兼容旧部署的配置

1. 在受信环境生成专用随机令牌，例如在本地终端运行 `node -e "console.log(require('node:crypto').randomBytes(32).toString('hex'))"`。令牌允许 32–128 位英文字母、数字、`_` 和 `-`。勿复用 Makers API Token、数据库密钥或用户令牌。不要把令牌提交至仓库、放进浏览器或发到聊天中。
2. 在 Makers 中新建**独立项目**，根目录选 `blob-service`，使用 Node.js 20 或更高版本。保留 `cloud-functions` 与 `public` 同级，执行 `npm ci --ignore-scripts`，无需前端构建，静态输出目录为 `public`。在该项目的服务端环境变量配置 `MEMOS_BLOB_TOKEN`，然后部署。官方 [@edgeone/pages-blob](https://www.npmjs.com/package/@edgeone/pages-blob) 使用该项目的运行时身份访问 `memos-attachments`，每次通过 `consistency: "strong"` 获取 Store。
3. 在 **Go 主项目**设置相同的 `MEMOS_BLOB_TOKEN`，以及 `MEMOS_BLOB_ENDPOINT=https://blob.example.com`（替换成上一步的真实 HTTPS 域名，不带路径、查询参数或凭据），重新部署。勿把 Node 函数合并到 Go 项目的 `cloud-functions` 中。未使用此可选服务时不要设置这两个变量。
4. 确认主项目可直达该 HTTPS 地址，网关保留 `Authorization`，对 `/objects/*` 禁用缓存、重定向和静态页面回退。可在网关加频率限制。两个项目的预览和生产环境应分别使用独立服务和令牌。修改令牌时需同步更新两端；令牌可读写删除整个命名空间，只能交给受信的服务端。

## 协议和边界

- `GET`、`PUT`、`DELETE /objects/{key}` 均要求 `Authorization: Bearer <令牌>`。`key` 是文件原始字节的 SHA-256 小写十六进制摘要，恰好 64 位。摘要只做内容寻址和完整性检查，不替代鉴权。
- PUT 发送 `application/octet-stream` 字节，成功返回 204；GET 返回 200 和二进制正文，不存在返回 404（Go 对应 `fs.ErrNotExist`）；DELETE 成功返回 204。双方限制单对象 6 MiB，如果平台请求或响应上限更小，以更小者为准。Go 超时 30 秒、拒绝重定向，并校验下载摘要。
- 未配置或令牌格式异常时返回 503，认证失败返回 401，超限返回 413，上传摘要不符返回 422。SDK 异常和已损坏的读取结果返回 502，不暴露底层错误。
- 相同内容共享一个键；删除附件记录不等于可以立刻删除 Blob。Go 调用方需在确保没有引用且避免与并发上传冲突的前提下调用 `remove`，或采用延迟回收。Blob 与 PostgreSQL 不共享事务。切换服务不会自动迁移旧数据，请先备份和验证读取。

## 纯本地验证

在本目录执行 `npm ci --ignore-scripts` 和 `npm test`。测试使用模拟 Store，不登录、不访问云端。回到上级项目目录运行：

```sh
go test -mod=readonly -v ./server/makerspg
```

Go 测试仅使用本地临时 TLS 服务。实际上线还需在隔离的 Makers 测试项目中验证强一致读写与 CDN 规则。
