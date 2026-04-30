# Cast Transcoding Agent 설치 가이드

본 문서는 Cast Transcoding Agent를 Linux 호스트에 systemd 서비스로 설치/운영하는 절차입니다.

---

## 1. 개요

- **역할**: NATS JetStream 큐에서 트랜스코딩 작업을 받아 정적 ffmpeg로 인코딩하고, 결과를 Cast Transcoder API에 보고합니다.
- **운영 환경**: Linux x86_64, systemd
- **외부 의존성**:
  - NATS JetStream 서버 (Cast Transcoder 운영 환경)
  - Cast Transcoder API (`/api/agent/*` 엔드포인트)
  - 정적 ffmpeg 바이너리 (별도 준비)
  - 업로드/서비스 NAS 마운트

---

## 2. 사전 요구사항

### 2.1 호스트 환경

- Linux (커널 3.10+)
- systemd
- root 또는 sudo 권한
- 외부 통신 가능: NATS 포트(기본 4222), API 서버 포트
- NAS 마운트 사전 완료 (예: `/nas1`, `/nas2`)

### 2.2 ffmpeg / ffprobe 바이너리

- 정적 빌드 권장 (예: <https://johnvansickle.com/ffmpeg/>) — 일반적으로 ffmpeg와 ffprobe가 함께 배포됩니다
- Agent와 동일 호스트의 동일 디렉토리에 함께 배치 (기본 위치: `/opt/transcoding-agent/ffmpeg`, `/opt/transcoding-agent/ffprobe`)
- 실행 권한 필요: `chmod +x ffmpeg ffprobe`
- 에이전트는 시작 시 source 파일 메타(duration/width/height)를 ffprobe로 추출하여 `start` API에 보고합니다. ffprobe가 없으면 file size만 보고하고 진행률 보고 정확도가 떨어집니다.

### 2.3 DB 사전 등록 (Cast Transcoder 측 작업)

운영자가 Cast Transcoder API/관리 화면에서 다음을 등록해야 Agent의 `init` API가 성공합니다.

1. `deviceInfo` 테이블에 Agent 등록
   - `deviceType = 'agent'`
   - `deviceNm = <AGENT_NAME>` (예: `tc01`) — 환경 변수 `AGENT_NAME`과 동일해야 함
2. `deviceInfo`에 NATS 큐 장비 등록
   - `deviceType = 'nats'`
   - `deviceIp` 에 `host:port` (다중이면 `host1:port1,host2:port2`)
   - `queueStreamKey` 에 stream 이름
   - `queueSubject` 에 publish subject (예: `transcode.job`)
3. `deviceMappingInfo` 에 Agent ↔ NATS 매핑 1건 추가
4. `compInfo.queueDeviceId` 가 위 NATS 장비를 가리키도록 설정

자세한 내용은 `agent_reference/api_agent_init.pdf` 참조.

---

## 3. 빌드 (개발/배포자 측)

빌드는 별도의 빌드 머신(Linux 또는 cross-compile 환경)에서 1회 수행합니다.

### 3.1 빌드 환경

- Go 1.25+ (`github.com/nats-io/nats.go v1.51` 의존성 요구)
- 인터넷 (의존성 다운로드)

### 3.2 빌드 명령

프로젝트 루트에서:

```bash
bash publish/build.sh
```

산출물: `publish/install/transcoding-agent` (Linux amd64, 약 7.3 MB)

---

## 4. 설치 절차 (운영자 측)

### 4.1 설치 패키지 준비

배포 호스트에 다음 파일을 한 디렉토리에 모아 둡니다 (예: `/tmp/agent-install/`).

```
agent-install/
├── transcoding-agent              # 빌드된 Linux 바이너리
├── ffmpeg                         # 정적 ffmpeg (운영자 별도 준비)
├── transcoding-agent.service      # systemd unit
├── transcoding-agent.env.example  # 환경 설정 템플릿
├── install.sh                     # 설치 스크립트
└── INSTALL.md                     # 본 문서
```

`publish/install/` 디렉토리를 그대로 호스트에 복사한 뒤 `transcoding-agent`(빌드 결과)와 `ffmpeg`(별도 준비)를 합치면 됩니다.

### 4.2 설치 실행

```bash
cd /tmp/agent-install
sudo bash install.sh
```

스크립트가 수행하는 작업:

| 단계 | 동작 |
|------|------|
| 1 | `transcoder` 시스템 사용자 생성 (없으면) |
| 2 | `/opt/transcoding-agent`, `/etc/transcoding-agent`, `/var/lib/transcoding-agent` 디렉토리 생성 |
| 3 | 바이너리 설치 (`transcoding-agent`, `ffmpeg`) |
| 4 | `/etc/transcoding-agent/agent.env` 생성 (기존 파일이 없을 때만 예시에서 복사) |
| 5 | `/etc/systemd/system/transcoding-agent.service` 설치 + `systemctl daemon-reload` |

**서비스는 자동으로 시작되지 않습니다.** 환경 설정 편집 후 수동으로 시작합니다.

### 4.3 환경 설정 편집

```bash
sudo $EDITOR /etc/transcoding-agent/agent.env
```

**필수 항목**:

| 변수 | 설명 |
|------|------|
| `AGENT_NAME` | DB `deviceInfo.deviceNm` 과 동일한 이름 (예: `tc01`) |
| `API_ENDPOINT_URL` | Cast Transcoder API base URL (`/api/agent` 까지 포함) |

선택 항목 (기본값 사용 가능):

| 변수 | 기본값 | 의미 |
|------|--------|------|
| `API_TIMEOUT_SEC` | `10` | API 호출 timeout |
| `API_RETRY_MAX` | `3` | 5xx/네트워크 오류 재시도 횟수 |
| `LOG_LEVEL` | `info` | `debug`/`info`/`warn`/`error` |
| `STATE_FILE` | `/var/lib/transcoding-agent/state.json` | 비정상 종료 복구 상태 파일 |
| `WORKING_REPORT_INTERVAL_SEC` | `5` | 인코딩 진행률 보고 throttle (최소 2초) |
| `FFMPEG_PATH` / `FFPROBE_PATH` | 실행파일 옆 | ffmpeg / ffprobe 위치 override |
| `LOG_FILE` | `/var/log/transcoding-agent/agent.log` | 로그 파일 base 경로 (빈 값이면 stdout만) |
| `LOG_MAX_AGE_DAYS` | `30` | 보관 일수. 이 일수 이상 지난 로그 파일은 자동 삭제 |
| `ROTATION_MODE` | `auto` | `auto` / `force` / `ignore` |
| `ROTATION_FORCE_TRANSPOSE` | `1` | force 모드일 때 transpose 값(0~3) |
| `ASPECT_RATIO_MODE` | `fit` | `fit` / `fill` / `stretch` |

> 회전/비율 모드는 현재 API 응답에 포함되지 않아 호스트별 정책으로 동작합니다. 추후 API 응답에 필드가 추가되면 우선순위가 바뀔 수 있습니다.
>
> 참고: preset 응답의 `aspectratio` (Y/N) 필드는 현재 사용되지 않습니다. 비율 처리는 호스트의 `ASPECT_RATIO_MODE` 환경변수를 따릅니다.

### 4.4 ffmpeg / ffprobe 배치 확인

```bash
ls -la /opt/transcoding-agent/ffmpeg /opt/transcoding-agent/ffprobe
/opt/transcoding-agent/ffmpeg -version
/opt/transcoding-agent/ffprobe -version
```

실행 권한이 없거나 경로가 다르면 아래로 보정:

```bash
sudo chmod +x /opt/transcoding-agent/ffmpeg /opt/transcoding-agent/ffprobe
sudo chown transcoder:transcoder /opt/transcoding-agent/ffmpeg /opt/transcoding-agent/ffprobe
```

### 4.5 서비스 시작

```bash
sudo systemctl enable --now transcoding-agent
sudo systemctl status transcoding-agent
```

### 4.6 로그 확인

```bash
journalctl -u transcoding-agent -f
```

`init ok` 와 `entering main loop` 가 보이면 정상입니다.

---

## 5. 설치 후 디렉토리 구조

```
/opt/transcoding-agent/                   # 바이너리 (소유자: transcoder:transcoder)
├── transcoding-agent                     # 0755
├── ffmpeg                                # 0755
└── ffprobe                               # 0755

/etc/transcoding-agent/                   # 설정 (소유자: root:root, 0750)
└── agent.env                             # 0640

/var/lib/transcoding-agent/               # 상태 (소유자: transcoder:transcoder)
└── state.json                            # 비정상 종료 복구용 (런타임 생성)

/var/log/transcoding-agent/               # 로그 (소유자: transcoder:transcoder)
├── agent.log -> agent.2026-04-30.log     # 항상 오늘 파일을 가리키는 symlink
├── agent.2026-04-29.log                  # 일자별 JSON 라인 로그
├── agent.2026-04-30.log
└── ...                                   # 30일 후 자동 삭제 (LOG_MAX_AGE_DAYS)

/etc/systemd/system/
└── transcoding-agent.service             # systemd unit
```

---

## 6. 운영 명령

| 작업 | 명령 |
|------|------|
| 시작 | `sudo systemctl start transcoding-agent` |
| 중지 (graceful) | `sudo systemctl stop transcoding-agent` |
| 재시작 | `sudo systemctl restart transcoding-agent` |
| 상태 | `sudo systemctl status transcoding-agent` |
| 자동 시작 활성화 | `sudo systemctl enable transcoding-agent` |
| 자동 시작 해제 | `sudo systemctl disable transcoding-agent` |
| 실시간 로그 (journald) | `journalctl -u transcoding-agent -f` |
| 최근 로그 (journald) | `journalctl -u transcoding-agent -n 200 --no-pager` |
| 실시간 로그 (파일) | `tail -F /var/log/transcoding-agent/agent.log` |
| 오늘 에러만 | `jq 'select(.level=="ERROR")' /var/log/transcoding-agent/agent.log` |
| 특정 jobId 추적 | `jq 'select(.jobId==12345)' /var/log/transcoding-agent/agent.*.log` |
| 환경 설정 다시 적용 | `sudo systemctl restart transcoding-agent` |

`systemctl stop` 은 SIGTERM을 보내고 최대 120초 대기합니다 (`TimeoutStopSec`). 진행 중인 ffmpeg가 중단되면 해당 작업 메시지는 NATS의 AckWait 만료 후 다른 컨슈머 또는 동일 컨슈머에 재전달됩니다.

### 6.1 로그

- **형식**: JSON Lines (한 줄에 하나의 JSON 객체). `jq` 로 파싱 가능
- **위치**: `/var/log/transcoding-agent/agent.YYYY-MM-DD.log`
- **회전**: 자정에 새 파일로 전환 (별도 cron 불필요, 에이전트가 자체 처리)
- **최신 파일 symlink**: `agent.log` 가 항상 오늘 파일을 가리킴 → `tail -F agent.log` 가 자정에도 끊어지지 않음
- **보관**: `LOG_MAX_AGE_DAYS` 일자(기본 30)가 지난 파일은 회전 시점에 자동 삭제
- **이중 출력**: stdout(=journald)과 파일에 동시 기록. journald는 호스트의 `journald.conf` 정책을 따름
- **주요 키**: `time`, `level`, `msg`, `jobId`, `entryId`, `presetId`

---

## 7. 업그레이드

1. 신규 바이너리를 install 디렉토리에 복사
2. `sudo bash install.sh` 재실행 (env, systemd unit은 보존됨)
3. `sudo systemctl restart transcoding-agent`

---

## 8. 제거

```bash
sudo systemctl disable --now transcoding-agent
sudo rm /etc/systemd/system/transcoding-agent.service
sudo systemctl daemon-reload

# 데이터/설정 보존을 원하면 아래 줄들은 건너뛰세요
sudo rm -rf /opt/transcoding-agent
sudo rm -rf /etc/transcoding-agent
sudo rm -rf /var/lib/transcoding-agent
sudo userdel transcoder    # 다른 서비스가 동일 사용자를 쓰지 않을 때만
```

---

## 9. 트러블슈팅

### 9.1 `init` 실패 — `해당 agent에 매핑된 queue 장비가 없습니다.`

원인: DB의 `deviceInfo` 또는 `deviceMappingInfo` 누락.

확인:
- `deviceInfo` 에 `deviceType='agent', deviceNm=<AGENT_NAME>` 행이 있는가
- `deviceInfo` 에 `deviceType='nats'` 행이 있는가
- `deviceMappingInfo` 에 둘을 매핑하는 행이 있는가

### 9.2 NATS 연결 실패

```
nats consumer: nats connect: ...
```

확인:
- `init` 응답의 `queue.natsServers` 가 호스트에서 도달 가능한지 (`nc -zv <host> 4222`)
- 방화벽/SecurityGroup
- NATS 서버 헬스 (Cast Transcoder 운영팀 측)

### 9.3 ffmpeg 실행 오류

로그에 `ffmpeg run error` 또는 `ffmpeg exit <code>` 가 보일 때.

확인:
- `/opt/transcoding-agent/ffmpeg -version` 실행 가능 여부
- 입력 파일 존재 여부 및 `transcoder` 사용자 읽기 권한
- 출력 디렉토리 쓰기 권한 (예: `/nas2/...`)
- 정적 ffmpeg가 운영체제 glibc 버전과 호환되는지

### 9.4 stale 메시지가 반복적으로 ACK됨

로그: `stale message; ack and skip`. 정상 동작입니다 — 우선순위 변경/재작업으로 인해 옛 큐 메시지가 무효화된 케이스입니다.

### 9.5 비정상 종료 후 작업이 fail로 마킹됨

로그: `recovery hint`, `init ok ... recoveryUpdatedFail=true`. 정상 동작입니다 — 진행 중이던 작업을 안전하게 fail로 정리한 것입니다.

### 9.6 디스크 가득 참

로그에 `ffmpeg exit 1` + stderr tail 에 `No space left on device`. NAS 또는 로컬 임시 영역(`PrivateTmp`) 공간 확보 필요.

---

## 10. 참고

- 응답/에러 코드 규약: `agent_reference/api_response_codes.pdf`
- API 명세: `agent_reference/api_agent_init.pdf`, `api_agent_jobInfo.pdf`, `api_agent_jobupdate.pdf`
- ffmpeg preset 매핑: `agent_reference/api_agent_ffmpeg_preset_guide.pdf`
- 전반 가이드: `agent_reference/api_agent_developer_guide.pdf`
