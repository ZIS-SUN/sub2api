# viper3-patch 维护说明（首尔 sub2api 定制）

本仓库 = 官方 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) **v0.2.19** + 本站定制补丁。

## 补丁做了什么（viper3-v0219.patch，仅改动 1 个文件）

`backend/internal/handler/gateway_handler.go` 的 Messages 入口在转发上游前增加本地校验：

1. **模型白名单**（404 not_found_error）：分组未命中可用模型集合（分组 ModelAllowlist 或 观测模型∪官方目录）时不透传上游。v0.2.19 已有原生 group_model_allowlist 中间件，本段为第二道防线。
2. **max_tokens 校验**（400 invalid_request_error）：缺失 / 字符串 / 负数 / 小数一律拒绝。
3. **messages 校验**（400）：必须为非空数组。

背景：上游渠道（viper3 等中转）对这几类请求返回非标准错误，网关此前包装成 502，客户无法得到明确 4xx 语义（客户验收用例 TC-028/TC-062/NEG-008/TC-091）。

## 如何升级到官方新版本

```bash
# 1. 下载官方新版 tarball 并解压
curl -sL https://codeload.github.com/Wei-Shaw/sub2api/tar.gz/refs/tags/v<新版本> -o new.tar.gz
mkdir new && tar xzf new.tar.gz -C new --strip-components=1
cd new
# 2. 应用补丁（若官方改动了 Messages 入口需手动调整）
git apply ../viper3-v0219.patch   # 或手动把三段校验搬到新代码里
# 3. 构建
pnpm --dir frontend install && pnpm --dir frontend run build
cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags embed -o sub2api ./cmd/server
```

注意：`git clone` 在部分网络下会 `invalid index-pack` 失败，用官方 tarball 更稳。

## 部署到首尔服务器（seoul-sub2api）

```bash
scp -C sub2api seoul-sub2api:/tmp/sub2api-new
ssh seoul-sub2api
cd /opt/sub2api-deploy/patches
cp sub2api sub2api.bak-pre-<版本>-$(date +%Y%m%d-%H%M%S)   # 留回滚
mv /tmp/sub2api-new ./sub2api && chmod +x sub2api
docker build -t sub2api-local:<版本标签> .
cd /opt/sub2api-deploy
sed -i.bak "s|image: sub2api-local:<旧标签>|image: sub2api-local:<版本标签>|" docker-compose.yml
docker compose up -d sub2api
```

升级前务必备份：`docker exec sub2api-postgres pg_dump -U sub2api -d sub2api > ~/sub2api-backup-$(date +%Y%m%d).sql`

回滚 = 换回旧镜像标签 + `docker compose up -d`（若新版跑过 DB 迁移，需评估是否恢复备份）。
