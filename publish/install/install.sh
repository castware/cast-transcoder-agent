#!/usr/bin/env bash
# Cast Transcoding Agent 설치 스크립트
# 사용법: sudo bash install.sh

set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
    echo "[ERROR] root 권한이 필요합니다. sudo 로 실행하세요." >&2
    exit 1
fi

INSTALL_DIR=/opt/transcoding-agent
ETC_DIR=/etc/transcoding-agent
STATE_DIR=/var/lib/transcoding-agent
LOG_DIR=/var/log/transcoding-agent
USER_NAME=transcoder
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

echo "[1/6] 시스템 사용자 확인/생성: $USER_NAME"
if ! id "$USER_NAME" >/dev/null 2>&1; then
    useradd --system --no-create-home --shell /usr/sbin/nologin "$USER_NAME"
    echo "    -> 생성됨"
else
    echo "    -> 이미 존재"
fi

echo "[2/6] 디렉토리 생성"
install -d -m 0755 -o "$USER_NAME" -g "$USER_NAME" "$INSTALL_DIR"
install -d -m 0750 "$ETC_DIR"
install -d -m 0755 -o "$USER_NAME" -g "$USER_NAME" "$STATE_DIR"
install -d -m 0755 -o "$USER_NAME" -g "$USER_NAME" "$LOG_DIR"

echo "[3/6] 바이너리 설치"
if [ ! -f "$SCRIPT_DIR/transcoding-agent" ]; then
    echo "[ERROR] $SCRIPT_DIR/transcoding-agent 가 없습니다." >&2
    echo "        먼저 build.sh로 빌드하거나, 빌드된 바이너리를 install 폴더에 두세요." >&2
    exit 1
fi
install -m 0755 "$SCRIPT_DIR/transcoding-agent" "$INSTALL_DIR/transcoding-agent"
echo "    -> $INSTALL_DIR/transcoding-agent"

if [ -f "$SCRIPT_DIR/ffmpeg" ]; then
    install -m 0755 "$SCRIPT_DIR/ffmpeg" "$INSTALL_DIR/ffmpeg"
    echo "    -> $INSTALL_DIR/ffmpeg"
else
    echo "    [WARN] $SCRIPT_DIR/ffmpeg 가 없습니다."
    echo "           서비스 시작 전 정적 ffmpeg 바이너리를 $INSTALL_DIR/ffmpeg 에 직접 배치하세요."
fi

if [ -f "$SCRIPT_DIR/ffprobe" ]; then
    install -m 0755 "$SCRIPT_DIR/ffprobe" "$INSTALL_DIR/ffprobe"
    echo "    -> $INSTALL_DIR/ffprobe"
else
    echo "    [WARN] $SCRIPT_DIR/ffprobe 가 없습니다."
    echo "           서비스 시작 전 정적 ffprobe 바이너리를 $INSTALL_DIR/ffprobe 에 직접 배치하세요."
fi

echo "[4/6] 환경 설정 파일"
if [ ! -f "$ETC_DIR/agent.env" ]; then
    install -m 0640 "$SCRIPT_DIR/transcoding-agent.env.example" "$ETC_DIR/agent.env"
    echo "    -> $ETC_DIR/agent.env (예시값에서 복사됨, 반드시 편집 필요)"
else
    echo "    -> $ETC_DIR/agent.env (기존 파일 보존)"
fi

echo "[5/6] systemd unit 설치"
install -m 0644 "$SCRIPT_DIR/transcoding-agent.service" /etc/systemd/system/transcoding-agent.service
systemctl daemon-reload
echo "    -> /etc/systemd/system/transcoding-agent.service"

echo "[6/6] 완료"
echo
echo "다음 단계:"
echo "  1) 환경 설정 편집:    \$EDITOR $ETC_DIR/agent.env"
echo "  2) ffmpeg 배치 확인:  ls -la $INSTALL_DIR/ffmpeg"
echo "  3) 서비스 시작:       systemctl enable --now transcoding-agent"
echo "  4) 로그 확인:         journalctl -u transcoding-agent -f"
