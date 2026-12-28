# 설치와 운영

lipot 을 Linux 서버(systemd) 또는 컨테이너에 설치해 운영하는 방법이다.

## 1. 준비

| 항목 | 내용 |
|---|---|
| OS | Linux x86_64, arm64 |
| 장비 | 최소 1 vCPU, 메모리 1GB. 처리량은 장비와 디스크의 영향이 크다 ([README 의 성능](../README.md#성능)) |
| 디스크 | **로컬 디스크.** NFS 같은 네트워크 파일시스템에 DB 를 두지 않는다 |
| 네트워크 | lipot 은 TLS 를 다루지 않는다. 다른 장비에서 접속하게 열 때는 TLS 를 처리하는 리버스 프록시 뒤에 둔다 |

lipot 은 하나의 DB 파일을 여러 프로세스가 쓰지 않도록 해야 하므로, 동시에 여러 인스턴스를 구동하지 않도록 한다.

## 2. 설정

설정 파일 하나(`app.yaml`)를 쓴다. 모든 항목은 [lipot.example.yaml](../lipot.example.yaml) 에 있다. 다음은 시작에 필요한 구성이다.

```yaml
app_id: lipot-prod-01          # 필수
stage: prod                    # 필수
console_log: true              # 표준 출력으로 로그를 남긴다
log_base_path: ""              # 로그 파일을 만들지 않는다

server:
  listen: ":8080"              # 필수 : 서비스 포트
  admin_listen: "127.0.0.1:8081"
store:
  entry: { type: sqlite, sqlite: { path: /var/lib/lipot/lipot.db } }
  token: { type: sqlite, sqlite: { path: /var/lib/lipot/lipot-token.db } }
admin:
  api_keys:
    - { key_id: admin-1, key: "<admin-key>" }
services:
  - id: svc
    api_keys:
      - { key_id: svc-1, key: "<service-key>" }
```

- Key 는 `openssl rand -hex 32` 로 만든다. **설정 파일에는 Key 원문이 들어 있으므로** lipot 실행 계정만 읽게 한다.
- 서비스의 수명, 값 크기, 항목 수 상한은 서비스마다 정한다. 생략하면 수명 24시간, 값 1MiB, 항목 10만 개이다.
- 설정 위치는 `--configPath <디렉토리>`, `--configName <확장자를 뺀 이름>` 또는 환경변수 `APP_CONFIG_PATH`, `APP_CONFIG_NAME` 으로 정한다. 기본은 `./config/app.yaml` 이다.
- 필수 항목이 없거나 서비스 ID·Key 가 겹치면 기동하지 않고 원인을 출력한다.

## 3. systemd 로 설치

[Releases](https://github.com/rcnd-labs/lipot/releases) 의 배포판을 내려받아 검증하고 압축을 푼 디렉터리에서 진행한다. 내려받는 방법은 [README](../README.md#2-다운로드와-검증) 에 있다.

```sh
sudo useradd --system --home-dir /var/lib/lipot --shell /usr/sbin/nologin lipot
sudo install -m 0755 bin/lipot bin/lipot-load /usr/local/bin/
sudo install -d -m 0750 -o root -g lipot /etc/lipot
sudo install -m 0640 -o root -g lipot packaging/config/app.yaml.example /etc/lipot/app.yaml
sudo install -d -m 0700 -o lipot -g lipot /var/lib/lipot
sudo install -m 0644 packaging/systemd/lipot.service /etc/systemd/system/
```

`/etc/lipot/app.yaml` 의 `<admin-key>`, `<service-key>` 를 직접 만든 Key 로 바꾼 뒤 시작한다. **바꾸지 않으면 그 문자열이 그대로 Key 가 된다.**

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now lipot
curl -fsS --retry 5 --retry-connrefused --retry-delay 1 http://127.0.0.1:8080/healthz
journalctl -u lipot -f
```

서비스 파일([packaging/systemd/lipot.service](../packaging/systemd/lipot.service))은 `lipot` 계정으로 실행하고 `/var/lib/lipot` 만 쓰게 한다. `SIGTERM` 으로 정상 종료하면 종료 코드가 143 이므로 `SuccessExitStatus=143` 을 둔다.

## 4. 컨테이너로 설치

컨테이너 이미지는 배포하지 않는다. 저장소를 clone 해 빌드한다.

```sh
git clone https://github.com/rcnd-labs/lipot.git && cd lipot
docker build -t lipot .
docker run -d --name lipot --restart unless-stopped \
  -v /etc/lipot:/etc/lipot:ro -v lipot-data:/var/lib/lipot \
  -p 8080:8080 -p 127.0.0.1:8081:8081 lipot
curl -fsS --retry 5 --retry-all-errors --retry-delay 1 http://127.0.0.1:8080/healthz
```

- 컨테이너에서는 `server.admin_listen` 을 `":8081"` 로 한다. `127.0.0.1` 로 두면 컨테이너 밖에서 접속할 수 없다. 대신 위처럼 호스트의 `127.0.0.1` 에만 게시한다.
- 실행 계정은 uid 65532 이다. 설정 파일을 이 계정이 읽을 수 있어야 한다. (`sudo chown -R 65532 /etc/lipot && sudo chmod 500 /etc/lipot && sudo chmod 400 /etc/lipot/app.yaml`)
- 이미지에는 셸이 없다. 상태 확인은 컨테이너 밖에서 `/healthz` 를 호출한다.
- 데이터는 볼륨 `lipot-data` 에 남는다. **로컬 디스크가 유지되지 않는 환경(예: Cloud Run)에서는 데이터가 사라지므로 쓰지 않는다.**

## 5. 확인

| 대상 | 방법 |
|---|---|
| 상태 | `GET /healthz` (인증 없음). 저장소를 쓸 수 없거나 종료 중이면 503 |
| 지표 | admin 포트의 `GET /metrics` (Prometheus 형식). 인증이 없으므로 admin 포트는 로컬이나 내부망에만 연다 |
| 로그 | 요청마다 한 줄. API Key, Token, 값은 남기지 않는다 |

살펴볼 지표는 `lipot_request_duration_seconds`(지연), `lipot_requests_total`, `lipot_store_errors_total`, `lipot_auth_failures_total`, `lipot_entries` 이다. 디스크 사용량과 여유 공간은 OS 에서 감시한다.

## 6. 운영 작업

admin Token 은 admin 포트에서 admin Key 로 발급한다.

```sh
ADMIN=http://127.0.0.1:8081
AUTH="Authorization: Bearer $(curl -s -X POST $ADMIN/v1/auth/token -H "X-Api-Key: $ADMIN_KEY" \
  -d '{"app_id":"ops","instance_id":"run-1"}' | jq -r .token)"

curl -s -X POST $ADMIN/v1/admin/reload -H "$AUTH"                             # 설정 파일 다시 읽기
curl -s $ADMIN/v1/admin/services/svc/apps -H "$AUTH"                          # App ID 목록
curl -s -X DELETE $ADMIN/v1/admin/services/svc/apps/my-app/token -H "$AUTH"   # Token 강제 폐기
curl -s -X POST $ADMIN/v1/admin/purge -H "$AUTH"                              # 만료 정리를 지금 실행
```

### 설정 변경

- 서비스, API Key, 수명·크기 설정은 reload 로 반영한다. 검증에 실패하면 기존 설정을 유지한다.
- `server.*`, `store.*`, `read_cache.*` 는 **재기동해야 반영된다.** reload 응답의 `warnings` 로 알린다.
- **Key 교체** : 새 `key_id` 를 더함 → reload → 클라이언트 전환 → 이전 Key 를 지우거나 `enabled: false` → reload
- **유출된 Key 차단** : Key 문자열만 바꾸면 그 `key_id` 로 발급한 Token 은 만료까지 유효하다. 새 `key_id` 로 등록하고 이전 것을 지우거나 끈다.
- 설정에서 지운 서비스의 항목은 접근만 막힌다. purge 에 `{"removed_services": true}` 를 주면 삭제한다. (만료 없는 항목까지 지우며 되돌릴 수 없다)

### 로그 파일

파일로 남기려면(`log_base_path`) 분할과 상한을 함께 정한다. 기본값은 나누지도 지우지도 않는다.

| 키 | 뜻 |
|---|---|
| `log_rotate` | 파일을 나누는 주기 : `none`(기본), `daily`, `hourly` |
| `log_max_files` | 보관할 파일 수(현재 파일 포함). 0 은 제한 없음 |
| `log_max_size` | 파일 하나의 최대 크기(`100MB` 등). 0 은 제한 없음 |

디스크 사용량의 상한은 대략 `log_max_files × log_max_size` 이다.

### 조회 캐시

조회가 적은 키에 크게 몰리고 DB 가 메모리보다 클 때 켠다. [조회 캐시 설정·튜닝 가이드](./cache-tuning.md) 를 본다.

## 7. 백업, 복원, 업그레이드

- 백업과 복원은 [backup.md](./backup.md) 를 따른다. 항목 DB 는 반드시 백업한다.
- 컨테이너의 DB 는 볼륨 안에 있다. 다음처럼 백업한 뒤 꺼낸다. (`sqlite3` 를 실행 계정으로 돌린다)

```sh
docker run --rm -v lipot-data:/data debian:bookworm-slim bash -c \
  'apt-get update -qq && apt-get install -y -qq sqlite3 >/dev/null &&
   setpriv --reuid=65532 --regid=65532 --clear-groups sqlite3 /data/lipot.db ".backup /data/backup.db"'
docker cp lipot:/var/lib/lipot/backup.db ./lipot-backup.db
docker run --rm -v lipot-data:/data debian:bookworm-slim rm /data/backup.db
```

**업그레이드**

1. 항목 DB 를 백업한다.
2. 새 실행 파일(또는 이미지)로 바꾸고 재기동한다. DB 스키마가 바뀐 버전은 기동할 때 갱신한다.
3. `/healthz` 의 `version` 과 항목 조회를 확인한다.

이전 버전으로 되돌릴 때 DB 스키마가 더 새것이면 이전 실행 파일은 기동하지 않는다. 1의 백업으로 복원한다.

## 8. 문제가 생겼을 때

| 증상 | 확인 |
|---|---|
| 기동하지 않음 | 출력의 설정 오류, 포트 사용 여부, DB 디렉토리의 소유자와 여유 공간 |
| 401 `TOKEN_EXPIRED` | API Key 로 Token 을 다시 발급받는다 |
| 401 `TOKEN_REPLACED` | 같은 `app_id` 를 쓰는 서버가 둘 이상이다. 서버마다 다르게 정한다 |
| 409 `MAX_APPS_EXCEEDED` | 서비스의 `max_apps` 를 확인한다. 쓰지 않는 App ID 의 Token 을 폐기한다 |
| 409 `VERSION_CONFLICT` | 다른 쪽이 먼저 갱신했다. 다시 조회한 뒤 갱신한다 |
| 503 `STORE_UNAVAILABLE` | 디스크 여유 공간, DB 파일 권한, 다른 프로세스의 DB 접근 |
| 쓰기 지연이 늘어남 | 디스크 IOPS 와 동기화 지연. 쓰기 처리량은 디스크에 좌우된다 |
