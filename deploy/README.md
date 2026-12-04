# vvsync 部署说明

`vvsync` 是 VideoViewer 的多端同步服务，必须运行在统一门户（`../entry`）的
nginx 网关之后。网关完成门户登录校验并注入 `X-Entry-*` 身份头；vvsync 只信任
这些头，不解析门户 Cookie。

## 1. 构建与安装

```sh
export PATH=/usr/local/go/bin:$PATH
go build -o /usr/local/bin/vvsync ./cmd/vvsync
go build -o /usr/local/bin/vvsync-keygen ./cmd/vvsync-keygen
```

创建运行用户与目录：

```sh
useradd --system --home /var/lib/vvsync --shell /usr/sbin/nologin vvsync
install -d -m 0700 -o vvsync -g vvsync /var/lib/vvsync
install -d -m 0750 -o root -g vvsync /etc/vvsync
install -d -m 0700 -o vvsync -g vvsync /etc/vvsync/keys
```

## 2. 密钥

服务端私钥只保存在服务器，App 内置对应公钥（`pkg/synccrypto/embedded_pubkey.json`）。

```sh
/usr/local/bin/vvsync-keygen \
  -out /etc/vvsync/keys \
  -pub pkg/synccrypto/embedded_pubkey.json
```

- 私钥文件权限应为 `0600`，目录 `0700`；不要提交私钥、不要打印内容。
- vvsync 以 `vvsync` 用户运行，需把私钥交给该用户读取：
  `chown vvsync:vvsync /etc/vvsync/keys/*.json && chmod 0600 /etc/vvsync/keys/*.json`。
- 输出中的 `kid` 必须与 `embedded_pubkey.json` 一致，否则 vvsync 会拒绝启动。
- 必须备份 `/etc/vvsync/keys/`：私钥丢失后云端密文凭据无法解密。
- 轮换密钥时保留旧 `kid` 私钥，直到所有设备完成一次同步。

## 3. 网关密钥

vvsync 用常量时间校验网关注入的 `X-Entry-Proxy-Key`。生成随机值并确保只有
vvsync 可访问（nginx 只负责注入该头，不读取文件）：

```sh
openssl rand -hex 32 > /etc/vvsync/proxy.key
chmod 0600 /etc/vvsync/proxy.key
chown vvsync:vvsync /etc/vvsync/proxy.key
```

nginx 侧需在 `snippets/entry-proxy.conf`（或包含它的位置）设置相同的值，例如
`proxy_set_header X-Entry-Proxy-Key "<same value>";`。不要把该值写入仓库或日志。

## 4. systemd

```sh
install -m 0644 deploy/vvsync/vvsync.service /etc/systemd/system/vvsync.service
systemctl daemon-reload
systemctl enable --now vvsync
journalctl -u vvsync --no-pager -n 20
```

服务默认监听 `127.0.0.1:19090`，不要直接暴露到公网。

## 5. nginx / 门户

1. 将 `deploy/nginx/videoviewer-sync.conf.example` 放入站点配置并 `nginx -t`。
2. 该 location 依赖门户已有的 `snippets/entry-auth.conf` 与
   `snippets/entry-proxy.conf`；转发前会清空 `Cookie`。
3. 部署门户新版本并执行数据库迁移（`0002_videoviewer.sql` 与
   `0003_videoviewer_superadmin_only.sql`）。`videoviewer` 仅用于本项目，
   不在门户仪表盘、公开服务列表或门户管理后台展示；访问权限仅限超级管理员：
   迁移会撤销普通用户/管理员授权，并从 `default_service_keys` 中移除。
4. App 中的门户地址填写门户根地址（如 `https://47.99.132.211`），路径由网关
   统一转发到 vvsync。只有超级管理员的门户账号可以完成登录后的同步请求。

## 6. 验证

```sh
curl -fsS 127.0.0.1:19090/healthz
```

- 无 `X-Entry-Proxy-Key`、错误 key、错误 service、带浏览器 `Origin` 的请求应被拒绝。
- 通过门户登录后访问 `https://<门户>/videoviewer/` 应返回
  `{"service":"vvsync","protocol":1}`；仅超级管理员账号可用，其他角色返回 401/403。
- 检查 `/var/lib/vvsync` 与 `/etc/vvsync/keys` 下文件均为 `0600`。
- 日志只应出现 dataset/key/kid 等元信息，不应出现 Cookie、密码、api_hash、
  Telegram session、CF Cookie 或密钥。
