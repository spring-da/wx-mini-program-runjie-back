# Ubuntu 24.04 部署速查

Compose 复用服务器已有的 `pgvector/pgvector:0.8.2-pg17`，Nginx 固定使用 `nginx:1.31.9`。Go 代码在 Windows 本机编译，服务器只把编译后的程序打包进 API 容器。

## 本机编译并上传

在服务器执行 `uname -m` 查看架构。返回 `x86_64` 时使用 `amd64`，返回 `aarch64` 时使用 `arm64`。

在本机 PowerShell 执行下面的命令。脚本使用绝对路径，可以从任意当前目录运行。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File 'E:\WorkProject\mini-program-interface\runjie-sofa-interface\deploy\build-linux.ps1' -Architecture amd64
```

用 WinSCP 的 SFTP 把项目 `runjie-sofa-interface` 上传到 `/app/deploy/`，带上生成的 `deploy/bin/server`，跳过本地的 `.cache/`、`.git/`、`.idea/` 和 `data/`。上传后，`compose.yaml` 应位于 `/app/deploy/runjie-sofa-interface/compose.yaml`。

## 第一次部署

确认服务器已有 Docker 和 Compose，云安全组已放行 TCP `18443`。下面的命令在 Ubuntu 的 SSH 终端执行。

API 容器用 Ubuntu 的 `/etc/ssl/certs/ca-certificates.crt` 与微信和 OSS 建立 HTTPS 连接。若这个文件缺失，在 Ubuntu 安装 `ca-certificates`。

全新部署使用模板中预填的 pgvector 镜像。如果本项目已有使用 `postgres:17-alpine` 初始化的数据卷，在 `.env.production` 中设置 `POSTGRES_IMAGE=postgres:17-alpine`，并沿用该库的密码。已有数据需要切换镜像时，先备份并按迁移流程恢复。

### 1. 创建生产环境文件

```bash
cd /app/deploy/runjie-sofa-interface && (
  set -e
  umask 077
  if [ ! -e .env.production ]; then
    cp .env.production.example .env.production
  fi
  chmod 600 .env.production
)
```

已有 PostgreSQL 数据卷时，先在 `.env.production` 的 `POSTGRES_PASSWORD` 填回创建该数据库时的密码。

### 2. 生成密码并写入文件

这段命令会分别生成数据库初始化密码、API 数据库密码、工作台密码和图片签名密钥。命令只填写空项，密码直接写入 `.env.production`。

```bash
(
  set -e
  sed -i 's/\r$//' .env.production
  for env_key in POSTGRES_PASSWORD APP_DB_PASSWORD ADMIN_PASSWORD MEDIA_SIGNING_KEY; do
    if grep -qx "${env_key}=" .env.production; then
      secret_value=$(openssl rand -hex 32)
      printf 's/^%s=$/%s=%s/\n' "$env_key" "$env_key" "$secret_value" |
        sed -i -f - .env.production
    fi
  done
)
```

运行 `nano .env.production`，填入真实的 `WECHAT_APP_SECRET`、`OSS_BUCKET`、`OSS_ACCESS_KEY_ID` 和 `OSS_ACCESS_KEY_SECRET`。如果 Bucket 的地域与模板不同，同步修改 `OSS_REGION` 和 `OSS_ENDPOINT`。当前域名和端口使用模板里的 `PUBLIC_BASE_URL=https://springda.top:18443` 和 `NGINX_HTTPS_PORT=18443`。保存时按 `Ctrl+O`、回车，再按 `Ctrl+X` 退出。其中 `ADMIN_PASSWORD` 用于解锁小程序工作台，至少需要 8 个字符。

### 3. 放好证书和 Nginx 配置

**`deploy/nginx.conf.example` 保留原样即可。** 它是宿主机单独运行 Nginx 时的示例。你现在用的 Compose 会直接读取 `deploy/nginx/default.conf`，这个文件已配置好 `springda.top`，可以直接使用。公网端口由 `.env.production` 中的 `NGINX_HTTPS_PORT` 设置。

确认已随项目上传 `deploy/nginx/certs/fullchain.pem` 和 `deploy/nginx/certs/privkey.pem`，然后设置私钥权限并检查配置。

```bash
chmod 600 deploy/nginx/certs/privkey.pem
docker compose --env-file .env.production config --quiet && echo '生产配置校验通过'
docker pull nginx:1.31.9
```

`config --quiet` 在校验成功时保持静默，上面的 `echo` 会显示通过提示。校验通过后用下方的 `up` 命令启动容器。微信公众平台的 request、uploadFile、downloadFile 合法域名填 `https://springda.top:18443`。首次绑定工作台管理员见 [后端 README](../README.md#正式设置姐姐为管理员)。

## 每次更新

1. 修改 Go 代码后先在本机重新编译，再用 WinSCP 上传到同一个项目目录，带上新的 `deploy/bin/server`。环境配置和证书没有修改时，保留服务器上现有的文件。

   本项目的 Docker 镜像使用本机编译好的 `deploy/bin/server`。更新源码后须重新运行上面的 `build-linux.ps1`，再上传生成的文件，镜像构建时会将它打包到容器。
2. 上传完成后，在 Ubuntu 的 SSH 终端执行。

```bash
cd /app/deploy/runjie-sofa-interface && docker compose --env-file .env.production up -d --build
```

Compose 会继续使用原有的 PostgreSQL 数据卷。如果提示 Docker 权限不足，在 `docker compose` 前加 `sudo`。

### 更新 Nginx 和限流规则

已有服务运行时，用 WinSCP 上传新版 `compose.yaml`、`deploy/nginx/default.conf` 和编译好的 `deploy/bin/server`。沿用已有的 `.env.production` 和证书。这次直接更新 API 和 Nginx，继续使用现有数据库。

```bash
cd /app/deploy/runjie-sofa-interface &&
docker compose --env-file .env.production config --quiet &&
docker pull nginx:1.31.9 &&
docker run --rm --network none \
  --mount "type=bind,source=$PWD/deploy/nginx/default.conf,target=/etc/nginx/conf.d/default.conf,readonly" \
  --mount "type=bind,source=$PWD/deploy/nginx/certs,target=/etc/nginx/certs,readonly" \
  nginx:1.31.9 nginx -t &&
docker compose --env-file .env.production up -d --no-deps --build --wait api &&
docker compose --env-file .env.production up -d --no-deps --force-recreate nginx
```

升级时仅需提前拉取这个 Nginx 版本。容器切换期间接口可能短暂不可用。完成后确认 Nginx 版本和接口响应。

```bash
docker compose --env-file .env.production exec -T nginx nginx -v
curl --fail --show-error --silent https://springda.top:18443/api/settings
```

浏览和图片读取独立于提交计数。同一公网 IP 的读请求由 Nginx 按每秒 15 个限流，允许短时突发，最多同时处理 32 个。登录、提交和上传继续使用原有的限流及身份校验。

### 点赞、收藏和评论升级

在本机重新运行本手册开头的编译命令。用 WinSCP 上传新的 `deploy/bin/server`、`internal/store/schema.sql` 和 `deploy/runtime-role.sql`。在服务器项目目录运行。

```bash
cd /app/deploy/runjie-sofa-interface
docker compose --env-file .env.production run --rm db-init
docker compose --env-file .env.production up -d --build api
```

初始化会创建互动表并授予应用账号所需权限。确认 API 健康后，再上传新版小程序。评论检查使用已经配置的微信 AppID 和 AppSecret，调用微信官方文本安全接口；需在微信后台确认接口可用。若检查暂不可用，评论文字保留在编辑框内，可稍后重试。

### 留需求的地图位置升级

按本手册开头的命令重新编译，上传新版 `deploy/bin/server` 后重建 API。定位保存在原有需求的 JSONB 数据中，旧记录可以继续读取。这次定位功能无需执行数据库迁移。

```bash
cd /app/deploy/runjie-sofa-interface
docker compose --env-file .env.production up -d --build api
docker compose --env-file .env.production ps api
```

在微信公众平台为小程序开通「选择位置」接口，并在《用户隐私保护指引》中补充所选地点的名称、地址及经纬度的用途。API 健康后再上传前端，使用体验版在手机上验证选点、重新选择和查看地图。手填村镇也可提交。

### 查看启动状态

启动后查看全部容器，包括已经退出的迁移容器。生产环境下所有 Compose 命令都带上 `--env-file .env.production`，查看状态和日志时也一样。

```bash
docker compose --env-file .env.production ps -a
```

`db-init` 显示 `Exited (0)` 表示数据库迁移成功。等 `db` 和 `api` 显示 `healthy`、`nginx` 显示 `Up` 后，打开 [店铺设置接口](https://springda.top:18443/api/settings) 确认返回 JSON。

### Nginx 启动时报地址占用

先检查项目内网地址和宿主机 HTTPS 端口。

```bash
docker network inspect runjie-sofa_nginx_api --format '{{range .Containers}}{{println .Name .IPv4Address}}{{end}}'
ss -ltnp '( sport = :18443 )'
docker inspect runjie-sofa-nginx-1 --format '{{.State.Error}}'
```

Compose 默认将 Nginx 固定为 `172.30.81.2`、API 固定为 `172.30.81.3`。如果旧版 API 占了 `.2`，上传修正后的 `compose.yaml` 后执行 `docker compose --env-file .env.production up -d --no-build`。已改过内网网段时，确保 `NGINX_PROXY_IP` 和 `API_NGINX_IP` 在该网段内且各用一个地址。若 `18443` 已被其他服务占用，先确认该端口的归属。

## 用 DataGrip 连接生产数据库

数据库的 `5432` 留在 Docker 网络内，后端通过 `db:5432` 连接。它可以和已经占用宿主机 `5432` 的其他项目一起运行。DataGrip 通过 SSH 隧道从云服务器访问数据库容器。

### 1. 在服务器上查看数据库容器 IP

```bash
cd /app/deploy/runjie-sofa-interface
docker inspect --format '{{range .NetworkSettings.Networks}}{{println .IPAddress}}{{end}}' \
  "$(docker compose --env-file .env.production ps -q db)"
```

记下命令输出的 IP。数据库容器重建后 IP 可能变化，连接失败时可重新查询，再更新 DataGrip 的 `General → Host`。

### 2. 在 DataGrip 新建 PostgreSQL 数据源

建议命名为「闰姐沙发 · 生产库」。在 `General` 页填写以下数据库参数。

| 字段 | 填写内容 |
| --- | --- |
| Host | 上一步查到的数据库容器 IP |
| Port | `5432` |
| Database | `runjie` |
| User | `runjie_api` |
| Password | 服务器 `.env.production` 中 `APP_DB_PASSWORD` 的值 |

在 `SSH/SSL` 页勾选 `Use SSH tunnel`，选择或新建 SSH 配置。这里的 Host 填云服务器 IP，端口、账号和认证方式沿用平时登录 Ubuntu 时的设置。回到数据源后点击 `Test Connection`，连接成功后保存。[DataGrip SSH 连接说明](https://www.jetbrains.com/help/datagrip/connect-to-a-database-with-ssh.html)

### 3. 区分服务器上的两个数据库

两个项目各建一个 DataGrip 数据源，可以复用同一套 SSH 配置。闰姐项目的数据库地址是「容器 IP 加 `5432`」。如果另一个项目将数据库映射到宿主机的 `127.0.0.1:5432` 或 `0.0.0.0:5432`，它的数据源在 `General` 填 `127.0.0.1` 和 `5432`，库名和账号按该项目的配置填写。

## 需要时再执行

更换证书或修改 Nginx 配置后，在项目目录重新创建 Nginx 容器。

```bash
docker compose --env-file .env.production up -d --no-deps --force-recreate nginx
```

如果服务退出、反复重启或长时间未就绪，在项目目录查看启动日志。若 `up` 在配置校验或镜像构建阶段退出，先看该命令在终端打印的错误。

```bash
docker compose --env-file .env.production logs --tail=80 db db-init api nginx
```

