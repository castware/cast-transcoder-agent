---
description: 트랜스코딩 에이전트를 운영 서버(agent3, 1.224.180.88)에 Docker 배포
---

# /deploy — 트랜스코딩 에이전트 운영 배포

이 프로젝트(dev 브랜치)의 현재 소스를 운영 서버(agent3, 1.224.180.88)의 Docker 컨테이너에 반영한다.

## 사전 조건 (절대 위반 금지)

- SSH 키: `~/.ssh/id_ed25519_transcoding` (이미 서버 `authorized_keys` 등록됨)
- 서버 docker-compose.yml 과 agent.env 는 **호스트 커스터마이즈**되어 있어 **절대 덮어쓰지 말 것**
- 동기화 대상은 **소스 디렉토리만**: `internal/`, `cmd/`, `go.mod`, `go.sum`
- 작업은 dev worktree(`D:/Project/2020-12-15_Danal/2026-04-24_New/Program/TranscodingAgent`)에서 수행하고 있다고 가정

## 실행 단계

### 1. 사전 점검
- 현재 working tree 가 dev worktree 경로인지 확인 (`pwd` 또는 절대경로 사용)
- `git status` — 커밋 안 된 변경분 표시. 사용자에게 그대로 배포할지 확인 (운영 반영은 보통 커밋된 상태로)
- `git log --oneline -3` — 현재 HEAD 확인
- `go build ./...` 으로 로컬 빌드 검증 (실패하면 중단)

### 2. SSH 연결 검증
```bash
ssh -i ~/.ssh/id_ed25519_transcoding -o BatchMode=yes -o ConnectTimeout=10 root@1.224.180.88 "echo OK; hostname; docker --version"
```
응답 없으면 중단하고 인증 상태 보고.

### 3. 변경 영향 파일 식별
다음 2 가지를 비교해 동기화 대상 결정:
- 로컬: `internal/`, `cmd/`, `go.mod`, `go.sum` 의 sha256
- 원격: 동일 경로의 sha256 (서버 `/root/cast-transcoding-agent/`)

다른 파일만 scp 전송. 동일하면 "skip: no changes" 출력.

원격 sha256 한 번에 얻기 (예):
```bash
ssh -i ~/.ssh/id_ed25519_transcoding root@1.224.180.88 "cd /root/cast-transcoding-agent && find internal cmd -type f -name '*.go' | sort | xargs sha256sum; sha256sum go.mod go.sum"
```

### 4. 파일 동기화
변경된 파일만 scp:
```bash
scp -i ~/.ssh/id_ed25519_transcoding <local_path> root@1.224.180.88:/root/cast-transcoding-agent/<remote_path>
```
독립 파일이 여러 개면 단일 명령에서 multiple sources → 단일 target dir 활용.

전송 후 sha256 재검증 — 불일치 시 중단.

### 5. Docker 이미지 빌드
```bash
ssh -i ~/.ssh/id_ed25519_transcoding -o ServerAliveInterval=30 root@1.224.180.88 \
  "cd /root/cast-transcoding-agent/publish/docker && docker compose build 2>&1 | tail -30 && docker image inspect transcoding-agent:latest --format '{{.Id}} {{.Created}}'"
```
- `run_in_background: true` 권장 (빌드 17~60초)
- TaskOutput 으로 완료 대기
- 에러 라인 잡히면 중단

### 6. 컨테이너 재생성
```bash
ssh -i ~/.ssh/id_ed25519_transcoding root@1.224.180.88 \
  "cd /root/cast-transcoding-agent/publish/docker && docker compose up -d && sleep 3 && docker compose ps && docker compose logs --tail 30"
```

다음 로그가 보이면 정상:
- `"msg":"agent starting"`
- `"msg":"init ok"`
- `"msg":"nats consumer connected"`
- `"msg":"entering main loop"`

만약 `init` 실패 / nats 연결 실패 / restart loop 이면 즉시 사용자에게 알리고 이전 이미지로 롤백 옵션 제시.

### 7. 모니터링 (옵션)
첫 실 작업 검증이 필요한 변경(특히 ffmpeg 인코딩 로직)이면 Monitor 로 로그 tail 시작:
```bash
ssh -i ~/.ssh/id_ed25519_transcoding -o ServerAliveInterval=30 root@1.224.180.88 \
  "cd /root/cast-transcoding-agent/publish/docker && docker compose logs -f --tail 0"
```
필터: `"transcode begin"|"transcode done"|"ffmpeg start"|"ffmpeg done"|"level":"ERROR"|outputs|outputSizes`

## 롤백

새 컨테이너에 문제가 생기면:
```bash
# 직전 이미지 ID 가 build 단계에서 출력됐어야 함. 빌드 전 inspect 로 기록해두기.
ssh -i ~/.ssh/id_ed25519_transcoding root@1.224.180.88 \
  "docker tag <prev_image_sha> transcoding-agent:latest && cd /root/cast-transcoding-agent/publish/docker && docker compose up -d"
```

배포 시작 전에 **이전 이미지 sha 를 반드시 기록**해 두기.

## 마무리

- TodoWrite 로 진행 상황 추적
- 각 단계 완료 시 사용자에게 한 줄로 보고
- 최종 요약: 이전 → 새 이미지 sha, 동기화된 파일 목록, 컨테이너 상태, 다음 검증 항목
