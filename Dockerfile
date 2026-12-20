# Rollcall 服务端镜像（官方镜像随 tag 由 CI 构建发布到 GHCR：
#   ghcr.io/motao123/rollcall:latest / :1.59 / :v1.59.0，linux/amd64、linux/arm64、linux/arm/v7）。
#
# 一行启动：
#   docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
#     -e ROLLCALL_ADMIN_PASSWORD='至少12位的强密码' \
#     ghcr.io/motao123/rollcall:latest
#
# 配置通过 ROLLCALL_* 环境变量注入（见 deploy/rollcall.env.example），显式命令行参数优先。
# TLS：  建议挂反向代理终结 TLS；直挂公网请挂载证书并设置
#         ROLLCALL_TLS_CERT / ROLLCALL_TLS_KEY 后再以 `-e ROLLCALL_ALLOW_INSECURE=0` 启动。
# 自构建：docker build --build-arg VERSION=v1.59.0 -t rollcall .
#
# 运行镜像用 distroless/static：自带 CA 证书（HTTPS 探测与通知渠道必需）
# 与 tzdata，无 shell、无包管理器，攻击面与镜像体积都最小；
# 二进制为 CGO_ENABLED=0 静态链接，与 systemd 部署的产物完全一致。

# 构建阶段跑在构建机原生平台，交叉编译到目标架构（GOOS/GOARCH）：
# 多架构 buildx 无需 QEMU 模拟，arm64/armv7 与 amd64 同速。
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X 'github.com/motao123/rollcall/internal/version.Version=${VERSION}'" \
    -o /out/rollcall-server ./cmd/server \
    && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/motao123/rollcall" \
      org.opencontainers.image.description="Rollcall — 轻量机群监控平台（Agent 只读、零外部依赖）" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/rollcall-server /rollcall-server
# 预建 /data 并归 nonroot：新命名卷会继承镜像内目录的属主，
# 否则 nonroot 进程写不了数据目录；bind mount 仍需用户自行 chown。
COPY --from=build --chown=nonroot:nonroot /out/data /data
# 不在构建期执行 RUN ["/rollcall-server", "-version"]：多架构构建时运行目标二进制
# 需要 QEMU 模拟，失败面比收益大；版本号由发布页与 /metrics 的 build_info 核对。
USER nonroot:nonroot
# 容器网络不在宿主回环上：默认用环境变量提供 0.0.0.0 监听与 /data。
# 镜像内已设 ROLLCALL_ADDR / ROLLCALL_DATA / ROLLCALL_ALLOW_INSECURE，均可被 -e 覆盖；
# 生产请改挂证书 + ROLLCALL_TLS_CERT/KEY 并把 ROLLCALL_ALLOW_INSECURE 设为 0，
# 或按 deploy/docker-compose.yml 只绑宿主 127.0.0.1 由反向代理终结 TLS。
ENV ROLLCALL_ADDR=0.0.0.0:19080 \
    ROLLCALL_DATA=/data \
    ROLLCALL_ALLOW_INSECURE=1
VOLUME /data
EXPOSE 19080
ENTRYPOINT ["/rollcall-server"]
