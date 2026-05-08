# syntax=docker/dockerfile:1.7
#
# Cast Transcoding Agent - Docker 이미지
#
# 빌드 (프로젝트 루트에서):
#   docker build -f publish/docker/Dockerfile -t transcoding-agent:latest \
#       --build-arg TRANSCODER_UID=$(id -u transcoder) \
#       --build-arg TRANSCODER_GID=$(id -g transcoder) .
#
# 또는 publish/docker/docker-compose.yml 의 build 컨텍스트로 사용 (../..).
# UID/GID 는 NAS bind mount 의 호스트 권한과 일치시키기 위함이다.

# ---------------------------------------------------------------------------
# Stage 1: Go 정적 바이너리 빌드
# ---------------------------------------------------------------------------
FROM golang:1.25-alpine AS builder

WORKDIR /src

# 의존성 캐시 레이어 분리
COPY go.mod go.sum ./
RUN go mod download

# 소스 복사 (빌드에 필요한 경로만)
COPY cmd ./cmd
COPY internal ./internal

# 정적 빌드 (CGO 비활성, 디버그 심볼 제거)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" \
        -o /out/transcoding-agent \
        ./cmd/agent

# ---------------------------------------------------------------------------
# Stage 2: 런타임 이미지 (alpine + ffmpeg)
# ---------------------------------------------------------------------------
FROM alpine:3.20

# 호스트의 transcoder 사용자와 UID/GID 를 맞추기 위한 ARG.
# NAS bind mount 가 호스트의 특정 UID 소유라면 그 값을 주입하라.
ARG TRANSCODER_UID=998
ARG TRANSCODER_GID=998

# ffmpeg/ffprobe + CA 인증서 + 타임존 데이터
RUN apk add --no-cache \
        ca-certificates \
        tzdata \
        ffmpeg \
    && addgroup -S -g "${TRANSCODER_GID}" transcoder \
    && adduser  -S -u "${TRANSCODER_UID}" -G transcoder -H -s /sbin/nologin transcoder \
    && mkdir -p /opt/transcoding-agent /var/lib/transcoding-agent /var/log/transcoding-agent \
    && chown -R transcoder:transcoder /opt/transcoding-agent /var/lib/transcoding-agent /var/log/transcoding-agent

# 에이전트 바이너리 배치
COPY --from=builder --chown=transcoder:transcoder /out/transcoding-agent /opt/transcoding-agent/transcoding-agent

# 에이전트는 실행파일 옆의 ffmpeg/ffprobe 를 기본 사용한다.
# alpine 패키지의 /usr/bin/ffmpeg, /usr/bin/ffprobe 를 link 로 노출.
# 운영 정책상 정적 ffmpeg 가 필요하면 compose volumes 로 이 symlink 위에 덮어 mount 하라.
RUN ln -s /usr/bin/ffmpeg  /opt/transcoding-agent/ffmpeg \
    && ln -s /usr/bin/ffprobe /opt/transcoding-agent/ffprobe

# 컨테이너 내부 기본 경로 (env 로 override 가능)
ENV STATE_FILE=/var/lib/transcoding-agent/state.json \
    LOG_FILE=/var/log/transcoding-agent/agent.log

USER transcoder
WORKDIR /opt/transcoding-agent

# Compose 의 stop_signal/stop_grace_period 와 함께 graceful shutdown
STOPSIGNAL SIGTERM

ENTRYPOINT ["/opt/transcoding-agent/transcoding-agent"]
