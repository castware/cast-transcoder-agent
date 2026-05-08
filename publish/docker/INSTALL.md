# Cast Transcoding Agent 설치 가이드 (Docker Compose)

본 문서는 Cast Transcoding Agent 를 **Docker Compose** 로 설치/운영하는 절차입니다.
systemd 기반 설치는 `publish/install/INSTALL.md` 를 참고하세요.

---

## 1. 개요

- **이미지 구성**: 멀티스테이지 빌드(Go 1.25 → alpine 3.20). alpine 패키지의 `ffmpeg`/`ffprobe` 가 함께 설치되어 있어 별도 정적 바이너리 준비 없이 동작합니다.
- **외부 의존성**:
  - NATS JetStream 서버 (Cast Transcoder 운영 환경)
  - Cast Transcoder API (`/api/agent/*` 엔드포인트)
  - 업로드/서비스 NAS (호스트에 마운트되어 있어야 함 → 컨테이너에 bind mount)
- **로그**: stdout(=`docker logs`) 과 `/var/log/transcoding-agent/agent.YYYY-MM-DD.log` 파일에 동시 기록

---

## 2. 사전 요구사항

### 2.1 호스트 환경

- Linux + Docker Engine 24+ (Compose v2 포함) — `docker compose version`
- 외부 통신 가능: NATS 포트(기본 4222), API 서버 포트
- NAS 가 호스트에 사전 마운트되어 있을 것 (예: `/nas1`, `/nas2`)

### 2.2 ffmpeg / ffprobe

이미지에는 alpine 패키지의 `ffmpeg`/`ffprobe` 가 포함되어 있어 즉시 동작합니다. 다만 운영 정책상 `publish/install/INSTALL.md §2.2` 의 정적 빌드(예: johnvansickle) 와 코덱 구성(libfdk-aac 등)을 강제해야 한다면 4.3 의 bind mount 로 교체하세요.

### 2.3 호스트 사용자 (UID/GID)

NAS bind mount 와 권한이 충돌하지 않도록 컨테이너 내부 `transcoder` 사용자의 UID/GID 를 호스트와 맞춥니다.

- 호스트에 systemd 설치를 이미 했었다면 `transcoder` 사용자가 있을 것입니다 → 그 UID/GID 를 그대로 사용
- 새 호스트라면 NAS 파일들의 소유 UID/GID 를 확인 후 그 값으로 맞추는 것이 가장 안전

값은 4.2 단계에서 `.env` 파일을 통해 주입합니다.

### 2.4 DB 사전 등록 (Cast Transcoder 측)

systemd 설치 가이드와 동일합니다. `publish/install/INSTALL.md` §2.3 을 참고하세요.

---

## 3. 파일 구성

```
publish/docker/
├── Dockerfile              # 멀티스테이지 빌드 (Go → alpine + ffmpeg)
├── docker-compose.yml      # 서비스 정의
├── agent.env.example       # 환경 변수 템플릿
└── INSTALL.md              # 본 문서

(프로젝트 루트)
└── .dockerignore           # 빌드 컨텍스트 최소화
```

빌드 컨텍스트는 프로젝트 루트(`../..`) 이며, `cmd/` 와 `internal/` 만 컨테이너 내부에서 컴파일됩니다.

---

## 4. 설치 절차

### 4.1 환경 설정 작성

```bash
cd publish/docker
cp agent.env.example agent.env
$EDITOR agent.env
```

**필수 항목**:

| 변수 | 설명 |
|------|------|
| `AGENT_NAME` | DB `deviceInfo.deviceNm` 과 동일한 이름 (예: `tc01`) |
| `API_ENDPOINT_URL` | Cast Transcoder API base URL (`/api/agent` 까지 포함) |

선택 항목은 `agent.env.example` 의 주석을 참고하세요 (systemd 설치와 동일한 변수 집합).

### 4.2 호스트 UID/GID 주입 (권장)

`docker-compose.yml` 과 같은 디렉토리에 `.env` 파일을 두면 compose 가 자동으로 build-arg 로 전달합니다.

```bash
# 이미 호스트에 transcoder 사용자가 있을 때
echo "TRANSCODER_UID=$(id -u transcoder)" >  .env
echo "TRANSCODER_GID=$(id -g transcoder)" >> .env

# 또는 NAS 파일 소유자 확인 후
stat -c '%u %g' /nas2/some-existing-output
echo "TRANSCODER_UID=<UID>" >  .env
echo "TRANSCODER_GID=<GID>" >> .env
```

지정하지 않으면 기본값 `998:998` 로 빌드되며 NAS 권한과 어긋날 수 있습니다.

> 주의: UID/GID 를 바꿨다면 named volume(`agent-state`, `agent-logs`)을 한번 삭제(`docker compose down -v`) 해야 새 UID 가 디렉토리 소유권을 갖습니다. bind mount 라면 호스트에서 `chown` 으로 정렬하세요.

### 4.3 NAS 마운트 설정

`docker-compose.yml` 의 `volumes:` 섹션에서 NAS bind mount 주석을 해제합니다. **컨테이너 내부 경로를 호스트와 동일하게 유지** 해야 API/queue 가 전달하는 절대경로가 그대로 동작합니다.

```yaml
volumes:
  - agent-state:/var/lib/transcoding-agent
  - agent-logs:/var/log/transcoding-agent
  - /nas1:/nas1
  - /nas2:/nas2
```

### 4.4 (선택) 정적 ffmpeg 사용

호스트의 정적 ffmpeg 를 사용하고 싶다면 `docker-compose.yml` volumes 에 다음 두 줄을 추가합니다:

```yaml
volumes:
  - /opt/static-ffmpeg/ffmpeg:/opt/transcoding-agent/ffmpeg:ro
  - /opt/static-ffmpeg/ffprobe:/opt/transcoding-agent/ffprobe:ro
```

이미지 내부의 symlink 위에 덮어 씌워지며 `FFMPEG_PATH`/`FFPROBE_PATH` 환경 변수 변경 없이 동작합니다.

### 4.5 (선택) state/log 를 호스트 경로에 두기

기본은 named volume 이지만 systemd 설치와 동일하게 `/var/lib/...`, `/var/log/...` 절대 경로에 두려면 `docker-compose.yml` volumes 의 named volume 줄을 다음으로 교체합니다:

```yaml
volumes:
  - /var/lib/transcoding-agent:/var/lib/transcoding-agent
  - /var/log/transcoding-agent:/var/log/transcoding-agent
```

호스트에 사전 생성 (소유자는 4.2 의 UID/GID 와 일치):

```bash
sudo install -d -m 0755 -o <UID> -g <GID> /var/lib/transcoding-agent /var/log/transcoding-agent
```

### 4.6 빌드 & 기동

```bash
docker compose build
docker compose up -d
docker compose ps
```

### 4.7 로그 확인

```bash
# stdout (JSON Lines)
docker compose logs -f

# 파일 로그 (named volume)
docker compose exec transcoding-agent tail -F /var/log/transcoding-agent/agent.log
```

`init ok` 와 `entering main loop` 가 보이면 정상입니다.

---

## 5. 운영 명령

| 작업 | 명령 |
|------|------|
| 시작 | `docker compose up -d` |
| 중지 (graceful) | `docker compose stop` (SIGTERM, 최대 120초 대기) |
| 재시작 | `docker compose restart` |
| 상태 | `docker compose ps` |
| 실시간 로그 | `docker compose logs -f` |
| 최근 로그 | `docker compose logs --tail=200` |
| 컨테이너 내부 진입 | `docker compose exec transcoding-agent sh` |
| 환경 설정 다시 적용 | `agent.env` 편집 후 `docker compose up -d` |
| 이미지 재빌드 | `docker compose build --no-cache && docker compose up -d` |

`docker compose stop` 은 SIGTERM 후 `stop_grace_period`(120초) 대기합니다. 진행 중이던 ffmpeg 가 중단되면 NATS AckWait 만료 후 메시지가 재전달됩니다.

---

## 6. 데이터 영속성

| 컨테이너 경로 | 종류 | 용도 |
|--------------|------|------|
| `/var/lib/transcoding-agent` | named volume `agent-state` | `state.json` (비정상 종료 복구) |
| `/var/log/transcoding-agent` | named volume `agent-logs` | 일자별 JSON 라인 로그 |
| `/nas1`, `/nas2` … | bind mount | 입출력 미디어 |

볼륨 위치 확인:

```bash
docker volume inspect docker_agent-state
docker volume inspect docker_agent-logs
```

(접두사는 compose project 이름에 따라 다를 수 있음)

---

## 7. 업그레이드

```bash
# 소스 업데이트 후
docker compose build
docker compose up -d
```

env 와 named volume 은 보존됩니다.

---

## 8. 제거

```bash
docker compose down

# 볼륨까지 삭제하려면 (state/log 영구 삭제 주의)
docker compose down -v

# 이미지까지 삭제
docker rmi transcoding-agent:latest
```

---

## 9. 트러블슈팅

systemd 설치와 공통되는 항목(init 실패, NATS 연결 실패, ffmpeg 오류, stale 메시지, 디스크 가득 참)은 `publish/install/INSTALL.md` §9 를 참조하세요. Docker 환경에 한정되는 항목만 아래에 둡니다.

### 9.1 NATS/API 에 도달 불가

`network_mode: host` 가 가장 단순합니다. 이미 그렇게 설정되어 있다면 호스트의 `nc -zv <nats-host> 4222` 가 되는지 먼저 확인하세요.

bridge 네트워크로 운영해야 한다면 `docker-compose.yml` 의 `network_mode: host` 줄을 주석 처리하고 NATS/API 가 외부에서 접근 가능한지 확인하세요. 사내망(예: `10.x.x.x`) 의 경우 컨테이너에서 라우팅 가능해야 합니다.

### 9.2 입력/출력 파일 접근 불가 (권한)

증상: ffmpeg 가 `Permission denied` 로 실패하거나, 컨테이너가 만든 출력 파일을 호스트 다른 서비스가 읽지 못함.

원인: 컨테이너의 `transcoder` UID/GID 와 호스트 NAS 파일 소유 UID/GID 가 다름.

확인:
```bash
# 호스트
stat -c '%u %g %n' /nas2/some-file
# 컨테이너
docker compose exec transcoding-agent id
```

해결: 4.2 의 `.env` 로 UID/GID 를 맞추고 이미지 재빌드 (`docker compose build --no-cache && docker compose up -d`).

### 9.3 경로가 컨테이너 안에서 보이지 않음

API/queue 메시지는 호스트 절대경로(예: `/nas2/...`)를 보냅니다. 컨테이너 내부에서 **동일 경로** 로 접근되도록 bind mount 를 설정해야 합니다 (4.3 참고). `/nas2:/data` 처럼 경로를 바꾸면 안 됩니다.

### 9.4 ffmpeg 가 특정 코덱을 지원하지 않음

alpine 의 ffmpeg 는 일반적인 코덱을 포함하지만 libfdk-aac 등 라이선스로 묶인 코덱은 빠져 있습니다. 운영 정책상 특정 정적 빌드가 필요하면 4.4 의 bind mount 를 사용하세요.

### 9.5 컨테이너가 SIGKILL 로 강제 종료됨

`stop_grace_period` 를 넘기면 Docker 가 SIGKILL 을 보냅니다. 진행 중이던 ffmpeg 가 길어 120초로 부족하면 `docker-compose.yml` 의 `stop_grace_period` 를 늘리세요.

---

## 10. 참고

- 응답/에러 코드 규약: `agent_reference/api_response_codes.pdf`
- API 명세: `agent_reference/api_agent_init.pdf`, `api_agent_jobInfo.pdf`, `api_agent_jobupdate.pdf`
- ffmpeg preset 매핑: `agent_reference/api_agent_ffmpeg_preset_guide.pdf`
- systemd 설치 가이드: `publish/install/INSTALL.md`
