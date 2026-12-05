# 闰姐的沙发衣橱 · Go 后端

生产 API 为 `https://springda.top:18443/api`，服务器项目目录为 `/app/deploy/runjie-sofa-interface`。上传和更新见 [WinSCP 部署速查](docs/ubuntu-24.04-deploy.md)。

为宣传型微信小程序提供公开案例/布料、店铺资料、微信身份识别、客户需求、管理员回复及私密咨询图片访问。当前小程序突出电话联系，需求留言是辅助入口，不展示报价、排期或制作进度。

## 当前需求与回复

客户通过 POST /api/orders 留下需求，在 GET /api/orders 及 GET /api/orders/{id} 查看本人提交和回复。管理员使用现有需求详情操作接口追加文字回复：

```http
POST /api/admin/orders/{id}/action
Authorization: Bearer 管理员业务凭证
X-Admin-Token: 工作台解锁凭证
Content-Type: application/json

{"action":"reply","version":1,"message":"收到您的需求了，方便的话我们电话聊聊喜欢的颜色。"}
```

回复去除首尾空白后为 1–500 字；返回更新后的需求，包含 replies 数组（id、text、createdAt），version 递增。必须提交最新版本，冲突返回 409；管理员撤权立即生效。客户只能查看本人需求，其他客户访问返回 404，内部备注不会出现在客户接口。

回复写入现有 rj_orders 的 JSONB，不需要手工增加数据库列、清空数据或补建表。未包含 replies 的旧记录按暂无回复展示。既有报价和制作相关数据、接口保留兼容，当前客户端不展示入口，也不会因回复改变制作状态。

客户可通过 `POST /api/orders/{id}/action` 的 `supplement` 操作更正电话和追加本人上传的咨询照片。管理员可用 `follow_up` 标记 `contacted` 或 `waiting_customer`，传空状态可清除。客户实际更新资料后，工作台显示「客户已补资料」。跟进标记只对管理员可见。新增的咨询和店铺资料字段存入现有 JSONB。

本次改动后重启 Go 服务并重新编译小程序。其他设备的新回复通过客户下拉或重新打开详情获取，没有后台推送。

## 案例点赞、收藏和评论

公开案例详情通过 `GET /api/cases/{id}/community` 返回点赞、收藏、评论统计及分页评论。点赞和收藏使用 `PUT /api/cases/{id}/reaction`，请求包含 `kind`（`like` 或 `favorite`）和明确的 `active` 状态，重复提交保持同一状态。本人收藏通过 `GET /api/favorites` 分页读取，已下架或删除的案例自动隐藏。

评论通过 `POST /api/cases/{id}/comments` 提交，包含 `text`、`parentId`（可空）和 `requestKey`。同一账号重复发送同一编号只生成一条评论。公开返回使用访客代号，不包含用户编号、OpenID 或请求编号。本人可删除自己的评论，管理员删除他人评论须使用工作台解锁凭证。评论按页返回，每次最多 50 条，前端每页显示 10 条。

生产环境使用现有微信配置调用官方文本检查，通过后才保存评论；检查失败保留前端草稿。开发环境使用本地测试数据直接验证流程，自动测试用模拟的微信接口覆盖通过、拒绝与服务不可用。真实微信接口权限及真机体验需部署后验证。

本次升级新增互动表，按 Ubuntu 手册的「点赞、收藏和评论升级」先执行 `db-init` 再重建 API，随后发布小程序。

## 列表分页接口

新小程序在案例、布料和需求列表上使用 `paged=1`，接口返回 `items` 和 `hasMore`。省略该参数仍返回原有数组。服务端先应用搜索和筛选，再按 `limit` 和 `offset` 返回结果。案例列表可用 `facets=1` 获取所有公开案例的风格选项，工作台首页通过 `GET /api/admin/orders?view=pending-count` 获取待跟进数量。此次更新沿用现有表和索引，先更新并重启 Go 后端，再发布小程序。

## 开发调试

需要 Go 1.25 或更新版本。首次使用：

```powershell
Copy-Item .env.example .env
# 编辑 .env，填写 PGHOST、PGPASSWORD、OSS_ACCESS_KEY_ID 和 OSS_ACCESS_KEY_SECRET
go run ./cmd/server
```

服务默认地址 `http://127.0.0.1:18081`，健康检查 `/healthz`。已有 `.env` 时不要覆盖，直接编辑现有文件。

使用 GoLand 时，请在本地把 `.cache` 和 `data` 标记为 Excluded。这能避免 IDE 将 `.cache/gomod` 内的依赖识别成需要同步的项目模块。依赖缓存只读是 Go 的正常机制，无需修改其 `go.sum` 权限。更新排除配置后，重新打开项目或重新同步 Go Modules。

如果出现 `bind: Only one usage of each socket address`，说明当前端口已有进程监听。先停止之前运行的同一服务，再执行 `go run ./cmd/server`。需要更换本地端口时，同时调整 `.env` 中的 `LISTEN_ADDR`、`PUBLIC_BASE_URL` 和小程序 `config.ts` 的 `apiBase`。

开发配置使用远程 PostgreSQL，图片上传到上海地域的私有 OSS Bucket。仅当 `DATABASE_URL` 和 `PGHOST` 均为空时，development 模式才使用内存数据，重启后清空；已配置的数据库连接失败时会报错退出。**生产模式强制要求 PostgreSQL、真实微信配置、OSS、HTTPS 地址和图片签名密钥。**

### 使用服务器上的 pg-debug 实例调试

建立 SSH 隧道后，本地 `.env` 使用下面的连接参数。将 `PGPASSWORD` 填为调试数据库账号的密码。

```dotenv
DATABASE_URL=
PGHOST=127.0.0.1
PGPORT=15432
PGDATABASE=debug_db
PGUSER=debug_user
PGPASSWORD=
PGSSLMODE=disable
```

`DATABASE_URL` 的优先级高于这些参数，使用此配置时保持为空；GoLand 或终端里如果已有同名环境变量，其优先级也高于 `.env`。密码可以直接填写，程序会自动进行 URL 编码，无需手动转义 `@`、`:`、`/` 等字符。

调试库端口仅绑定服务器回环地址 `127.0.0.1:15432`，关闭安全组中的公网数据库端口。通过 SSH 隧道连接后，本地将 `PGHOST` 填为 `127.0.0.1`，`PGPORT` 填为隧道的本地端口。`PGSSLMODE=disable` 只用于已由 SSH 隧道保护的连接或本机私有网络。

保持 SSH 隧道运行，在后端项目根目录执行 `go run ./cmd/server`。GoLand 运行时也将工作目录设为后端项目根目录。开发模式启动时自动连接数据库并创建业务表。

需要临时恢复内存调试时，将 `.env` 中的 `PGHOST` 和 `DATABASE_URL` 都清空。

### 使用云 PostgreSQL 调试

编辑 `.env` 的 `DATABASE_URL`，例如：

```dotenv
DATABASE_URL=postgres://数据库用户:URL编码后的密码@数据库域名:5432/数据库名?sslmode=require
```

也可以不填写 URL，改用 `PGHOST`、`PGPORT`、`PGDATABASE`、`PGUSER`、`PGPASSWORD`、`PGSSLMODE` 独立环境变量，程序自动正确编码密码。云数据库安全组须允许开发机访问；TLS 配置以实际云数据库要求为准。

启动时自动创建 `rj_` 前缀的业务表；不会导入虚构案例、布料、客户和订单。请先创建空业务数据库，并为首次初始化提供必要建表权限。

## 微信与本地身份

真实流程：小程序 `wx.login` → Go 校验 code → OpenID 关联内部用户 → 签发随机业务会话凭证。UnionID 可为空；不会下发 AppSecret 或微信 session_key。会话令牌在数据库中仅保存 SHA-256 摘要。

`.env.example` 的本地调试模式启用了 `ALLOW_DEV_LOGIN=true`，使用 `X-Dev-Key` 调用开发接口。预留：

- `dev-customer` 是小程序默认调试身份，输入密码即可解锁工作台。
- `dev-sister` 可配合 `DEV_ADMIN_OPENIDS` 模拟已绑定管理员的账号。

这些身份仅用于本地模拟，不是真实微信用户。生产环境拒绝启用开发登录，Compose 会明确关闭它；体验版和正式版前端均使用真实微信登录。

## 正式设置姐姐为管理员

1. 配置微信 `WECHAT_APP_ID` 和 `WECHAT_APP_SECRET`。
2. 姐姐用自己的微信进入小程序“我的”，复制用户编号。
3. 维护者在后端目录执行：

```powershell
go run ./cmd/admin -user u_实际用户编号 -role admin
```

Docker 部署时，在维护者的服务器终端执行：

```sh
cd /app/deploy/runjie-sofa-interface
docker compose --env-file .env.production exec -T db psql -X -U runjie -d runjie -v ON_ERROR_STOP=1 -v user_id='u_0ca2b2c2238d361503b7602d26c7c809' -v role='admin' <<'SQL'
UPDATE rj_users SET role = :'role' WHERE id = :'user_id';
SQL
```

执行成功会显示 `UPDATE 1`。撤销时将 `-v role='admin'` 改为 `-v role='customer'`。后端每次管理请求都读取当前角色，既有令牌不会保留已撤销权限。

### 工作台密码与轮播配置

开发环境的初始密码为 `88888888`，可在后端 `.env` 中用 `ADMIN_PASSWORD` 覆盖。生产环境的 `ADMIN_PASSWORD` 至少需要 8 个字符。修改后重新创建 API 容器，旧解锁凭证随即失效。

小程序使用业务凭证调用 `POST /api/admin/session`，请求体为 `{"password":"设置的密码"}`。真实微信会话需要管理员角色。开发环境开启 `ALLOW_DEV_LOGIN` 后，开发登录签发的会话凭密码即可解锁。解锁凭证绑定当前账号，2 小时后过期，可通过 `POST /api/admin/session/lock` 提前锁定。密码尝试按账号限频。工作台接口和宣传图片上传同时校验业务凭证与 `X-Admin-Token`。

轮播列表单独保存在 PostgreSQL 的 `rj_home_carousel` 中，上限为 8 张。清空列表后，首页自动取最多 4 个案例的封面。轮播可使用已发布案例的封面，也可上传图片并关联案例。案例下架或删除后，首页会移除对应链接。

## 图片存储

本地 `.env` 已启用 `STORAGE_DRIVER=oss`，相当于 Java 项目的 `OSS_ENABLED=true`，并配置为：

```dotenv
STORAGE_DRIVER=oss
OSS_REGION=cn-shanghai
OSS_BUCKET=dev-nest
OSS_ENDPOINT=https://oss-cn-shanghai.aliyuncs.com
OSS_ACCESS_KEY_ID=
OSS_ACCESS_KEY_SECRET=
```

自行填写 `OSS_ACCESS_KEY_ID`、`OSS_ACCESS_KEY_SECRET` 后重启后端；留空时启动会报 `OSS configuration is incomplete`。这些凭据仅由后端读取。使用阿里云官方 OSS Go SDK v2，Bucket 应设为私有，并给服务端凭据分配所需对象读写权限。当前 Endpoint 为公网 HTTPS 地址；只有部署到同地域、可访问 OSS 内网的阿里云网络时才使用 internal Endpoint。

Go 项目的对象键按 `consultation/年/月/文件名`、`case/年/月/文件名`、`fabric/年/月/文件名` 保存。当前使用普通 RAM AccessKey，相关环境变量见 `.env.production.example`。

需要临时在本地存图时，将开发配置设为 `STORAGE_DRIVER=local`，文件会存入 `LOCAL_STORAGE_DIR`，默认 `data/uploads`。

上传经 Go 校验身份、用途、实际 JPG/PNG 格式、大小和像素。单张上限 4 MiB、1600 万像素。同一进程同时处理最多 2 张图片，同一账号同时处理 1 张。咨询图片每账号近 24 小时最多 30 张或 64 MiB。管理员解锁后可上传案例、布料和轮播照片，各类别近 24 小时最多 120 张或 256 MiB。

宣传图片使用短期签名访问地址。咨询照片通过 API 下载，每次校验本人会话或订单关联和管理员解锁状态。API 不会向客户端返回咨询照片的 OSS 签名。OSS 图像处理生成 600px 展示缩略图，本地开发存储直接提供原图。发布时同步更新小程序，确保原图预览和草稿恢复使用新版授权下载。

数据库备份不包含图片文件，OSS 或本地图片需单独保留备份。未保存表单或移除图片可能留下未关联对象。`deploy/stale-media.sql` 只列出 30 天以上且未被订单、案例或轮播引用的候选图片。小程序本地草稿可能仍引用这些图片，确认保留期限和备份后再清理。对于上传失败且缺少数据库记录的对象，可通过 OSS 清单和后端日志核对。

## 生产部署

Compose 复用服务器已有的 `pgvector/pgvector:0.8.2-pg17`，Nginx 固定使用 `nginx:1.31.9`。Go API 在本机编译成 Linux 程序，服务器只打包 `deploy/bin/server`。Nginx 将宿主机的 HTTPS `18443` 映射到容器内 `443`，再把 `/api/` 转发到 Compose 网络中的 `api:8080`。Go 的诊断端口为 `127.0.0.1:18081`，数据库在 Compose 私网内访问。

按 [部署速查](docs/ubuntu-24.04-deploy.md) 在本机编译，并用 WinSCP 将后端项目和 `deploy/bin/server` 上传到 `/app/deploy/`。首次填写生产配置、上传证书和放行端口见 [第一次部署](docs/ubuntu-24.04-deploy.md#第一次部署)。已有服务可直接按手册的 [更新 Nginx 和限流规则](docs/ubuntu-24.04-deploy.md#更新-nginx-和限流规则) 操作。首次启动时在服务器执行。

```bash
cd /app/deploy/runjie-sofa-interface &&
docker pull nginx:1.31.9 &&
docker compose --env-file .env.production up -d --build
```

数据持久化在 `postgres_data` 命名卷中。API 使用 PostgreSQL 低权限角色 `runjie_api`，并通过本地 `/readyz` 检查数据库可用性。应用和数据库的容器内存上限分别为 2 GiB 和 3 GiB。

订单和内容列表支持 `limit`（默认 30，最大 50）和 `offset`。订单列表可用 `view=summary` 取得最新回复和列表所需信息。

## 检查

```powershell
go test ./...
go vet ./...
```

测试覆盖需求回复的权限、字数限制、客户可见性、内部备注隔离及版本冲突。故障回归会模拟照片元数据读取失败，验证恢复后重试发布或回复只写入一次。微信登录测试用模拟的微信接口覆盖有效和过期凭证。现有测试也验证用户归属、管理员撤权、图片签名、防重复提交和历史报价流程。

可用测试数据库时另设 `TEST_DATABASE_URL` 运行测试。PostgreSQL 集成测试会创建独立临时 schema，在结束后仅删除该 schema；没有该配置时明确跳过。程序不会擅自连接未配置的云数据库。

## 云依赖联调与手动示例数据

`go run ./cmd/devcheck` 使用当前 `.env` 的真实 PostgreSQL 与 OSS，完整验证上传、签名原图/缩略图、匿名访问限制、业务权限、下单、报价确认和制作流程。数据库数据仅写入随机临时 schema，结束后清理；临时图片也会删除。命令仅支持 development 环境。

上传已明确指定对象 ACL 为 `private`，使 Go 新上传的咨询图片采用私有访问；已验证匿名请求返回 403，签名原图和 600px 缩略图返回 200。

现成示例数据和导入步骤见 [testdata/README.md](testdata/README.md)，测试结果见 [验证记录](testdata/verification-2026-11-17.md)。生成的 SQL 由维护者手动导入 `debug_db`，不会随服务启动自动导入。所有案例与布料素材标明「调试」，仅用于联调。

## 接口一览

真实案例的来源、分类、裁切清单与维护命令保存在本地案例整理记录 `content/cases-2026-11/README.md`。2026-11-18 已导入 20 个真实案例、24 张私有 OSS 图片，并将 3 条旧调试案例下架；新增风格、村镇、尺寸字段保存在原有 JSONB，无需新增数据库列。后端重启后返回这些字段。

生产环境的公开接口会隐藏调试脚本生成的 `c_debug_` 案例和布料，以及调试脚本预置的店铺联系电话。工作台仍可查看并下架已有调试内容。

| 接口 | 用途 |
| --- | --- |
| `GET /api/settings` | 公开店铺资料 |
| `GET /api/home-carousel` | 首页手动配置的轮播图 |
| `GET /api/content?kind=case或fabric` | 已发布案例和布料。可用 `view=cover` 只返回封面图片，首页可配合 `limit` 限制项目数 |
| `GET /api/content/{id}` | 详情；草稿需管理员 |
| `POST /api/auth/wechat` | code 登录 |
| `GET /api/me` | 当前用户编号与角色 |
| `POST /api/orders`、`GET /api/orders` | 提交及查看本人需求 |
| `GET /api/orders/{id}` | 本人需求与回复详情 |
| `POST /api/media?purpose=consultation或case或fabric或carousel` | 文件上传，字段名 file |
| `GET /api/media/consultation-draft?ids=图片编号列表` | 返回本人咨询草稿的图片信息和授权下载地址。编号用逗号分隔，最多 6 个 |
| `GET /api/media/{id}/private` | 下载咨询图片。本人凭业务会话下载，管理员还需工作台授权和关联订单编号 |
| `GET /api/admin/orders`、`GET /api/admin/orders/{id}` | 管理需求 |
| `POST /api/admin/orders/{id}/action` | 管理员追加回复；其他历史操作保留兼容 |
| `GET /api/admin/content?kind=case或fabric` | 管理内容列表 |
| `PUT /api/admin/content/new或{id}` | 新建/修改、发布/下架内容 |
| `DELETE /api/admin/content/{id}` | 从小程序和工作台列表移除案例，保留删除记录与已有咨询 |
| `PUT /api/admin/settings` | 店铺设置 |
| `GET/PUT /api/admin/home-carousel` | 查看或保存轮播图和顺序 |
| `POST/GET /api/admin/session` | 解锁或校验工作台 |
| `POST /api/admin/session/lock` | 锁定当前工作台会话 |

管理与个人接口使用 `Authorization: Bearer 业务凭证`。回复及其他需求变更必须带当前 `version`，冲突返回 409。历史报价确认接口仍要求当前 `quoteId`，当前小程序不调用该流程。
